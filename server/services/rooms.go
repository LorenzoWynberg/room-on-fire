package services

import (
	"context"
	cryptorand "crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"math/big"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	laravel "go.laravel.com"
	"go.laravel.com/date"
	"go.laravel.com/event"

	"app/events"
	"app/prompts"
)

const (
	RoomTickName           = "advance-guest-rooms"
	RoomIdleTTL            = 15 * time.Minute
	RoomAnswerWindow       = 30 * time.Second
	RoomPlayerNameMaxChars = 24
	RoomMaxPlayers         = 8
	RoomMinPlayers         = 3
	RoomTotalRounds        = 5
	RoomAnswerMaxChars     = 120
)

var (
	ErrRoomNotFound  = errors.New("room not found")
	ErrRoomConflict  = errors.New("room action conflicts with its current state")
	ErrRoomForbidden = errors.New("room action is not allowed")
	ErrRoomInvalid   = errors.New("room action is invalid")
)

const roomCodeChars = "ABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789"

type RoomManager struct {
	mu          sync.RWMutex
	rooms       map[string]*gameRoom
	broadcaster RoomBroadcaster
}

type RoomBroadcaster func(context.Context, events.RoomSnapshot) error

type gameRoom struct {
	// The lock covers state changes and their immediate broadcasts to preserve per-room event order.
	mu sync.Mutex

	code                     string
	revision                 uint64
	phase                    events.RoomPhase
	round                    int
	hostPlayerID             string
	prompt                   string
	deadline                 time.Time
	lastActivity             time.Time
	players                  map[string]*player
	playerOrder              []string
	answers                  map[string]string
	answerIDs                map[string]string
	answerOwners             map[string]string
	votes                    map[string]string
	usedPrompts              map[string]struct{}
	pendingBroadcast         *events.RoomSnapshot
	broadcastFailureReported bool
}

type player struct {
	id        string
	name      string
	ready     bool
	score     int
	tokenHash [sha256.Size]byte
}

func NewRoomManager() *RoomManager {
	return NewRoomManagerWithBroadcaster(broadcastRoom)
}

// NewRoomManagerWithBroadcaster builds a room manager with a replaceable snapshot publisher.
func NewRoomManagerWithBroadcaster(broadcaster RoomBroadcaster) *RoomManager {
	if broadcaster == nil {
		broadcaster = broadcastRoom
	}

	return &RoomManager{rooms: make(map[string]*gameRoom), broadcaster: broadcaster}
}

func (m *RoomManager) Create(ctx context.Context, name string) (events.RoomSnapshot, string, error) {
	name, err := normalizePlayerName(name)
	if err != nil {
		return events.RoomSnapshot{}, "", err
	}

	playerID, err := newOpaqueID()
	if err != nil {
		return events.RoomSnapshot{}, "", err
	}

	token, tokenHash, err := newPlayerToken()
	if err != nil {
		return events.RoomSnapshot{}, "", err
	}

	now := date.Now(ctx)
	host := &player{id: playerID, name: name, tokenHash: tokenHash}

	m.mu.Lock()
	defer m.mu.Unlock()

	code, err := m.newRoomCode()
	if err != nil {
		return events.RoomSnapshot{}, "", err
	}

	room := &gameRoom{
		code:         code,
		phase:        events.RoomLobby,
		hostPlayerID: playerID,
		lastActivity: now,
		players:      map[string]*player{playerID: host},
		playerOrder:  []string{playerID},
		answers:      make(map[string]string),
		answerIDs:    make(map[string]string),
		answerOwners: make(map[string]string),
		votes:        make(map[string]string),
		usedPrompts:  make(map[string]struct{}),
	}
	m.rooms[code] = room

	return roomSnapshot(room), token, nil
}

