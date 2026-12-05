package feature_test

import (
	"net/http"
	"strconv"
	"testing"
	"time"

	"go.laravel.com/broadcasttest"
	"go.laravel.com/laraveltest"

	"app/events"
	"app/handlers/roomapi"
	"app/services"
	"app/tests"
)

func tickRooms(t *testing.T, client *laraveltest.Client) {
	t.Helper()

	ctx := client.Context()
	if err := services.From(ctx).Rooms.Tick(ctx); err != nil {
		t.Fatal(err)
	}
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
	tickRooms(t, client)
	updated := client.WithToken(players[0].PlayerToken).
		GetJSON("/api/rooms/" + roomCode).
		AssertOK().JSON[roomapi.Response]()
	if updated.Room.Phase != events.RoomVoting || updated.Room.AnswersCount != 2 {
		t.Fatalf("expired room = phase %q with %d answers, want voting with two submitted answers", updated.Room.Phase, updated.Room.AnswersCount)
	}

	client.Travel(services.RoomIdleTTL - services.RoomAnswerWindow - time.Second)
	client.WithToken(idleRoom.PlayerToken).
		PostJSON("/api/rooms/"+idleRoom.Room.Code+"/ready", map[string]bool{"ready": true}).
		AssertOK()
	client.Travel(time.Second)
	tickRooms(t, client)
	client.WithToken(idleRoom.PlayerToken).
		GetJSON("/api/rooms/" + idleRoom.Room.Code).
		AssertStatus(http.StatusNotFound)
	client.WithToken(players[0].PlayerToken).
		GetJSON("/api/rooms/"+roomCode).
		AssertOK().AssertJSONPath("room.phase", string(events.RoomVoting))

	client.Travel(services.RoomAnswerWindow)
	tickRooms(t, client)
	client.WithToken(players[0].PlayerToken).
		GetJSON("/api/rooms/" + roomCode).
		AssertStatus(http.StatusNotFound)

	broadcasts.AssertBroadcasted(func(event events.RoomUpdated, _ broadcasttest.Broadcast) bool {
		if event.Room.Code != roomCode || event.Room.Phase != events.RoomVoting {
			return false
		}

		broadcastRevision, err := strconv.ParseUint(event.Room.Revision, 10, 64)
		if err != nil {
			t.Errorf("tick broadcast revision %q is invalid: %v", event.Room.Revision, err)
			return false
		}
		responseRevision, err := strconv.ParseUint(updated.Room.Revision, 10, 64)
		if err != nil {
			t.Errorf("snapshot response revision %q is invalid: %v", updated.Room.Revision, err)
			return false
		}

		return broadcastRevision < responseRevision
	})
}
