package recorder

import (
	"bufio"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/gofiber/fiber/v3/middleware/adaptor"
	"github.com/valyala/fasthttp"
)

func TestSocketTimeouts(t *testing.T) {
	t.Setenv("RECORDER_BODY_LIMIT_BYTES", "")
	for _, tc := range []struct {
		name              string
		newApp            func() (*fiber.App, error)
		read, write, idle time.Duration
	}{
		{"standalone", func() (*fiber.App, error) { return NewStandalone(nil) }, time.Minute, 30 * time.Second, time.Minute},
		{"adapted", func() (*fiber.App, error) { return New(nil) }, 0, 0, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			app, err := tc.newApp()
			if err != nil {
				t.Fatal(err)
			}
			s := app.Server()
			if s.ReadTimeout != tc.read || s.WriteTimeout != tc.write || s.IdleTimeout != tc.idle {
				t.Errorf("socket timeouts (read, write, idle) = (%s, %s, %s), want (%s, %s, %s)",
					s.ReadTimeout, s.WriteTimeout, s.IdleTimeout, tc.read, tc.write, tc.idle)
			}
		})
	}
}

func TestContinueAfterIdleWriteDeadline(t *testing.T) {
	t.Setenv("RECORDER_BODY_LIMIT_BYTES", "")
	app, err := NewStandalone(nil)
	if err != nil {
		t.Fatal(err)
	}
	// Exercise the socket setup without involving authentication or a database.
	app.Server().Handler = func(ctx *fasthttp.RequestCtx) { ctx.SetBody(ctx.PostBody()) }

	// Keep the waits short without changing the ordering of the production deadlines.
	const writeTimeout = 200 * time.Millisecond
	app.Server().WriteTimeout = writeTimeout
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	served := make(chan error, 1)
	go func() { served <- app.Listener(ln, fiber.ListenConfig{DisableStartupMessage: true}) }()
	defer func() {
		_ = ln.Close()
		<-served
	}()

	conn, err := net.DialTimeout("tcp", ln.Addr().String(), 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if err := conn.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	reader := bufio.NewReader(conn)
	write := func(data string) {
		t.Helper()
		if _, err := io.WriteString(conn, data); err != nil {
			t.Fatal(err)
		}
	}
	read := func(status int, body string) {
		t.Helper()
		resp, err := http.ReadResponse(reader, nil)
		if err != nil {
			t.Fatalf("reading HTTP %d: %v", status, err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != status {
			t.Fatalf("got HTTP %d, want %d", resp.StatusCode, status)
		}
		if got, err := io.ReadAll(resp.Body); err != nil || string(got) != body {
			t.Fatalf("HTTP %d body = %q, err = %v; want %q", status, got, err, body)
		}
	}

	write("GET /test HTTP/1.1\r\nHost: localhost\r\n\r\n")
	read(http.StatusOK, "")
	time.Sleep(writeTimeout)

	write("POST /test HTTP/1.1\r\nHost: localhost\r\nExpect: 100-continue\r\nContent-Length: 4\r\n\r\n")
	read(http.StatusContinue, "")
	time.Sleep(writeTimeout) // The final response cannot reuse the interim deadline either.
	write("test")
	read(http.StatusOK, "test")
}

func TestOpenDBConnectTimeout(t *testing.T) {
	for _, tc := range []struct {
		name, urlTimeout, envTimeout string
		want                         time.Duration
	}{
		{"default", "", "", 5 * time.Second},
		{"disabled", "&connect_timeout=0", "", 5 * time.Second},
		{"url", "&connect_timeout=12", "8", 12 * time.Second},
		{"environment", "", "8", 8 * time.Second},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("PGCONNECT_TIMEOUT", tc.envTimeout)
			// With no minimum connections, opening the pool does not dial PostgreSQL.
			t.Setenv("DATABASE_URL", "postgres://test@localhost/test?sslmode=disable&pool_min_conns=0&pool_min_idle_conns=0"+tc.urlTimeout)
			db, err := OpenDB(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			if got := db.Config().ConnConfig.ConnectTimeout; got != tc.want {
				t.Errorf("connect timeout = %s, want %s", got, tc.want)
			}
		})
	}
}

func TestPublishBodyLimit(t *testing.T) {
	for _, tc := range []struct {
		name  string
		value string
		limit int
	}{
		{"default", "", 64 * 1024},
		{"configured", "131072", 128 * 1024},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("RECORDER_BODY_LIMIT_BYTES", tc.value)
			app, err := New(nil) // Unauthenticated requests never query the database.
			if err != nil {
				t.Fatal(err)
			}
			h := adaptor.FiberApp(app)
			for size, want := range map[int]int{
				tc.limit:     http.StatusUnauthorized,
				tc.limit + 1: http.StatusRequestEntityTooLarge,
			} {
				const prefix = `{"_type":"location","lat":37,"lon":-122,"tst":1704067200,"image":"`
				const suffix = `"}`
				body := prefix + strings.Repeat("A", size-len(prefix)-len(suffix)) + suffix
				r := httptest.NewRequest(http.MethodPost, "/pub", strings.NewReader(body))
				r.Header.Set("Content-Type", "application/json")
				w := httptest.NewRecorder()
				h(w, r)
				if w.Code != want {
					t.Errorf("got HTTP %d for %d bytes, want %d", w.Code, size, want)
				}
			}
		})
	}
}

func TestInvalidBodyLimit(t *testing.T) {
	for _, value := range []string{"0", "-1", "64 << 20", "99999999999999999999"} {
		t.Setenv("RECORDER_BODY_LIMIT_BYTES", value)
		if _, err := New(nil); err == nil {
			t.Errorf("accepted invalid RECORDER_BODY_LIMIT_BYTES=%q", value)
		}
	}
}
