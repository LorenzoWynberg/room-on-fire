package roomanswers

import (
	"go.laravel.com/validation"
	"go.laravel.com/validation/rule"
	"go.laravel.com/web"

	"app/handlers/roomapi"
	"app/services"
)

type StoreAnswerInput struct {
	Answer string `json:"answer"`
}

func (f *StoreAnswerInput) Rules() validation.Rules {
	return validation.For(f,
		rule.Field(&f.Answer, rule.Required, rule.Max(services.RoomAnswerMaxChars)),
	)
}

func Store(r *web.Request) *web.Response {
	token, response := roomapi.RequirePlayerToken(r)
	if response != nil {
		return response
	}
	input, err := r.Validate[StoreAnswerInput]()
	if err != nil {
		return web.Fail(err)
	}

	room, err := services.From(r).Rooms.SubmitAnswer(r, r.PathValue("code"), token, input.Answer)
	if err != nil {
		return roomapi.Error(err)
	}

	return web.JSON(roomapi.Response{Room: room})
}
