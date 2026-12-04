package feature_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"go.laravel.com/broadcasttest"
	"go.laravel.com/laraveltest"
	"go.laravel.com/webtest"

	"app/events"
	"app/prompts"
	"app/services"
	"app/tests"
)

type roomResponse struct {
	Room        events.RoomSnapshot `json:"room"`
	PlayerToken string              `json:"player_token"`
	OwnAnswerID string              `json:"own_answer_id"`
}

func TestRoomActionsInDifferentRoomsStayIndependentUnderConcurrency(t *testing.T) {
	client := tests.New(t)
	roomOne := roomWithPlayers(t, client, "Host One")
	client.Travel(15 * time.Second)
	roomTwo := roomWithPlayers(t, client, "Host Two")
	manager := services.From(client.Context()).Rooms

	type action struct {
		code  string
		token string
		text  string
	}

	actions := []action{
		{code: roomOne[0].Room.Code, token: roomOne[0].PlayerToken, text: "one room host answer"},
		{code: roomOne[0].Room.Code, token: roomOne[0].PlayerToken, text: "one room host answer"},
		{code: roomOne[0].Room.Code, token: roomOne[1].PlayerToken, text: "one room second answer"},
		{code: roomTwo[0].Room.Code, token: roomTwo[0].PlayerToken, text: "another room host answer"},
		{code: roomTwo[0].Room.Code, token: roomTwo[1].PlayerToken, text: "another room second answer"},
	}
	start := make(chan struct{})
	errorsByAction := make(chan error, len(actions))
	var wait sync.WaitGroup
	for _, next := range actions {
		wait.Add(1)
		go func(next action) {
			defer wait.Done()
			<-start
			_, err := manager.SubmitAnswer(client.Context(), next.code, next.token, next.text)
			errorsByAction <- err
		}(next)
	}
	close(start)
	wait.Wait()
	close(errorsByAction)

	successes := 0
	conflicts := 0
	for err := range errorsByAction {
		switch {
		case err == nil:
			successes++
		case err == services.ErrRoomConflict:
			conflicts++
		default:
			t.Errorf("room action returned %v", err)
		}
	}
	if successes != 4 || conflicts != 1 {
		t.Fatalf("got %d accepted and %d duplicate actions, want four accepted and one duplicate", successes, conflicts)
	}

	for _, room := range [][]roomResponse{roomOne, roomTwo} {
		updated := client.WithToken(room[0].PlayerToken).
			GetJSON("/api/rooms/" + room[0].Room.Code).
			AssertOK().JSON[roomResponse]()
		if updated.Room.AnswersCount != 2 || updated.Room.Phase != events.RoomAnswering {
			t.Errorf("room %s snapshot = phase %q with %d answers, want answering with two answers", updated.Room.Code, updated.Room.Phase, updated.Room.AnswersCount)
		}
	}
	if roomOne[0].Room.Players[0].ID == roomTwo[0].Room.Players[0].ID {
		t.Error("independent rooms reused the same host identity")
	}

	client.Travel(15 * time.Second)
	if err := client.Tick(services.RoomTickName); err != nil {
		t.Fatal(err)
	}

	firstVoting := client.WithToken(roomOne[0].PlayerToken).
		GetJSON("/api/rooms/" + roomOne[0].Room.Code).
		AssertOK().JSON[roomResponse]()
	secondStillAnswering := client.WithToken(roomTwo[0].PlayerToken).
		GetJSON("/api/rooms/" + roomTwo[0].Room.Code).
		AssertOK().JSON[roomResponse]()
	if firstVoting.Room.Phase != events.RoomVoting || secondStillAnswering.Room.Phase != events.RoomAnswering {
		t.Fatalf("room phases after one deadline: room one %q, room two %q", firstVoting.Room.Phase, secondStillAnswering.Room.Phase)
	}
	answerIDs := make(map[string]string, len(firstVoting.Room.Answers))
	for _, answer := range firstVoting.Room.Answers {
		answerIDs[answer.Text] = answer.ID
	}
	for _, vote := range []struct {
		player roomResponse
		answer string
	}{
		{roomOne[0], "one room second answer"},
		{roomOne[1], "one room host answer"},
		{roomOne[2], "one room host answer"},
	} {
		if _, err := manager.SubmitVote(client.Context(), roomOne[0].Room.Code, vote.player.PlayerToken, answerIDs[vote.answer]); err != nil {
			t.Fatalf("submit vote in room one: %v", err)
		}
	}

	firstResults := client.WithToken(roomOne[0].PlayerToken).
		GetJSON("/api/rooms/" + roomOne[0].Room.Code).
		AssertOK().JSON[roomResponse]()
	secondSnapshot := client.WithToken(roomTwo[0].PlayerToken).
		GetJSON("/api/rooms/" + roomTwo[0].Room.Code).
		AssertOK().JSON[roomResponse]()
	if firstResults.Room.Phase != events.RoomResults || firstResults.Room.Players[0].Score != 2 || firstResults.Room.Players[1].Score != 1 {
		t.Fatalf("room one results did not tally independently: %+v", firstResults.Room)
	}
	if secondSnapshot.Room.Phase != events.RoomAnswering || secondSnapshot.Room.VotesCount != 0 {
		t.Fatalf("room two inherited another room's vote state: %+v", secondSnapshot.Room)
	}
	for _, player := range secondSnapshot.Room.Players {
		if player.Score != 0 {
			t.Errorf("room two player %q inherited score %d", player.Name, player.Score)
		}
	}

	client.WithToken(roomOne[0].PlayerToken).
		GetJSON("/api/rooms/" + roomTwo[0].Room.Code).
		AssertStatus(http.StatusNotFound)
}

