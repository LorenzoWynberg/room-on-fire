package roomplayers

import (
	"net/http"

	"go.laravel.com/validation"
	"go.laravel.com/validation/rule"
	"go.laravel.com/web"

	"app/handlers/roomapi"
	"app/services"
)

type StorePlayerInput struct {
	Name string `json:"name"`
}

func (f *StorePlayerInput) Rules() validation.Rules {
	return validation.For(f,
		rule.Field(&f.Name, rule.Required, rule.Max(services.RoomPlayerNameMaxChars)),
	)
}

func Store(r *web.Request) *web.Response {
	input, err := r.Validate[StorePlayerInput]()
	if err != nil {
		return web.Fail(err)
	}

	room, token, err := services.From(r).Rooms.Join(r, r.PathValue("code"), input.Name)
	if err != nil {
		return roomapi.Error(err)
	}

	return web.Created(roomapi.Response{Room: room, PlayerToken: token})
}

type UpdatePlayerReadinessInput struct {
	Ready *bool `json:"ready"`
}

func (f *UpdatePlayerReadinessInput) Rules() validation.Rules {
	return validation.For(f,
		rule.Field(&f.Ready, rule.Required),
	)
}

func Update(r *web.Request) *web.Response {
	token, response := roomapi.RequirePlayerToken(r)
	if response != nil {
		return response
	}
	input, err := r.Validate[UpdatePlayerReadinessInput]()
	if err != nil {
		return web.Fail(err)
	}
	if input.Ready == nil {
		return web.Abort(http.StatusUnprocessableEntity)
	}

	room, err := services.From(r).Rooms.SetReady(r, r.PathValue("code"), token, *input.Ready)
	if err != nil {
		return roomapi.Error(err)
	}

	return web.JSON(roomapi.Response{Room: room})
}
