package rooms

import (
	"go.laravel.com/validation"
	"go.laravel.com/validation/rule"
	"go.laravel.com/web"

	"app/events"
	"app/handlers/roomapi"
	"app/services"
)

type CreateRoomInput struct {
	Name string `json:"name"`
}

func (f *CreateRoomInput) Rules() validation.Rules {
	return validation.For(f,
		rule.Field(&f.Name, rule.Required, rule.Max(services.RoomPlayerNameMaxChars)),
	)
}

func Create(r *web.Request) *web.Response {
	input, err := r.Validate[CreateRoomInput]()
	if err != nil {
		return web.Fail(err)
	}

	room, token, err := services.From(r).Rooms.Create(r, input.Name)
	if err != nil {
		return roomapi.Error(err)
	}

	return web.Created(roomapi.Response{Room: room, PlayerToken: token})
}

func Show(r *web.Request) *web.Response {
	token, response := roomapi.RequirePlayerToken(r)
	if response != nil {
		return response
	}

	room, ownAnswerID, err := services.From(r).Rooms.SnapshotForPlayer(r, r.PathValue("code"), token)
	if err != nil {
		return roomapi.Error(err)
	}

	var ownAnswerMarker *string
	if room.Phase == events.RoomVoting {
		ownAnswerMarker = &ownAnswerID
	}

	return web.JSON(roomapi.Response{Room: room, OwnAnswerID: ownAnswerMarker})
}
