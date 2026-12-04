package routes

import (
	laravel "go.laravel.com"
	"go.laravel.com/config"
	"go.laravel.com/routing"
	"go.laravel.com/web"

	"app/handlers/roomanswers"
	"app/handlers/roomplayers"
	"app/handlers/rooms"
	"app/handlers/roomstarts"
	"app/handlers/roomvotes"
	"app/handlers/roundadvances"
)

func API(route *routing.Router, cfg *config.Config) {
	route.Get("/version", version)

	route.Post("/rooms", rooms.Create)
	route.Post("/rooms/{code}/join", roomplayers.Store).Where("code", routing.Matches(`[A-Za-z0-9]{4}`))
	route.Get("/rooms/{code}", rooms.Show).Where("code", routing.Matches(`[A-Za-z0-9]{4}`))
	route.Post("/rooms/{code}/ready", roomplayers.Update).Where("code", routing.Matches(`[A-Za-z0-9]{4}`))
	route.Post("/rooms/{code}/start", roomstarts.Store).Where("code", routing.Matches(`[A-Za-z0-9]{4}`))
	route.Post("/rooms/{code}/answers", roomanswers.Store).Where("code", routing.Matches(`[A-Za-z0-9]{4}`))
	route.Post("/rooms/{code}/votes", roomvotes.Store).Where("code", routing.Matches(`[A-Za-z0-9]{4}`))
	route.Post("/rooms/{code}/next", roundadvances.Store).Where("code", routing.Matches(`[A-Za-z0-9]{4}`))
}

func version(*web.Request) *web.Response {
	return web.JSON(map[string]string{"laravel": laravel.Version})
}
