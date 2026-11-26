package main

import (
	"os"

	"github.com/max/owntracks/recorder/cmd"
)

func main() {
	if err := cmd.NewRoot().Execute(); err != nil {
		os.Exit(1)
	}
}
