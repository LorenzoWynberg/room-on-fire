package roomapi

import (
	"errors"
	"net/http"
	"strings"

	"go.laravel.com/web"

	"app/events"
	"app/services"
)

type Response struct {
	Room        events.RoomSnapshot `json:"room"`
	PlayerToken string              `json:"player_token,omitempty"`
	OwnAnswerID *string             `json:"own_answer_id,omitempty"`
}

func RequirePlayerToken(r *web.Request) (string, *web.Response) {
	token := strings.TrimSpace(r.BearerToken())
	if token == "" {
		return "", web.Abort(http.StatusUnauthorized)
	}

	return token, nil
}

func Error(err error) *web.Response {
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
