// Package recorder implements the OwnTracks HTTP API shared by the VPS and Vercel entry points.
package recorder

import (
	"context"
	"errors"
	"log"
	"os"
	"strconv"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

const version = "1.0.7" // Recorder API compatibility version.

type app struct {
	db *pgxpool.Pool
}

// New builds the API around the caller's pool and optional transport middleware.
// Schema migrations run separately.
func New(db *pgxpool.Pool, middleware ...fiber.Handler) (*fiber.App, error) {
	bodyLimit := 64 << 10
	if value := os.Getenv("RECORDER_BODY_LIMIT_BYTES"); value != "" {
		n, err := strconv.Atoi(value)
		if err != nil || n <= 0 {
			return nil, errors.New("RECORDER_BODY_LIMIT_BYTES must be a positive integer in bytes")
		}
		bodyLimit = n
	}

	a := app{db}
	f := fiber.New(fiber.Config{BodyLimit: bodyLimit})
	for _, handler := range middleware {
		f.Use(handler)
	}
	f.Get("/healthz", func(c fiber.Ctx) error {
		ctx, cancel := context.WithTimeout(c.Context(), 2*time.Second)
		defer cancel()
		if err := db.Ping(ctx); err != nil {
			return c.SendStatus(503)
		}
		return c.SendStatus(204)
	})

	f.Use(a.auth)
	f.Post("/pub", a.publish)
	for path, handler := range map[string]fiber.Handler{
		"last":      a.last,
		"locations": a.history,
		"list":      a.list,
		"version":   func(c fiber.Ctx) error { return c.JSON(fiber.Map{"version": version, "git": "owntracks-go"}) },
	} {
		f.Get("/api/0/"+path, handler)
		f.Post("/api/0/"+path, handler)
	}
	return f, nil
}

// OpenDB opens the pool used by the HTTP API or the local admin CLI.
func OpenDB(ctx context.Context) (*pgxpool.Pool, error) {
	url := os.Getenv("DATABASE_URL")
	if url == "" {
		return nil, errors.New("DATABASE_URL is required")
	}
	config, err := pgxpool.ParseConfig(url)
	if err != nil {
		return nil, errors.New("invalid DATABASE_URL")
	}

	// Avoid relying on prepared statements surviving across pooled transactions.
	if os.Getenv("PGX_EXEC_MODE") != "prepared" {
		config.ConnConfig.DefaultQueryExecMode = pgx.QueryExecModeExec
	}
	config.MaxConns = min(config.MaxConns, 8)
	return pgxpool.NewWithConfig(ctx, config)
}

func field(c fiber.Ctx, key string) string {
	if v := c.Query(key); v != "" {
		return v
	}
	if v := c.FormValue(key); v != "" {
		return v
	}
	return c.Get("X-Limit-" + key)
}

func jsonBytes(c fiber.Ctx, b []byte) error {
	c.Type("json")
	return c.Send(b)
}

func dbFailure(err error) error {
	log.Printf("database operation failed: %T", err)
	return fiber.ErrServiceUnavailable
}