func (m *RoomManager) Join(ctx context.Context, code, name string) (events.RoomSnapshot, string, error) {
	name, err := normalizePlayerName(name)
	if err != nil {
		return events.RoomSnapshot{}, "", err
	}

	playerID, err := newOpaqueID()
	if err != nil {
		return events.RoomSnapshot{}, "", err
	}

	token, tokenHash, err := newPlayerToken()
	if err != nil {
		return events.RoomSnapshot{}, "", err
	}

	room, err := m.lockRoom(code)
	if err != nil {
		return events.RoomSnapshot{}, "", err
	}
	defer room.mu.Unlock()

	now := date.Now(ctx)
	if room.isExpired(now) {
		return events.RoomSnapshot{}, "", ErrRoomNotFound
	}
	if room.phase != events.RoomLobby {
		return events.RoomSnapshot{}, "", ErrRoomConflict
	}
	if len(room.players) >= RoomMaxPlayers {
		return events.RoomSnapshot{}, "", ErrRoomConflict
	}

	room.players[playerID] = &player{id: playerID, name: name, tokenHash: tokenHash}
	room.playerOrder = append(room.playerOrder, playerID)
	room.lastActivity = now
	snapshot := roomSnapshot(room)
	m.broadcast(ctx, room, snapshot)

	return snapshot, token, nil
}

// SnapshotForPlayer returns a shared snapshot and the caller's anonymous answer ID during voting.
func (m *RoomManager) SnapshotForPlayer(ctx context.Context, code, token string) (events.RoomSnapshot, string, error) {
	room, err := m.lockRoom(code)
	if err != nil {
		return events.RoomSnapshot{}, "", err
	}
	defer room.mu.Unlock()

	now := date.Now(ctx)
	if room.isExpired(now) || !room.hasPlayerToken(token) {
		return events.RoomSnapshot{}, "", ErrRoomNotFound
	}
	if snapshots := room.advanceDue(now); len(snapshots) > 0 {
		room.lastActivity = now
		for _, snapshot := range snapshots {
			m.broadcast(ctx, room, snapshot)
		}
	} else if room.pendingBroadcast != nil {
		m.broadcast(ctx, room, *room.pendingBroadcast)
	}

	snapshot := roomSnapshot(room)
	var ownAnswerID string
	if room.phase == events.RoomVoting {
		ownAnswerID = room.answerIDs[room.playerForToken(token).id]
	}

	return snapshot, ownAnswerID, nil
}

func (m *RoomManager) SetReady(ctx context.Context, code, token string, ready bool) (events.RoomSnapshot, error) {
	return m.update(ctx, code, token, func(room *gameRoom, now time.Time) (bool, error) {
		if room.phase != events.RoomLobby {
			return false, ErrRoomConflict
		}

		p := room.playerForToken(token)
		if p.ready == ready {
			return false, nil
		}

		p.ready = ready
		return true, nil
	})
}

func (m *RoomManager) Start(ctx context.Context, code, token string) (events.RoomSnapshot, error) {
	return m.update(ctx, code, token, func(room *gameRoom, now time.Time) (bool, error) {
		if room.phase != events.RoomLobby {
			return false, ErrRoomConflict
		}
		if room.hostPlayerID != room.playerForToken(token).id {
			return false, ErrRoomForbidden
		}
		if len(room.players) < RoomMinPlayers {
			return false, ErrRoomConflict
		}
		for _, p := range room.players {
			if !p.ready {
				return false, ErrRoomConflict
			}
		}

		if err := room.beginRound(now); err != nil {
			return false, err
		}

		return true, nil
	})
}

func (m *RoomManager) SubmitAnswer(ctx context.Context, code, token, text string) (events.RoomSnapshot, error) {
	return m.update(ctx, code, token, func(room *gameRoom, now time.Time) (bool, error) {
		if room.phase != events.RoomAnswering {
			return false, ErrRoomConflict
		}
		if !now.Before(room.deadline) {
			return false, ErrRoomConflict
		}

		p := room.playerForToken(token)
		if _, exists := room.answers[p.id]; exists {
			return false, ErrRoomConflict
		}

		text = strings.TrimSpace(text)
		if text == "" || utf8.RuneCountInString(text) > RoomAnswerMaxChars {
			return false, ErrRoomInvalid
		}

		answerID, err := newOpaqueID()
		if err != nil {
			return false, err
		}
		room.answers[p.id] = text
		room.answerIDs[p.id] = answerID
		room.answerOwners[answerID] = p.id

		if len(room.answers) == len(room.players) {
			room.phase = events.RoomVoting
			room.deadline = time.Time{}
		}

		return true, nil
	})
}