func TestRoomRequiresReadyPlayersAndEnforcesCapacity(t *testing.T) {
	client := tests.New(t)
	host := createRoom(t, client, "Host")
	if len(host.Room.Code) != 4 || host.Room.Code != strings.ToUpper(host.Room.Code) {
		t.Fatalf("room code = %q, want four uppercase letters or digits", host.Room.Code)
	}
	for _, char := range host.Room.Code {
		if !strings.ContainsRune("ABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789", char) {
			t.Fatalf("room code %q contains unsupported character %q", host.Room.Code, char)
		}
	}
	if len(host.PlayerToken) != 64 {
		t.Fatalf("player token has %d characters, want a 256-bit hex token", len(host.PlayerToken))
	}
	if host.Room.Phase != events.RoomLobby || len(host.Room.Players) != 1 {
		t.Fatalf("created room = %+v, want one-player lobby", host.Room)
	}

	client.WithToken(host.PlayerToken).
		PostJSON("/api/rooms/"+host.Room.Code+"/start", map[string]any{}).
		AssertStatus(http.StatusConflict)

	players := []roomResponse{host}
	for index := 2; index <= services.RoomMaxPlayers; index++ {
		players = append(players, joinRoom(t, client, host.Room.Code, fmt.Sprintf("Player %d", index)))
	}
	joinRoomRequest := client.PostJSON("/api/rooms/"+host.Room.Code+"/join", map[string]string{"name": "Too Many"})
	joinRoomRequest.AssertStatus(http.StatusConflict)

	for _, player := range players[:len(players)-1] {
		setReady(t, client, player, true)
	}
	client.WithToken(host.PlayerToken).
		PostJSON("/api/rooms/"+host.Room.Code+"/start", map[string]any{}).
		AssertStatus(http.StatusConflict)
	setReady(t, client, players[len(players)-1], true)

	started := client.WithToken(host.PlayerToken).
		PostJSON("/api/rooms/"+host.Room.Code+"/start", map[string]any{}).
		AssertOK().JSON[roomResponse]()
	if started.Room.Phase != events.RoomAnswering || started.Room.Round != 1 {
		t.Fatalf("started room = phase %q, round %d, want answering round 1", started.Room.Phase, started.Room.Round)
	}
}

