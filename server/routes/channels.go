package routes

import (
	"go.laravel.com/routing"
	"go.laravel.com/web"

	"app/services"
)

func Channels(channel *routing.Channels) {
	channel.PrivateRequest("rooms.{code}", func(r *web.Request) (bool, error) {
		return services.From(r).Rooms.AuthorizeChannel(r, r.PathValue("code"), r.BearerToken()), nil
	})
}