func (m *RoomManager) SubmitVote(ctx context.Context, code, token, answerID string) (events.RoomSnapshot, error) {
	return m.update(ctx, code, token, func(room *gameRoom, now time.Time) (bool, error) {
		if room.phase != events.RoomVoting {
			return false, ErrRoomConflict
		}

		p := room.playerForToken(token)
		if !room.canPlayerVote(p.id) {
			return false, ErrRoomConflict
		}
		if _, voted := room.votes[p.id]; voted {
			return false, ErrRoomConflict
		}
		ownerID, exists := room.answerOwners[answerID]
		if !exists {
			return false, ErrRoomInvalid
		}
		if ownerID == p.id {
			return false, ErrRoomInvalid
		}

		room.votes[p.id] = answerID
		room.closeVotingIfComplete()

		return true, nil
	})
}

func (m *RoomManager) NextRound(ctx context.Context, code, token string) (events.RoomSnapshot, error) {
	return m.update(ctx, code, token, func(room *gameRoom, now time.Time) (bool, error) {
		if room.phase != events.RoomResults {
			return false, ErrRoomConflict
		}
		if room.hostPlayerID != room.playerForToken(token).id {
			return false, ErrRoomForbidden
		}
		if room.round >= RoomTotalRounds {
			return false, ErrRoomConflict
		}

		if err := room.beginRound(now); err != nil {
			return false, err
		}

		return true, nil
	})
}

func (m *RoomManager) AuthorizeChannel(ctx context.Context, code, token string) bool {
	room, err := m.lockRoom(code)
	if err != nil {
		return false
	}
	defer room.mu.Unlock()

	now := date.Now(ctx)
	return !room.isExpired(now) && room.hasPlayerToken(token)
}

func (m *RoomManager) Tick(ctx context.Context) error {
	now := date.Now(ctx)
	type roomReference struct {
		code string
		room *gameRoom
	}
	var rooms []roomReference

	m.mu.RLock()
	for code, room := range m.rooms {
		rooms = append(rooms, roomReference{code: code, room: room})
	}
	m.mu.RUnlock()

	for _, reference := range rooms {
		code, room := reference.code, reference.room
		room.mu.Lock()

		m.mu.RLock()
		stillRegistered := m.rooms[code] == room
		m.mu.RUnlock()
		if !stillRegistered {
			room.mu.Unlock()
			continue
		}

		if room.isExpired(now) {
			m.mu.Lock()
			delete(m.rooms, code)
			m.mu.Unlock()
			room.mu.Unlock()
			continue
		}
		if snapshots := room.advanceDue(now); len(snapshots) > 0 {
			room.lastActivity = now
			for _, snapshot := range snapshots {
				m.broadcast(ctx, room, snapshot)
			}
		} else if room.pendingBroadcast != nil {
			m.broadcast(ctx, room, *room.pendingBroadcast)
		}
		room.mu.Unlock()
	}

	return nil
}

func (m *RoomManager) update(ctx context.Context, code, token string, action func(*gameRoom, time.Time) (bool, error)) (events.RoomSnapshot, error) {
	room, err := m.lockRoom(code)
	if err != nil {
		return events.RoomSnapshot{}, err
	}
	defer room.mu.Unlock()

	now := date.Now(ctx)
	if room.isExpired(now) || !room.hasPlayerToken(token) {
		return events.RoomSnapshot{}, ErrRoomNotFound
	}
	if snapshots := room.advanceDue(now); len(snapshots) > 0 {
		room.lastActivity = now
		for _, snapshot := range snapshots {
			m.broadcast(ctx, room, snapshot)
		}
	}

	changed, err := action(room, now)
	if err != nil {
		return roomSnapshot(room), err
	}
	snapshot := roomSnapshot(room)
	if changed {
		room.lastActivity = now
		m.broadcast(ctx, room, snapshot)
	}

	return snapshot, nil
}

