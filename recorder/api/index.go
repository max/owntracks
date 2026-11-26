package handler

import (
	"context"
	"log"
	"net/http"
	"sync"

	"github.com/gofiber/fiber/v3/middleware/adaptor"
	"github.com/max/owntracks/recorder/internal/recorder"
)

// A warm Vercel instance reuses its Fiber app and database pool across requests.
var application = sync.OnceValues(func() (http.HandlerFunc, error) {
	a, err := recorder.New(context.Background())
	if err != nil {
		return nil, err
	}

	return adaptor.FiberApp(a), nil
})

// Handler serves both original request paths and Vercel's rewritten function path.
func Handler(w http.ResponseWriter, r *http.Request) {
	h, err := application()
	if err != nil {
		log.Print(err)
		http.Error(w, "Recorder unavailable", http.StatusServiceUnavailable)
		return
	}

	// Restore the public route and leave only the caller’s filters in the query string.
	if r.URL.Path == "/api/index" {
		q := r.URL.Query()
		r.URL.Path = "/" + q.Get("__route")
		r.URL.RawPath = ""
		q.Del("__route")
		r.URL.RawQuery = q.Encode()
		r.RequestURI = r.URL.RequestURI()
	}

	h(w, r)
}
