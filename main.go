// Command mochicli reads and writes Mochi.cards decks and cards.
package main

import (
	"context"
	"os"
	"os/signal"

	"github.com/kevintram/mochicli/internal/app"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	code := app.New().Run(ctx, os.Args[1:])
	stop()
	os.Exit(code)
}
