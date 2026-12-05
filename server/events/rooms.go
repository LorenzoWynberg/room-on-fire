package events

import (
	"fmt"
	"time"

	"go.laravel.com/broadcast"
)

type RoomPhase string

const (
	RoomLobby     RoomPhase = "lobby"
	RoomAnswering RoomPhase = "answering"
	RoomVoting    RoomPhase = "voting"
	RoomResults   RoomPhase = "results"
)

type RoomSnapshot struct {
	Revision     string       `json:"revision"`
	Code         string       `json:"code"`
	Phase        RoomPhase    `json:"phase"`
	Round        int          `json:"round"`
	TotalRounds  int          `json:"total_rounds"`
	Finished     bool         `json:"finished"`
	HostPlayerID string       `json:"host_player_id"`
	Prompt       string       `json:"prompt,omitempty"`
	Deadline     *time.Time   `json:"deadline,omitempty"`
	AnswersCount int          `json:"answers_count"`
	VotesCount   int          `json:"votes_count"`
	Players      []RoomPlayer `json:"players"`
	Answers      []RoomAnswer `json:"answers"`
}

type RoomPlayer struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Ready bool   `json:"ready"`
	Score int    `json:"score"`
}

type RoomAnswer struct {
	ID         string `json:"id"`
	Text       string `json:"text"`
	PlayerID   string `json:"player_id,omitempty"`
	PlayerName string `json:"player_name,omitempty"`
}

type RoomUpdated struct {
	Room RoomSnapshot `json:"room"`
}

func (e RoomUpdated) BroadcastOn() []broadcast.Channel {
	return []broadcast.Channel{broadcast.Private(fmt.Sprintf("rooms.%s", e.Room.Code))}
}

func (RoomUpdated) BroadcastAs() string {
	return "room.updated"
}

func (RoomUpdated) BroadcastNow() bool {
	return true
}
