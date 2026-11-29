package recorder

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gofiber/fiber/v3/middleware/adaptor"
)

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