func TestRoomAnswerAuthorsStayHiddenUntilResultsAndRoundsUseUniquePrompts(t *testing.T) {
	client := tests.New(t)
	broadcasts := broadcasttest.New(client)
	players := roomWithPlayers(t, client, "Host")
	roomCode := players[0].Room.Code
	seenPrompts := make(map[string]struct{}, services.RoomTotalRounds)
	client.WithToken(players[0].PlayerToken).
		GetJSON("/api/rooms/" + roomCode).
		AssertOK().AssertJSONMissingPath("own_answer_id")

	for round := 1; round <= services.RoomTotalRounds; round++ {
		started := client.WithToken(players[0].PlayerToken).
			GetJSON("/api/rooms/" + roomCode).
			AssertOK().JSON[roomResponse]()
		if _, exists := seenPrompts[started.Room.Prompt]; exists {
			t.Fatalf("prompt repeated in the same game at round %d: %q", round, started.Room.Prompt)
		}
		seenPrompts[started.Room.Prompt] = struct{}{}

		answers := []string{
			fmt.Sprintf("host answer for round %d", round),
			fmt.Sprintf("second answer for round %d", round),
			fmt.Sprintf("third answer for round %d", round),
		}
		for index, player := range players {
			response := client.WithToken(player.PlayerToken).
				PostJSON("/api/rooms/"+roomCode+"/answers", map[string]string{"answer": answers[index]}).
				AssertOK()
			if index == len(players)-1 {
				response.AssertJSONMissingPath("room.answers.0.player_id").
					AssertJSONMissingPath("room.answers.0.player_name")
			}
		}

		voting := client.WithToken(players[0].PlayerToken).
			GetJSON("/api/rooms/" + roomCode).
			AssertOK().JSON[roomResponse]()
		if voting.Room.Phase != events.RoomVoting || len(voting.Room.Answers) != len(players) {
			t.Fatalf("voting snapshot = phase %q with %d answers, want voting with %d answers", voting.Room.Phase, len(voting.Room.Answers), len(players))
		}
		answerIDs := make(map[string]string, len(voting.Room.Answers))
		for _, answer := range voting.Room.Answers {
			if answer.PlayerID != "" || answer.PlayerName != "" {
				t.Errorf("voting answer exposed its author: %+v", answer)
			}
			answerIDs[answer.Text] = answer.ID
		}
		for index, player := range players {
			callerSnapshot := client.WithToken(player.PlayerToken).
				GetJSON("/api/rooms/" + roomCode).
				AssertOK().JSON[roomResponse]()
			if want := answerIDs[answers[index]]; callerSnapshot.OwnAnswerID != want {
				t.Errorf("player %d own_answer_id = %q, want %q", index+1, callerSnapshot.OwnAnswerID, want)
			}
		}

		voteFor := []string{answers[1], answers[2], answers[0]}
		for index, player := range players {
			client.WithToken(player.PlayerToken).
				PostJSON("/api/rooms/"+roomCode+"/votes", map[string]string{"answer_id": answerIDs[voteFor[index]]}).
				AssertOK()
		}

		results := client.WithToken(players[0].PlayerToken).
			GetJSON("/api/rooms/" + roomCode).
			AssertOK().JSON[roomResponse]()
		if results.Room.Phase != events.RoomResults || results.Room.Finished != (round == services.RoomTotalRounds) {
			t.Fatalf("results snapshot = phase %q, finished %v at round %d", results.Room.Phase, results.Room.Finished, round)
		}
		if len(results.Room.Answers) != len(players) {
			t.Fatalf("results exposed %d answers, want %d", len(results.Room.Answers), len(players))
		}
		for _, answer := range results.Room.Answers {
			if answer.PlayerID == "" || answer.PlayerName == "" {
				t.Errorf("results did not reveal answer author: %+v", answer)
			}
		}
		for _, player := range results.Room.Players {
			if player.Score != round {
				t.Errorf("player %q score = %d after round %d, want one point per round", player.Name, player.Score, round)
			}
		}
		client.WithToken(players[0].PlayerToken).
			GetJSON("/api/rooms/" + roomCode).
			AssertOK().AssertJSONMissingPath("own_answer_id")

		if round < services.RoomTotalRounds {
			client.WithToken(players[0].PlayerToken).
				PostJSON("/api/rooms/"+roomCode+"/next", map[string]any{}).
				AssertOK()
		}
	}

	if len(seenPrompts) != services.RoomTotalRounds {
		t.Fatalf("game used %d unique prompts across %d rounds", len(seenPrompts), services.RoomTotalRounds)
	}
	client.WithToken(players[0].PlayerToken).
		PostJSON("/api/rooms/"+roomCode+"/next", map[string]any{}).
		AssertStatus(http.StatusConflict)

	broadcasts.AssertBroadcasted(func(event events.RoomUpdated, broadcast broadcasttest.Broadcast) bool {
		if event.Room.Phase != events.RoomVoting {
			return false
		}
		payload, err := json.Marshal(event)
		if err != nil {
			t.Errorf("marshal room update: %v", err)
			return false
		}
		var fields map[string]any
		if err := json.Unmarshal(payload, &fields); err != nil {
			t.Errorf("unmarshal room update: %v", err)
			return false
		}
		if _, exposed := fields["own_answer_id"]; exposed {
			t.Error("room update exposed a caller-only answer marker")
			return false
		}
		roomFields, _ := fields["room"].(map[string]any)
		if _, exposed := roomFields["own_answer_id"]; exposed {
			t.Error("room update exposed the caller-only answer marker")
			return false
		}
		if len(broadcast.Channels) != 1 || broadcast.Channels[0].String() != "private-rooms."+roomCode {
			return false
		}
		if broadcast.Queued {
			t.Error("room update was queued instead of broadcast immediately")
		}
		for _, answer := range event.Room.Answers {
			if answer.PlayerID != "" || answer.PlayerName != "" {
				return false
			}
		}

		return true
	})
}

