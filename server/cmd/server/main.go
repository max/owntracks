package main

import (
	"context"
	"log"
	"os"

	"github.com/max/owntracks/server/internal/recorder"
)

func main() {
	a, err := recorder.New(context.Background())
	if err != nil {
		log.Fatal(err)
	}

	addr := os.Getenv("LISTEN_ADDR")
	if addr == "" {
		addr = ":8083"
	}

	log.Fatal(a.Listen(addr))
}
