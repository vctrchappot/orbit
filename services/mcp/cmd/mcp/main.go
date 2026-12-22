package main

import (
	"context"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"github.com/vctr/compute-hub/services/mcp/internal/mcp"
)

func main() {
	serverURL := flag.String("server", envOr("COMPUTE_HUB_URL", "http://127.0.0.1:8080"), "Compute Hub control plane base URL")
	tokenFile := flag.String("token-file", strings.TrimSpace(os.Getenv("COMPUTE_HUB_MCP_TOKEN_FILE")), "Optional 0600 file containing the scoped chm_ API token")
	allowMutations := flag.Bool("allow-mutations", false, "Opt-in to expose mutating MCP tools (wake_device, run_device_action, run_workflow); read-only by default")
	showVersion := flag.Bool("version", false, "Print version and exit")
	flag.Parse()

	if *showVersion {
		fmt.Printf("%s %s\n", mcp.ServerName, mcp.ServerVersion)
		return
	}

	token := strings.TrimSpace(os.Getenv("COMPUTE_HUB_MCP_TOKEN"))
	if token == "" && *tokenFile != "" {
		b, err := os.ReadFile(*tokenFile)
		if err != nil {
			fmt.Fprintf(os.Stderr, "error reading token file: %v\n", err)
			os.Exit(1)
		}
		token = strings.TrimSpace(string(b))
	}

	cfg := mcp.Config{
		ServerURL:      *serverURL,
		Token:          token,
		AllowMutations: *allowMutations,
	}
	if err := mcp.ValidateConfig(cfg); err != nil {
		fmt.Fprintf(os.Stderr, "configuration error: %v\n", err)
		os.Exit(2)
	}

	// Never write logs to stdout; stdout is reserved strictly for JSON-RPC MCP frames.
	logger := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelInfo}))
	logger.Info("starting Compute Hub MCP server",
		"version", mcp.ServerVersion,
		"server_url", cfg.ServerURL,
		"allow_mutations", cfg.AllowMutations,
	)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	srv := mcp.NewServer(cfg, logger)
	if err := srv.ServeStdio(ctx, os.Stdin, os.Stdout); err != nil && ctx.Err() == nil {
		logger.Error("mcp stdio loop failed", "error", err)
		os.Exit(1)
	}
}

func envOr(key, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return fallback
}
