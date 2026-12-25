// Command desktop is the desktop app of Drop.
package main

import (
	"context"
	"os"
	"os/signal"
	"syscall"

	"drop/internal/desktop"
)

func main() {
	// Both signals end the app in order.
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	code := desktop.Run(ctx, desktop.Options{Args: os.Args[1:]})
	stop()
	os.Exit(code)
}
