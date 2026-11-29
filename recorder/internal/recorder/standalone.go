package recorder

import (
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/valyala/fasthttp"
)

// NewStandalone builds the API for the Fiber-owned HTTP listener.
func NewStandalone(db *pgxpool.Pool) (*fiber.App, error) {
	app, err := New(db)
	if err != nil {
		return nil, err
	}

	server := app.Server()
	server.ReadTimeout = 60 * time.Second
	server.WriteTimeout = 30 * time.Second
	server.IdleTimeout = 60 * time.Second
	server.ExpectHandler = func(ctx *fasthttp.RequestCtx) int {
		// fasthttp v1.78.0 flushes 100 Continue before refreshing the write deadline.
		// Set it on the connection: ctx.SetWriteDeadline would override the final
		// response's fresh deadline, which fasthttp sets after reading the body.
		if timeout := server.WriteTimeout; timeout > 0 {
			if err := ctx.Conn().SetWriteDeadline(time.Now().Add(timeout)); err != nil {
				return fasthttp.StatusInternalServerError
			}
		}
		return fasthttp.StatusContinue
	}
	return app, nil
}
