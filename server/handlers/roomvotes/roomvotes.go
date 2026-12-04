package roomvotes

import (
	"go.laravel.com/validation"
	"go.laravel.com/validation/rule"
	"go.laravel.com/web"

	"app/handlers/roomapi"
	"app/services"
)

type StoreVoteInput struct {
	AnswerID string `json:"answer_id"`
}

func (f *StoreVoteInput) Rules() validation.Rules {
	return validation.For(f,
		rule.Field(&f.AnswerID, rule.Required, rule.Max(64)),
	)
}

func Store(r *web.Request) *web.Response {
	token, response := roomapi.RequirePlayerToken(r)
	if response != nil {
		return response
	}
	input, err := r.Validate[StoreVoteInput]()
	if err != nil {
		return web.Fail(err)
	}

	room, err := services.From(r).Rooms.SubmitVote(r, r.PathValue("code"), token, input.AnswerID)
	if err != nil {
		return roomapi.Error(err)
	}

	return web.JSON(roomapi.Response{Room: room})
}