func TestRoomTickAdvancesExpiredAnswersAndRemovesIdleRooms(t *testing.T) {
	client := tests.New(t)
	broadcasts := broadcasttest.New(client)
	idleRoom := createRoom(t, client, "Idle Host")
	setReady(t, client, idleRoom, true)
	players := roomWithPlayers(t, client, "Host")
	roomCode := players[0].Room.Code

	for _, player := range players[:2] {
		client.WithToken(player.PlayerToken).
			PostJSON("/api/rooms/"+roomCode+"/answers", map[string]string{"answer": "submitted before the deadline"}).
			AssertOK()
	}
	client.Travel(services.RoomAnswerWindow)
	if err := client.Tick(services.RoomTickName); err != nil {
		t.Fatal(err)
	}
	updated := client.WithToken(players[0].PlayerToken).
		GetJSON("/api/rooms/" + roomCode).
		AssertOK().JSON[roomResponse]()
	if updated.Room.Phase != events.RoomVoting || updated.Room.AnswersCount != 2 {
		t.Fatalf("expired room = phase %q with %d answers, want voting with two submitted answers", updated.Room.Phase, updated.Room.AnswersCount)
	}

	client.Travel(services.RoomIdleTTL - services.RoomAnswerWindow - time.Second)
	client.WithToken(idleRoom.PlayerToken).
		PostJSON("/api/rooms/"+idleRoom.Room.Code+"/ready", map[string]bool{"ready": true}).
		AssertOK()
	client.Travel(time.Second)
	if err := client.Tick(services.RoomTickName); err != nil {
		t.Fatal(err)
	}
	client.WithToken(idleRoom.PlayerToken).
		GetJSON("/api/rooms/" + idleRoom.Room.Code).
		AssertStatus(http.StatusNotFound)
	client.WithToken(players[0].PlayerToken).
		GetJSON("/api/rooms/"+roomCode).
		AssertOK().AssertJSONPath("room.phase", string(events.RoomVoting))

	client.Travel(services.RoomAnswerWindow)
	if err := client.Tick(services.RoomTickName); err != nil {
		t.Fatal(err)
	}
	client.WithToken(players[0].PlayerToken).
		GetJSON("/api/rooms/" + roomCode).
		AssertStatus(http.StatusNotFound)

	broadcasts.AssertBroadcasted(func(event events.RoomUpdated, _ broadcasttest.Broadcast) bool {
		return event.Room.Code == roomCode && event.Room.Phase == events.RoomVoting
	})
}

