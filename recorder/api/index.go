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
	db, err := recorder.OpenDB(context.Background())
	if err != nil {
		return nil, err
	}
	app, err := recorder.New(db)
	if err != nil {
		db.Close()
		return nil, err
	}
	return adaptor.FiberApp(app), nil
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
		rewritten, url := *r, *r.URL
		q := url.Query()
		url.Path = "/" + q.Get("__route")
		url.RawPath = ""
		q.Del("__route")
		url.RawQuery = q.Encode()
		rewritten.URL = &url
		rewritten.RequestURI = url.RequestURI()
		r = &rewritten
	}

	h(w, r)
}
