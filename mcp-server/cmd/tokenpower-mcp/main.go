package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"github.com/QuantumNous/new-api/mcp-server/internal/cache"
	"github.com/QuantumNous/new-api/mcp-server/internal/catalog"
	"github.com/QuantumNous/new-api/mcp-server/internal/config"
	"github.com/QuantumNous/new-api/mcp-server/internal/guard"
	"github.com/QuantumNous/new-api/mcp-server/internal/newapi"
	"github.com/QuantumNous/new-api/mcp-server/internal/obs"
	"github.com/QuantumNous/new-api/mcp-server/internal/server"
	"github.com/QuantumNous/new-api/mcp-server/internal/tools"
)

// Revision is injected at build time via -ldflags "-X main.Revision=<sha>".
var Revision = "dev"

func main() {
	if len(os.Args) > 1 && os.Args[1] == "manifest" {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		if err := enc.Encode(catalog.Manifest(catalog.All())); err != nil {
			fmt.Fprintf(os.Stderr, "encode manifest: %v\n", err)
			os.Exit(1)
		}
		return
	}

	cfg, err := config.LoadFromEnv()
	if err != nil {
		fmt.Fprintf(os.Stderr, "configuration error: %v\n", err)
		os.Exit(1)
	}

	logger := obs.NewLogger(cfg.LogLevel, os.Stderr)
	metrics := obs.NewMetrics()
	client := newapi.NewHTTPClient(cfg.BaseURL, cfg.UpstreamRPS, cfg.UpstreamBurst, cfg.UpstreamTimeout, metrics)

	deps := tools.Deps{
		Client:         client,
		Guard:          guard.New(cfg.ConfirmSecret, cfg.ConfirmTTL),
		Cache:          cache.New(cfg.CacheTTL),
		Config:         cfg,
		ServerRevision: Revision,
		Metrics:        metrics,
	}

	defs := catalog.Filtered(cfg)
	mcpSrv := server.NewMCPServer(defs, deps, logger)

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	switch cfg.Transport {
	case config.TransportStdio:
		if err := server.RunStdio(ctx, mcpSrv); err != nil {
			logger.Error("stdio_server_exited", "error", err)
			os.Exit(1)
		}
	case config.TransportHTTP:
		if err := server.RunHTTP(ctx, cfg, mcpSrv, deps, logger); err != nil {
			logger.Error("http_server_exited", "error", err)
			os.Exit(1)
		}
	}
}