func TestRoomBroadcastFailuresKeepStateAndRetryLatestSnapshot(t *testing.T) {
	client := tests.New(t)
	var broadcastsMu sync.Mutex
	shouldFail := true
	var sent []events.RoomSnapshot
	manager := services.NewRoomManagerWithBroadcaster(func(_ context.Context, snapshot events.RoomSnapshot) error {
		broadcastsMu.Lock()
		defer broadcastsMu.Unlock()

		sent = append(sent, snapshot)
		if shouldFail {
			return errors.New("Reverb unavailable")
		}

		return nil
	})
	services.From(client.Context()).Rooms = manager

	players := roomWithPlayers(t, client, "First Host")
	roomCode := players[0].Room.Code
	for _, player := range players[:2] {
		client.WithToken(player.PlayerToken).
			PostJSON("/api/rooms/"+roomCode+"/answers", map[string]string{"answer": "submitted before the deadline"}).
			AssertOK()
	}
	client.Travel(services.RoomAnswerWindow)
	voting := client.WithToken(players[0].PlayerToken).
		GetJSON("/api/rooms/" + roomCode).
		AssertOK().JSON[roomResponse]()
	if voting.Room.Phase != events.RoomVoting || voting.Room.AnswersCount != 2 {
		t.Fatalf("snapshot-triggered expiry returned phase %q with %d answers, want voting with two", voting.Room.Phase, voting.Room.AnswersCount)
	}

	setBroadcastFailure := func(shouldFailValue bool) {
		broadcastsMu.Lock()
		shouldFail = shouldFailValue
		broadcastsMu.Unlock()
	}
	latestBroadcast := func(code string) (events.RoomSnapshot, bool) {
		broadcastsMu.Lock()
		defer broadcastsMu.Unlock()

		for index := len(sent) - 1; index >= 0; index-- {
			if sent[index].Code == code {
				return sent[index], true
			}
		}
		return events.RoomSnapshot{}, false
	}
	broadcastCount := func(code string) int {
		broadcastsMu.Lock()
		defer broadcastsMu.Unlock()

		count := 0
		for _, snapshot := range sent {
			if snapshot.Code == code {
				count++
			}
		}

		return count
	}
	setBroadcastFailure(false)
	firstAttempts := broadcastCount(roomCode)
	if err := client.Tick(services.RoomTickName); err != nil {
		t.Fatal(err)
	}
	firstRetry, exists := latestBroadcast(roomCode)
	if !exists || firstRetry.Phase != events.RoomVoting || firstRetry.AnswersCount != 2 {
		t.Fatalf("first room retry = %+v, want latest voting snapshot with two answers", firstRetry)
	}
	if got := broadcastCount(roomCode) - firstAttempts; got != 1 {
		t.Fatalf("first tick retried %d snapshots for one room, want only the latest", got)
	}

	secondRoom := roomWithPlayers(t, client, "Second Host")
	secondCode := secondRoom[0].Room.Code
	for _, player := range secondRoom[:2] {
		client.WithToken(player.PlayerToken).
			PostJSON("/api/rooms/"+secondCode+"/answers", map[string]string{"answer": "submitted before the deadline"}).
			AssertOK()
	}
	setBroadcastFailure(true)
	client.Travel(services.RoomAnswerWindow)
	if err := client.Tick(services.RoomTickName); err != nil {
		t.Fatal(err)
	}
	secondVoting := client.WithToken(secondRoom[0].PlayerToken).
		GetJSON("/api/rooms/" + secondCode).
		AssertOK().JSON[roomResponse]()
	if secondVoting.Room.Phase != events.RoomVoting || secondVoting.Room.AnswersCount != 2 {
		t.Fatalf("tick-triggered expiry returned phase %q with %d answers, want voting with two", secondVoting.Room.Phase, secondVoting.Room.AnswersCount)
	}

	setBroadcastFailure(false)
	secondAttempts := broadcastCount(secondCode)
	if err := client.Tick(services.RoomTickName); err != nil {
		t.Fatal(err)
	}
	secondRetry, exists := latestBroadcast(secondCode)
	if !exists || secondRetry.Phase != events.RoomVoting || secondRetry.AnswersCount != 2 {
		t.Fatalf("second room retry = %+v, want latest voting snapshot with two answers", secondRetry)
	}
	if got := broadcastCount(secondCode) - secondAttempts; got != 1 {
		t.Fatalf("second tick retried %d snapshots for one room, want only the latest", got)
	}
}

