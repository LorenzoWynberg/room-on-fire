package services

import (
	"context"

	laravel "go.laravel.com"
	"go.laravel.com/config"
)

type Services struct {
	Rooms *RoomManager
}

func New(env *config.Env, app *laravel.App) Services {
	return Services{Rooms: NewRoomManager()}
}

func From(ctx context.Context) *Services {
	return laravel.ServicesOf[*Services](ctx)
}