func (m *RoomManager) lockRoom(code string) (*gameRoom, error) {
	code = normalizeRoomCode(code)
	if !validRoomCode(code) {
		return nil, ErrRoomNotFound
	}

	m.mu.RLock()
	room := m.rooms[code]
	m.mu.RUnlock()
	if room == nil {
		return nil, ErrRoomNotFound
	}
	// Keep each room mutation and its immediate broadcast in the same order.
	room.mu.Lock()
	m.mu.RLock()
	stillRegistered := m.rooms[code] == room
	m.mu.RUnlock()
	if !stillRegistered {
		room.mu.Unlock()
		return nil, ErrRoomNotFound
	}

	return room, nil
}

func (m *RoomManager) newRoomCode() (string, error) {
	for attempts := 0; attempts < 100; attempts++ {
		code, err := randomRoomCode()
		if err != nil {
			return "", err
		}
		if m.rooms[code] == nil {
			return code, nil
		}
	}

	return "", errors.New("could not allocate a unique room code")
}

func (r *gameRoom) beginRound(now time.Time) error {
	if r.round >= RoomTotalRounds {
		return ErrRoomConflict
	}
	prompt, err := choosePrompt(r.usedPrompts)
	if err != nil {
		return err
	}

	r.round++
	r.phase = events.RoomAnswering
	r.prompt = prompt
	r.deadline = now.Add(RoomAnswerWindow)
	r.answers = make(map[string]string)
	r.answerIDs = make(map[string]string)
	r.answerOwners = make(map[string]string)
	r.votes = make(map[string]string)
	r.usedPrompts[prompt] = struct{}{}

	return nil
}

func (r *gameRoom) finishRound() {
	for _, answerID := range r.votes {
		if playerID, exists := r.answerOwners[answerID]; exists {
			r.players[playerID].score++
		}
	}
	r.phase = events.RoomResults
	r.deadline = time.Time{}
}

func (r *gameRoom) advanceDue(now time.Time) []events.RoomSnapshot {
	if r.phase != events.RoomAnswering || now.Before(r.deadline) {
		return nil
	}

	r.deadline = time.Time{}
	r.phase = events.RoomVoting
	snapshots := []events.RoomSnapshot{roomSnapshot(r)}
	if r.closeVotingIfComplete() {
		snapshots = append(snapshots, roomSnapshot(r))
	}

	return snapshots
}

func (r *gameRoom) canPlayerVote(playerID string) bool {
	for answerOwnerID := range r.answerOwners {
		if answerOwnerID != playerID {
			return true
		}
	}

	return false
}

func (r *gameRoom) eligibleVoteCount() int {
	count := 0
	for playerID := range r.players {
		if r.canPlayerVote(playerID) {
			count++
		}
	}

	return count
}

func (r *gameRoom) closeVotingIfComplete() bool {
	if r.phase != events.RoomVoting || len(r.votes) < r.eligibleVoteCount() {
		return false
	}

	r.finishRound()
	return true
}

func (r *gameRoom) isExpired(now time.Time) bool {
	return !now.Before(r.lastActivity.Add(RoomIdleTTL))
}

func (r *gameRoom) playerForToken(token string) *player {
	if len(token) != 64 {
		return nil
	}
	tokenHash := sha256.Sum256([]byte(token))
	for _, playerID := range r.playerOrder {
		p := r.players[playerID]
		if subtle.ConstantTimeCompare(tokenHash[:], p.tokenHash[:]) == 1 {
			return p
		}
	}

	return nil
}

func (r *gameRoom) hasPlayerToken(token string) bool {
	return r.playerForToken(token) != nil
}

