package handler

import (
	"io"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

func TestHandler(t *testing.T) {
	url, token := os.Getenv("TEST_DATABASE_URL"), os.Getenv("TEST_RECORDER_TOKEN")
	if (url == "") != (token == "") {
		t.Fatal("set TEST_DATABASE_URL and TEST_RECORDER_TOKEN together")
	}
	if url == "" {
		url = "postgres://unused:unused@127.0.0.1:1/unused?sslmode=disable"
	}
	t.Setenv("DATABASE_URL", url)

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
		{"POST", "/api/index?__route=pub&u=bench&d=adapter", `{"_type":"location","lat":37.33,"lon":-122.01,"tst":1704067200}`, true, 200, "[]"},
		{"POST", "/pub", `{"_type":"encrypted","data":"Y2lwaGVydGV4dA=="}`, true, 501, "encrypted reports are not supported"},
		{"POST", "/api/index?__route=pub&u=other", `{}`, true, 403, "Forbidden"},
	} {
		t.Run(tt.method+" "+tt.path, func(t *testing.T) {
			if tt.auth && token == "" {
				if tt.status != 200 || tt.path != "/api/0/version" {
					t.Skip("requires TEST_DATABASE_URL and TEST_RECORDER_TOKEN for bench")
				}
				// An unavailable credential store must fail closed without discarding queued fixes.
				tt.status, tt.want = 503, "Service Unavailable"
			}
			r := httptest.NewRequest(tt.method, tt.path, strings.NewReader(tt.body))
			r.Header.Set("Content-Type", "application/json")
			if tt.auth {
				password := token
				if password == "" {
					password = "test-only"
				}
				r.SetBasicAuth("bench", password)
			}

			url, requestURI := *r.URL, r.RequestURI
			w := httptest.NewRecorder()
			Handler(w, r)
			if *r.URL != url || r.RequestURI != requestURI {
				t.Errorf("handler changed request from %q to %q", requestURI, r.RequestURI)
			}

			b, err := io.ReadAll(w.Result().Body)
			if err != nil || w.Code != tt.status || !strings.Contains(string(b), tt.want) {
				t.Fatalf("got %d %q (%v), want %d and %q", w.Code, b, err, tt.status, tt.want)
			}
		})
	}
}
