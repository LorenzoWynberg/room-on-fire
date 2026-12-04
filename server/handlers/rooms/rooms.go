package rooms

import (
	"errors"
	"net/http"
	"strings"

	"go.laravel.com/validation"
	"go.laravel.com/validation/rule"
	"go.laravel.com/web"

	"app/events"
	"app/services"
)

type RoomResponse struct {
	Room        events.RoomSnapshot `json:"room"`
	PlayerToken string              `json:"player_token,omitempty"`
}

type CreateRoomInput struct {
	Name string `json:"name"`
}

func (f *CreateRoomInput) Rules() validation.Rules {
	return validation.For(f,
		rule.Field(&f.Name, rule.Required, rule.Max(24)),
	)
}

type JoinRoomInput struct {
	Name string `json:"name"`
}

func (f *JoinRoomInput) Rules() validation.Rules {
	return validation.For(f,
		rule.Field(&f.Name, rule.Required, rule.Max(24)),
	)
}

type SetReadyInput struct {
	Ready *bool `json:"ready"`
}

func (f *SetReadyInput) Rules() validation.Rules {
	return validation.For(f,
		rule.Field(&f.Ready, rule.Required),
	)
}

type SubmitAnswerInput struct {
	Answer string `json:"answer"`
}

func (f *SubmitAnswerInput) Rules() validation.Rules {
	return validation.For(f,
		rule.Field(&f.Answer, rule.Required, rule.Max(services.RoomAnswerMaxChars)),
	)
}

type SubmitVoteInput struct {
	AnswerID string `json:"answer_id"`
}

func (f *SubmitVoteInput) Rules() validation.Rules {
	return validation.For(f,
		rule.Field(&f.AnswerID, rule.Required, rule.Max(64)),
	)
}

func Create(r *web.Request) *web.Response {
	input, err := r.Validate[CreateRoomInput]()
	if err != nil {
		return web.Fail(err)
	}

	room, token, err := services.From(r).Rooms.Create(r, input.Name)
	if err != nil {
		return roomError(err)
	}

	return web.Created(RoomResponse{Room: room, PlayerToken: token})
}

func Join(r *web.Request) *web.Response {
	input, err := r.Validate[JoinRoomInput]()
	if err != nil {
		return web.Fail(err)
	}

	room, token, err := services.From(r).Rooms.Join(r, r.PathValue("code"), input.Name)
	if err != nil {
		return roomError(err)
	}

	return web.Created(RoomResponse{Room: room, PlayerToken: token})
}

func Show(r *web.Request) *web.Response {
	token, response := requirePlayerToken(r)
	if response != nil {
		return response
	}

	room, err := services.From(r).Rooms.Snapshot(r, r.PathValue("code"), token)
	if err != nil {
		return roomError(err)
	}

	return web.JSON(RoomResponse{Room: room})
}

func Ready(r *web.Request) *web.Response {
	token, response := requirePlayerToken(r)
	if response != nil {
		return response
	}
	input, err := r.Validate[SetReadyInput]()
	if err != nil {
		return web.Fail(err)
	}
	if input.Ready == nil {
		return web.Abort(http.StatusUnprocessableEntity)
	}

	room, err := services.From(r).Rooms.SetReady(r, r.PathValue("code"), token, *input.Ready)
	if err != nil {
		return roomError(err)
	}

	return web.JSON(RoomResponse{Room: room})
}

func Start(r *web.Request) *web.Response {
	token, response := requirePlayerToken(r)
	if response != nil {
		return response
	}

	room, err := services.From(r).Rooms.Start(r, r.PathValue("code"), token)
	if err != nil {
		return roomError(err)
	}

	return web.JSON(RoomResponse{Room: room})
}

func Answer(r *web.Request) *web.Response {
	token, response := requirePlayerToken(r)
	if response != nil {
		return response
	}
	input, err := r.Validate[SubmitAnswerInput]()
	if err != nil {
		return web.Fail(err)
	}

	room, err := services.From(r).Rooms.SubmitAnswer(r, r.PathValue("code"), token, input.Answer)
	if err != nil {
		return roomError(err)
	}

	return web.JSON(RoomResponse{Room: room})
}

func Vote(r *web.Request) *web.Response {
	token, response := requirePlayerToken(r)
	if response != nil {
		return response
	}
	input, err := r.Validate[SubmitVoteInput]()
	if err != nil {
		return web.Fail(err)
	}

	room, err := services.From(r).Rooms.SubmitVote(r, r.PathValue("code"), token, input.AnswerID)
	if err != nil {
		return roomError(err)
	}

	return web.JSON(RoomResponse{Room: room})
}

func Next(r *web.Request) *web.Response {
	token, response := requirePlayerToken(r)
	if response != nil {
		return response
	}

	room, err := services.From(r).Rooms.NextRound(r, r.PathValue("code"), token)
	if err != nil {
		return roomError(err)
	}

	return web.JSON(RoomResponse{Room: room})
}

func requirePlayerToken(r *web.Request) (string, *web.Response) {
	token := strings.TrimSpace(r.BearerToken())
	if token == "" {
		return "", web.Abort(http.StatusUnauthorized)
	}

	return token, nil
}

func roomError(err error) *web.Response {
	switch {
	case errors.Is(err, services.ErrRoomNotFound):
		return web.Abort(http.StatusNotFound)
	case errors.Is(err, services.ErrRoomForbidden):
		return web.Abort(http.StatusForbidden)
	case errors.Is(err, services.ErrRoomConflict):
		return web.Abort(http.StatusConflict)
	case errors.Is(err, services.ErrRoomInvalid):
		return web.Abort(http.StatusUnprocessableEntity)
	default:
		return web.Fail(err)
	}
}
