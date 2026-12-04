package roundadvances

import (
	"go.laravel.com/web"

	"app/handlers/roomapi"
	"app/services"
)

func Store(r *web.Request) *web.Response {
	token, response := roomapi.RequirePlayerToken(r)
	if response != nil {
		return response
	}

	room, err := services.From(r).Rooms.NextRound(r, r.PathValue("code"), token)
	if err != nil {
		return roomapi.Error(err)
	}

	return web.JSON(roomapi.Response{Room: room})
}