func TestRoomRejectsInvalidDuplicateLateCrossRoomAndExpiredTokenActions(t *testing.T) {
	client := tests.New(t)
	players := roomWithPlayers(t, client, "Host")
	roomCode := players[0].Room.Code
	otherRoom := createRoom(t, client, "Other Host")

	client.WithToken(otherRoom.PlayerToken).
		GetJSON("/api/rooms/" + roomCode).
		AssertStatus(http.StatusNotFound)
	client.GetJSON("/api/rooms/" + roomCode).AssertStatus(http.StatusUnauthorized)

	client.WithToken(players[0].PlayerToken).
		PostJSON("/api/rooms/"+roomCode+"/answers", map[string]string{"answer": strings.Repeat("x", services.RoomAnswerMaxChars+1)}).
		AssertStatus(http.StatusUnprocessableEntity)
	client.WithToken(players[0].PlayerToken).
		PostJSON("/api/rooms/"+roomCode+"/answers", map[string]string{"answer": "first answer"}).
		AssertOK()
	client.WithToken(players[0].PlayerToken).
		PostJSON("/api/rooms/"+roomCode+"/answers", map[string]string{"answer": "duplicate answer"}).
		AssertStatus(http.StatusConflict)
	client.WithToken(players[1].PlayerToken).
		PostJSON("/api/rooms/"+roomCode+"/answers", map[string]string{"answer": "second answer"}).
		AssertOK()

	client.Travel(services.RoomAnswerWindow)
	client.WithToken(players[2].PlayerToken).
		PostJSON("/api/rooms/"+roomCode+"/answers", map[string]string{"answer": "late answer"}).
		AssertStatus(http.StatusConflict)

	voting := client.WithToken(players[0].PlayerToken).
		GetJSON("/api/rooms/" + roomCode).
		AssertOK().JSON[roomResponse]()
	if voting.Room.Phase != events.RoomVoting || voting.Room.AnswersCount != 2 {
		t.Fatalf("late-answer transition left room in %q with %d answers", voting.Room.Phase, voting.Room.AnswersCount)
	}
	answerIDs := make(map[string]string, len(voting.Room.Answers))
	for _, answer := range voting.Room.Answers {
		answerIDs[answer.Text] = answer.ID
	}
	client.WithToken(players[0].PlayerToken).
		PostJSON("/api/rooms/"+roomCode+"/votes", map[string]string{"answer_id": answerIDs["first answer"]}).
		AssertStatus(http.StatusUnprocessableEntity)
	client.WithToken(players[0].PlayerToken).
		PostJSON("/api/rooms/"+roomCode+"/votes", map[string]string{"answer_id": answerIDs["second answer"]}).
		AssertOK()
	client.WithToken(players[0].PlayerToken).
		PostJSON("/api/rooms/"+roomCode+"/votes", map[string]string{"answer_id": answerIDs["second answer"]}).
		AssertStatus(http.StatusConflict)
	client.WithToken(players[1].PlayerToken).
		PostJSON("/api/rooms/"+roomCode+"/votes", map[string]string{"answer_id": answerIDs["first answer"]}).
		AssertOK()
	client.WithToken(players[2].PlayerToken).
		PostJSON("/api/rooms/"+roomCode+"/votes", map[string]string{"answer_id": answerIDs["first answer"]}).
		AssertOK()

	client.Travel(services.RoomIdleTTL)
	if err := client.Tick(services.RoomTickName); err != nil {
		t.Fatal(err)
	}
	client.WithToken(players[0].PlayerToken).
		PostJSON("/api/rooms/"+roomCode+"/next", map[string]any{}).
		AssertStatus(http.StatusNotFound)
}

