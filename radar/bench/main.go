package main

import (
	"context"
	"log"
	"os/signal"
	"syscall"

	"github.com/hstin-de/wmtiles-server/internal/radar/bench"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	if err := bench.Run(ctx, "data-bench", "127.0.0.1:8470"); err != nil {
		log.Fatal(err)
	}
}
