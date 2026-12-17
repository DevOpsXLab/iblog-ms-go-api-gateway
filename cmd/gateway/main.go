// Command gateway is the public edge: /v1 REST to gRPC from the proto http
// annotations, /api for the monolith's clients, and the media upload proxy.
// Every route is listed in internal/interfaces/http/router.
package main

import (
	"context"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	"github.com/iBlog/iblog-ms-go-api-gateway/internal/app"
	"github.com/iBlog/iblog-ms-go-api-gateway/internal/app/config"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	cfg, err := config.Load()
	if err != nil {
		slog.Error("config", "err", err)
		os.Exit(1)
	}
	var lvl slog.Level
	_ = lvl.UnmarshalText([]byte(cfg.LogLevel))
	log := slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: lvl})).With("service", "gateway")
	if err := app.Run(ctx, cfg, log); err != nil {
		log.Error("gateway stopped", "err", err)
		os.Exit(1)
	}
}