func roomSnapshot(r *gameRoom) events.RoomSnapshot {
	r.revision++
	snapshot := events.RoomSnapshot{
		Revision:     strconv.FormatUint(r.revision, 10),
		Code:         r.code,
		Phase:        r.phase,
		Round:        r.round,
		TotalRounds:  RoomTotalRounds,
		Finished:     r.round == RoomTotalRounds && r.phase == events.RoomResults,
		HostPlayerID: r.hostPlayerID,
		AnswersCount: len(r.answers),
		VotesCount:   len(r.votes),
		Players:      make([]events.RoomPlayer, 0, len(r.playerOrder)),
		Answers:      make([]events.RoomAnswer, 0, len(r.answers)),
	}
	if !r.deadline.IsZero() {
		deadline := r.deadline
		snapshot.Deadline = &deadline
	}
	if r.round > 0 {
		snapshot.Prompt = r.prompt
	}

	for _, playerID := range r.playerOrder {
		p := r.players[playerID]
		snapshot.Players = append(snapshot.Players, events.RoomPlayer{
			ID: p.id, Name: p.name, Ready: p.ready, Score: p.score,
		})
	}

	if r.phase == events.RoomVoting || r.phase == events.RoomResults {
		for _, playerID := range r.playerOrder {
			answer, exists := r.answers[playerID]
			if !exists {
				continue
			}
			item := events.RoomAnswer{ID: r.answerIDs[playerID], Text: answer}
			if r.phase == events.RoomResults {
				item.PlayerID = playerID
				item.PlayerName = r.players[playerID].name
			}
			snapshot.Answers = append(snapshot.Answers, item)
		}
		sort.Slice(snapshot.Answers, func(i, j int) bool {
			return snapshot.Answers[i].ID < snapshot.Answers[j].ID
		})
	}

	return snapshot
}

func broadcastRoom(ctx context.Context, snapshot events.RoomSnapshot) error {
	return event.Dispatch(ctx, events.RoomUpdated{Room: snapshot})
}

func (m *RoomManager) broadcast(ctx context.Context, room *gameRoom, snapshot events.RoomSnapshot) {
	room.pendingBroadcast = &snapshot
	if err := m.broadcaster(ctx, snapshot); err != nil {
		if !room.broadcastFailureReported {
			laravel.Report(ctx, fmt.Errorf("broadcasting room %s update: %w", snapshot.Code, err))
			room.broadcastFailureReported = true
		}
		return
	}
	room.pendingBroadcast = nil
	room.broadcastFailureReported = false
}

func normalizePlayerName(name string) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" || utf8.RuneCountInString(name) > RoomPlayerNameMaxChars {
		return "", ErrRoomInvalid
	}

	return name, nil
}

func normalizeRoomCode(code string) string {
	return strings.ToUpper(strings.TrimSpace(code))
}

func validRoomCode(code string) bool {
	if len(code) != 4 {
		return false
	}
	for _, char := range code {
		if !strings.ContainsRune(roomCodeChars, char) {
			return false
		}
	}

	return true
}

func randomRoomCode() (string, error) {
	var code strings.Builder
	code.Grow(4)
	for code.Len() < 4 {
		var value [1]byte
		if _, err := cryptorand.Read(value[:]); err != nil {
			return "", fmt.Errorf("generating room code: %w", err)
		}
		if value[0] >= 252 {
			continue
		}
		code.WriteByte(roomCodeChars[int(value[0])%len(roomCodeChars)])
	}

	return code.String(), nil
}

func newOpaqueID() (string, error) {
	var value [16]byte
	if _, err := cryptorand.Read(value[:]); err != nil {
		return "", fmt.Errorf("generating opaque identifier: %w", err)
	}

	return hex.EncodeToString(value[:]), nil
}

func newPlayerToken() (string, [sha256.Size]byte, error) {
	var value [32]byte
	if _, err := cryptorand.Read(value[:]); err != nil {
		return "", [sha256.Size]byte{}, fmt.Errorf("generating player token: %w", err)
	}
	token := hex.EncodeToString(value[:])

	return token, sha256.Sum256([]byte(token)), nil
}

func choosePrompt(used map[string]struct{}) (string, error) {
	available := make([]string, 0, len(prompts.All)-len(used))
	for _, prompt := range prompts.All {
		if _, exists := used[prompt]; !exists {
			available = append(available, prompt)
		}
	}
	if len(available) == 0 {
		return "", errors.New("prompt pack has no unused prompts")
	}

	index, err := cryptorand.Int(cryptorand.Reader, big.NewInt(int64(len(available))))
	if err != nil {
		return "", fmt.Errorf("selecting game prompt: %w", err)
	}

	return available[index.Int64()], nil
}
