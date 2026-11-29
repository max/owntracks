package handler

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jackc/pgx/v5/tracelog"
	"github.com/max/owntracks/recorder/internal/recorder"
)

func TestVercelRequestContext(t *testing.T) {
	type valueKey struct{}
	watchdog, expire := context.WithTimeout(t.Context(), 5*time.Second)
	defer expire()
	ctx, cancel := context.WithCancelCause(context.WithValue(watchdog, valueKey{}, "first"))
	cause := errors.New("request canceled")
	defer cancel(cause)
	deadline, _ := ctx.Deadline()

	entered := make(chan struct{})
	app := fiber.New()
	app.Use(useRequestContext)
	app.Get("/healthz", func(c fiber.Ctx) error {
		got := c.Context()
		if c.Query("wait") == "" {
			if got.Value(valueKey{}) != nil || got.Done() != nil {
				return fiber.ErrInternalServerError
			}
			return c.SendStatus(http.StatusNoContent)
		}
		close(entered)
		if d, ok := got.Deadline(); !ok || !d.Equal(deadline) || got.Value(valueKey{}) != "first" || c.Query("__route") != "" {
			return fiber.ErrBadRequest
		}
		select {
		case <-got.Done():
			if errors.Is(context.Cause(got), cause) {
				return c.SendStatus(http.StatusNoContent)
			}
		case <-watchdog.Done():
		}
		return fiber.ErrInternalServerError
	})
	h := vercelHandler(app)

	r := httptest.NewRequestWithContext(ctx, http.MethodGet, "/api/index?__route=healthz&wait=1", nil)
	w := httptest.NewRecorder()
	done := make(chan struct{})
	go func() {
		defer close(done)
		h(w, r)
	}()
	select {
	case <-entered:
	case <-done:
		t.Fatalf("handler never entered: HTTP %d", w.Code)
	case <-ctx.Done():
		t.Fatal("handler never entered")
	}

	checkIndependent := func() {
		other := httptest.NewRecorder()
		h(other, httptest.NewRequest(http.MethodGet, "/healthz", nil))
		if other.Code != http.StatusNoContent {
			t.Errorf("independent request: HTTP %d", other.Code)
		}
	}
	checkIndependent()
	cancel(cause)
	select {
	case <-done:
	case <-watchdog.Done():
		t.Fatal("handler did not return after cancellation")
	}
	if w.Code != http.StatusNoContent {
		t.Errorf("cancelled request: HTTP %d", w.Code)
	}
	checkIndependent()
}

func TestVercelHealthCancellationReachesPgx(t *testing.T) {
	cfg, err := pgxpool.ParseConfig("postgres://unused:unused@127.0.0.1:1/unused?sslmode=disable")
	if err != nil {
		t.Fatal(err)
	}
	trace := &acquireTrace{TraceLog: tracelog.TraceLog{LogLevel: tracelog.LogLevelNone}}
	cfg.ConnConfig.Tracer = trace
	cfg.BeforeConnect = func(context.Context, *pgx.ConnConfig) error {
		return errors.New("unexpected database connection in test")
	}
	pool, err := pgxpool.NewWithConfig(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	app, err := recorder.New(pool, useRequestContext)
	if err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancelCause(t.Context())
	cause := errors.New("incoming request canceled")
	cancel(cause)
	w := httptest.NewRecorder()
	vercelHandler(app)(w, httptest.NewRequestWithContext(ctx, http.MethodGet, "/healthz", nil))
	if w.Code != http.StatusServiceUnavailable || !errors.Is(trace.cause, cause) {
		t.Fatalf("got HTTP %d and pgx context cause %v, want HTTP 503 and %v", w.Code, trace.cause, cause)
	}
}

type acquireTrace struct {
	tracelog.TraceLog
	cause error
}

func (t *acquireTrace) TraceAcquireStart(ctx context.Context, pool *pgxpool.Pool, data pgxpool.TraceAcquireStartData) context.Context {
	t.cause = context.Cause(ctx)
	return t.TraceLog.TraceAcquireStart(ctx, pool, data)
}

func TestVercelHEADKeepsContentLength(t *testing.T) {
	app := fiber.New()
	app.Get("/version", func(c fiber.Ctx) error { return c.SendString("recorder") })
	server := httptest.NewServer(vercelHandler(app))
	defer server.Close()

	res, err := server.Client().Head(server.URL + "/version")
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK || res.ContentLength != int64(len("recorder")) {
		t.Fatalf("got HTTP %d and length %d", res.StatusCode, res.ContentLength)
	}
	if body, err := io.ReadAll(res.Body); err != nil || len(body) != 0 {
		t.Fatalf("HEAD body = %q, error = %v", body, err)
	}
}

func TestVercelBodyLimit(t *testing.T) {
	app := fiber.New(fiber.Config{BodyLimit: 4})
	app.Post("/pub", func(c fiber.Ctx) error { return c.Send(c.Body()) })
	h := vercelHandler(app)

	for _, tc := range []struct {
		name string
		body io.Reader
		want int
	}{
		{"at limit", strings.NewReader("1234"), http.StatusOK},
		{"known oversized", strings.NewReader("12345"), http.StatusRequestEntityTooLarge},
		{"unknown oversized", io.LimitReader(strings.NewReader("12345"), 5), http.StatusRequestEntityTooLarge},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			h(w, httptest.NewRequest(http.MethodPost, "/pub", tc.body))
			if w.Code != tc.want {
				t.Fatalf("got HTTP %d, want %d", w.Code, tc.want)
			}
			if tc.want == http.StatusOK && w.Body.String() != "1234" {
				t.Errorf("got body %q, want 1234", w.Body.String())
			}
		})
	}
}