func TestRoomPrivateChannelRequiresTheMatchingGuestToken(t *testing.T) {
	client := tests.New(t, laraveltest.Env(map[string]string{
		"BROADCAST_CONNECTION": "reverb",
		"REVERB_APP_ID":        "room-tests",
		"REVERB_APP_KEY":       "room-test-key",
		"REVERB_APP_SECRET":    "room-test-secret",
	}))
	first := createRoom(t, client, "First Host")
	second := createRoom(t, client, "Second Host")

	subscribe := func(token, code string) *webtest.Response {
		return client.WithToken(token).Post("/broadcasting/auth", url.Values{
			"socket_id":    {"123.456"},
			"channel_name": {"private-rooms." + code},
		})
	}

	subscribe(first.PlayerToken, first.Room.Code).AssertOK()
	subscribe(second.PlayerToken, first.Room.Code).AssertStatus(http.StatusForbidden)
	subscribe("not-a-room-token", first.Room.Code).AssertStatus(http.StatusForbidden)
	client.Post("/broadcasting/auth", url.Values{
		"socket_id":    {"123.456"},
		"channel_name": {"private-rooms." + first.Room.Code},
	}).AssertStatus(http.StatusForbidden)
}

func TestRoomPromptPackHasAtLeast150DistinctPrompts(t *testing.T) {
	unique := make(map[string]struct{}, len(prompts.All))
	for _, prompt := range prompts.All {
		key := strings.ToLower(strings.TrimSpace(prompt))
		if key == "" {
			t.Fatal("prompt pack contains an empty prompt")
		}
		if _, exists := unique[key]; exists {
			t.Fatalf("prompt pack contains a duplicate prompt: %q", prompt)
		}
		unique[key] = struct{}{}
	}
	if len(unique) < 150 {
		t.Fatalf("prompt pack contains %d distinct authored prompts, want at least 150", len(unique))
	}
}

func createRoom(t *testing.T, client *laraveltest.Client, name string) roomResponse {
	t.Helper()

	return client.PostJSON("/api/rooms", map[string]string{"name": name}).
		AssertCreated().JSON[roomResponse]()
}

func joinRoom(t *testing.T, client *laraveltest.Client, code, name string) roomResponse {
	t.Helper()

	return client.PostJSON("/api/rooms/"+code+"/join", map[string]string{"name": name}).
		AssertCreated().JSON[roomResponse]()
}

func roomWithPlayers(t *testing.T, client *laraveltest.Client, hostName string) []roomResponse {
	t.Helper()

	host := createRoom(t, client, hostName)
	players := []roomResponse{
		host,
		joinRoom(t, client, host.Room.Code, "Second Player"),
		joinRoom(t, client, host.Room.Code, "Third Player"),
	}
	for _, player := range players {
		setReady(t, client, player, true)
	}
	client.WithToken(host.PlayerToken).
		PostJSON("/api/rooms/"+host.Room.Code+"/start", map[string]any{}).
		AssertOK()

	return players
}

func setReady(t *testing.T, client *laraveltest.Client, player roomResponse, ready bool) {
	t.Helper()

	client.WithToken(player.PlayerToken).
		PostJSON("/api/rooms/"+player.Room.Code+"/ready", map[string]bool{"ready": ready}).
		AssertOK()
}
