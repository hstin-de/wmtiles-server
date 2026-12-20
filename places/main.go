package main

import (
	"context"
	"log"
	"os"
	"os/signal"

	"github.com/hstin-de/wmtiles-server/internal/places"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	if err := places.Build(ctx, "data-places", "data-places/places.wmt"); err != nil {
		log.Fatal(err)
	}
}
