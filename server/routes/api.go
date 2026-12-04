package routes

import (
	laravel "go.laravel.com"
	"go.laravel.com/config"
	"go.laravel.com/routing"
	"go.laravel.com/web"

	"app/handlers/rooms"
)

func API(route *routing.Router, cfg *config.Config) {
	route.Get("/version", version)

	route.Post("/rooms", rooms.Create)
	route.Post("/rooms/{code}/join", rooms.Join).Where("code", routing.Matches(`[A-Za-z0-9]{4}`))
	route.Get("/rooms/{code}", rooms.Show).Where("code", routing.Matches(`[A-Za-z0-9]{4}`))
	route.Post("/rooms/{code}/ready", rooms.Ready).Where("code", routing.Matches(`[A-Za-z0-9]{4}`))
	route.Post("/rooms/{code}/start", rooms.Start).Where("code", routing.Matches(`[A-Za-z0-9]{4}`))
	route.Post("/rooms/{code}/answers", rooms.Answer).Where("code", routing.Matches(`[A-Za-z0-9]{4}`))
	route.Post("/rooms/{code}/votes", rooms.Vote).Where("code", routing.Matches(`[A-Za-z0-9]{4}`))
	route.Post("/rooms/{code}/next", rooms.Next).Where("code", routing.Matches(`[A-Za-z0-9]{4}`))
}

func version(*web.Request) *web.Response {
	return web.JSON(map[string]string{"laravel": laravel.Version})
}
