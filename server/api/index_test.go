package handler

import (
	"io"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestHandler(t *testing.T) {
	t.Setenv("DATABASE_URL", "postgres://unused:unused@127.0.0.1:1/unused?sslmode=disable")
	t.Setenv("RECORDER_USER", "bench")
	t.Setenv("RECORDER_PASSWORD", "test-only")

	for _, tt := range []struct {
		method, path, body string
		auth               bool
		status             int
		want               string
	}{
		{"GET", "/api/0/version", "", true, 200, `"version":"1.0.7"`},
		{"GET", "/api/index?__route=api/0/version", "", false, 401, "Unauthorized"},
		{"GET", "/api/index?__route=api/0/locations&user=bench", "", true, 416, "user and device are required"},
		{"POST", "/api/index?__route=pub&u=bench&d=test", `{"_type":"status"}`, true, 200, "[]"},
		{"POST", "/pub", `{"_type":"encrypted","data":"Y2lwaGVydGV4dA=="}`, true, 501, "encrypted reports are not supported"},
		{"POST", "/api/index?__route=pub&u=other", `{}`, true, 403, "Forbidden"},
	} {
		t.Run(tt.method+" "+tt.path, func(t *testing.T) {
			r := httptest.NewRequest(tt.method, tt.path, strings.NewReader(tt.body))
			r.Header.Set("Content-Type", "application/json")
			if tt.auth {
				r.SetBasicAuth("bench", "test-only")
			}

			w := httptest.NewRecorder()
			Handler(w, r)

			b, err := io.ReadAll(w.Result().Body)
			if err != nil || w.Code != tt.status || !strings.Contains(string(b), tt.want) {
				t.Fatalf("got %d %q (%v), want %d and %q", w.Code, b, err, tt.status, tt.want)
			}
		})
	}
}
