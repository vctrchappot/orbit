package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"
	_ "time/tzdata" // days and months follow the time zone of the browser

	"github.com/vctr/compute-hub/services/core/internal/api"
	"github.com/vctr/compute-hub/services/core/internal/audit"
	"github.com/vctr/compute-hub/services/core/internal/auth"
	"github.com/vctr/compute-hub/services/core/internal/backup"
	"github.com/vctr/compute-hub/services/core/internal/config"
	"github.com/vctr/compute-hub/services/core/internal/db"
	"github.com/vctr/compute-hub/services/core/internal/hub"
	"github.com/vctr/compute-hub/services/core/internal/model"
	"github.com/vctr/compute-hub/services/core/internal/selfupdate"
	"github.com/vctr/compute-hub/services/core/internal/store"
	"github.com/vctr/compute-hub/services/core/internal/wol"
)

func main() {
	if len(os.Args) > 1 && os.Args[1] == "bootstrap-admin" {
		if err := runBootstrapAdmin(os.Args[2:]); err != nil {
			fmt.Fprintf(os.Stderr, "error: %v\n", err)
			os.Exit(1)
		}
		return
	}
	if len(os.Args) > 1 && os.Args[1] == "apply-update" {
		if err := runApplyUpdate(); err != nil {
			fmt.Fprintf(os.Stderr, "update: %v\n", err)
			os.Exit(1)
		}
		return
	}
	if len(os.Args) > 1 && (os.Args[1] == "backup" || os.Args[1] == "restore") {
		if err := runBackup(os.Args[1], os.Args[2:]); err != nil {
			fmt.Fprintf(os.Stderr, "error: %v\n", err)
			os.Exit(1)
		}
		return
	}
	if len(os.Args) > 1 && os.Args[1] == "version" {
		fmt.Println(config.Version)
		return
	}
	if len(os.Args) > 1 {
		// Starting a second server by mistake would reset the running one's state.
		fmt.Fprintf(os.Stderr, "unknown command %q\n", os.Args[1])
		os.Exit(2)
	}
	if err := runServer(); err != nil {
		fmt.Fprintf(os.Stderr, "fatal: %v\n", err)
		os.Exit(1)
	}
}

func newLogger(format string) *slog.Logger {
	opts := &slog.HandlerOptions{Level: slog.LevelInfo}
	if strings.EqualFold(format, "json") {
		return slog.New(slog.NewJSONHandler(os.Stdout, opts))
	}
	return slog.New(slog.NewTextHandler(os.Stdout, opts))
}

// runBackup handles "backup [--out file]" and "restore <file>", using the same
// environment as the server.
func runBackup(command string, args []string) error {
	cfg := config.Load()
	ctx := context.Background()
	dir := filepath.Join(filepath.Dir(cfg.DBPath), "backups")
	if command == "backup" {
		fs := flag.NewFlagSet("backup", flag.ContinueOnError)
		out := fs.String("out", "", "write to this new file instead of the daily rotation")
		if err := fs.Parse(args); err != nil {
			return err
		}
		if *out != "" {
			if err := backup.Create(ctx, cfg.DBPath, *out); err != nil {
				return err
			}
			fmt.Println(*out)
			return nil
		}
		path, err := backup.Daily(ctx, cfg.DBPath, dir, time.Now())
		if err != nil {
			return err
		}
		fmt.Println(path)
		return nil
	}
	if len(args) != 1 {
		return fmt.Errorf("usage: restore <backup file>")
	}
	client := &http.Client{Timeout: 2 * time.Second}
	if res, err := client.Get("http://" + cfg.ListenAddr + "/healthz"); err == nil {
		res.Body.Close()
		return fmt.Errorf("stop the server first (systemctl --user stop orbit-core)")
	}
	previous, err := backup.Restore(ctx, args[0], cfg.DBPath, dir, time.Now())
	if err != nil {
		return err
	}
	fmt.Println("Restored", args[0])
	if previous != "" {
		fmt.Println("The database from before is in", previous)
	}
	return nil
}

func runBootstrapAdmin(args []string) error {
	fs := flag.NewFlagSet("bootstrap-admin", flag.ContinueOnError)
	cfg := config.Load()
	dbPath := fs.String("db", cfg.DBPath, "SQLite database path")
	email := fs.String("email", "", "Admin email address")
	name := fs.String("name", "Owner", "Admin display name")
	generate := fs.Bool("generate", false, "Generate a random password and print it once")
	passwordStdin := fs.Bool("password-stdin", false, "Read password from stdin")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if !strings.Contains(*email, "@") {
		return fmt.Errorf("valid --email is required")
	}

	var password string
	switch {
	case *generate:
		raw, _, _, err := auth.GenerateToken("chp_", 18)
		if err != nil {
			return err
		}
		password = raw
	case *passwordStdin:
		line, err := bufio.NewReader(os.Stdin).ReadString('\n')
		if err != nil && line == "" {
			return fmt.Errorf("failed to read password from stdin: %w", err)
		}
		password = strings.TrimRight(line, "\r\n")
	default:
		return fmt.Errorf("specify either --generate or --password-stdin")
	}

	hash, err := auth.HashPassword(password)
	if err != nil {
		return err
	}
	logger := newLogger("text")
	ctx := context.Background()
	sqlDB, err := db.Open(ctx, *dbPath, logger)
	if err != nil {
		return err
	}
	defer sqlDB.Close()

	st := store.New(sqlDB)
	user, err := st.CreateUser(ctx, *email, *name, hash, model.RoleAdmin)
	if err != nil {
		return fmt.Errorf("create admin user: %w", err)
	}
	fmt.Printf("Created admin user: %s (%s)\n", user.Email, user.ID)
	if *generate {
		fmt.Printf("Generated password (shown once): %s\n", password)
	}
	return nil
}

// runApplyUpdate is what the updater unit runs. It is a separate process, so it
// can stop and replace the control plane that asked for it.
func runApplyUpdate() error {
	cfg := config.Load()
	logger := newLogger(cfg.LogFormat)
	if cfg.AppDir == "" {
		return errors.New("COMPUTE_HUB_APP_DIR is not set")
	}
	pub, err := selfupdate.LoadPublicKey(cfg.UpdateKeyPath)
	if err != nil {
		selfupdate.Abort(cfg.UpdatesDir, err.Error())
		return err
	}
	// Finish even if the service manager asks us to stop halfway.
	signal.Ignore(os.Interrupt, syscall.SIGTERM)
	return selfupdate.Apply(context.Background(), selfupdate.Layout{
		App: cfg.AppDir, Versions: filepath.Join(filepath.Dir(cfg.AppDir), "versions"),
		Updates: cfg.UpdatesDir, DBPath: cfg.DBPath, ReleaseDir: cfg.ReleaseDir, PublicKey: pub,
	}, selfupdate.Systemd{Units: []string{"orbit-gateway", "orbit-web", "orbit-core"}, URL: cfg.GatewayURL}, logger)
}

func runServer() error {
	cfg := config.Load()
	if err := cfg.Validate(); err != nil {
		return err
	}
	logger := newLogger(cfg.LogFormat)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	sqlDB, err := db.Open(ctx, cfg.DBPath, logger)
	if err != nil {
		return err
	}
	defer sqlDB.Close()

	st := store.New(sqlDB)
	if err := st.ResetOnlineOnBoot(ctx); err != nil {
		return fmt.Errorf("reset online statuses: %w", err)
	}
	if err := st.NoteCoreStart(ctx, time.Now(), cfg.HeartbeatTimeout); err != nil {
		logger.Warn("cannot record how long Orbit did not run", "error", err)
	}
	_ = st.CloseStaleActiveSessionsOnBoot(ctx)
	_ = st.FailInterruptedJobsOnBoot(ctx)
	_ = st.PruneExpiredSessions(ctx)

	if cfg.SeedDemo {
		created, err := st.SeedDemoDevices(ctx)
		if err != nil {
			logger.Warn("demo device seed failed", "error", err)
		} else if created > 0 {
			logger.Info("seeded clearly-labeled demo devices", "count", created)
		}
	}

	// Bootstrap admin from env vars if provided and zero users exist.
	userCount, err := st.CountUsers(ctx)
	if err != nil {
		return err
	}
	if userCount == 0 && cfg.AdminEmail != "" && cfg.AdminPassword != "" {
		hash, err := auth.HashPassword(cfg.AdminPassword)
		if err != nil {
			return fmt.Errorf("COMPUTE_HUB_ADMIN_PASSWORD invalid: %w", err)
		}
		if _, err := st.CreateUser(ctx, cfg.AdminEmail, cfg.AdminName, hash, model.RoleAdmin); err != nil {
			return fmt.Errorf("create bootstrap admin: %w", err)
		}
		logger.Info("created initial admin user from environment", "email", cfg.AdminEmail)
		userCount = 1
	}

	setupToken := cfg.SetupToken
	if userCount == 0 && setupToken == "" {
		raw, _, _, err := auth.GenerateToken("chs_setup_", 18)
		if err != nil {
			return err
		}
		setupToken = raw
		logger.Warn("NO ADMIN ACCOUNT EXISTS — use this one-time setup token to initialize Orbit", "setup_token", setupToken)
		if cfg.SetupTokenFile != "" {
			_ = os.MkdirAll(filepath.Dir(cfg.SetupTokenFile), 0o700)
			_ = os.WriteFile(cfg.SetupTokenFile, []byte(setupToken+"\n"), 0o600)
		}
	}

	h := hub.New(logger)
	aud := audit.NewRecorder(st, logger, func(rec model.AuditLog) {
		h.Broadcast("audit.created", rec)
	})
	setupGate := auth.NewSetupTokenGate(setupToken)
	srv := api.NewServer(cfg, st, h, aud, wol.UDPSender{}, setupGate, logger)
	srv.StartBackground(ctx)

	// Metric retention: prune on start, then hourly.
	pruneMetrics := func() {
		cutoff := time.Now().UTC().Add(-cfg.MetricsRetention)
		if n, err := st.PruneMetrics(ctx, cutoff); err != nil {
			logger.Warn("metric retention prune failed", "error", err)
		} else if n > 0 {
			logger.Info("pruned old metric samples", "rows", n, "retention", cfg.MetricsRetention.String())
		}
		if err := st.PrunePauses(ctx, cutoff); err != nil {
			logger.Warn("pause retention prune failed", "error", err)
		}
		if err := st.PruneWorkloadLoads(ctx, cutoff); err != nil {
			logger.Warn("workload usage prune failed", "error", err)
		}
		if _, err := st.PruneEnergy(ctx, cutoff); err != nil {
			logger.Warn("energy retention prune failed", "error", err)
		}
	}
	pruneMetrics()
	go func() {
		t := time.NewTicker(time.Hour)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				pruneMetrics()
				_ = st.PruneExpiredSessions(ctx)
				srv.CutEndedSessions(ctx)
			}
		}
	}()

	// Background stale-device monitor & session pruning.
	go func() {
		ticker := time.NewTicker(10 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				cutoff := time.Now().UTC().Add(-cfg.HeartbeatTimeout)
				staleIDs, err := st.MarkStaleDevicesOffline(ctx, cutoff)
				if err != nil {
					logger.Warn("stale device check failed", "error", err)
					continue
				}
				// An agent that never reports back must not block the next update.
				if expired, err := st.ExpireActions(ctx, "update_agent", time.Now().UTC().Add(-10*time.Minute), "The agent did not report the update result within 10 minutes"); err == nil {
					for _, id := range expired {
						if a, err := st.GetDeviceAction(ctx, id); err == nil {
							h.Broadcast("action.updated", a)
						}
					}
				}
				if ids, err := st.ExpireWakeRequests(ctx, time.Now().UTC().Add(-5*time.Minute)); err == nil {
					for _, id := range ids {
						if dev, err := st.GetDevice(ctx, id); err == nil {
							h.Broadcast("device.updated", dev)
						}
					}
				}
				for _, id := range staleIDs {
					if dev, err := st.GetDevice(ctx, id); err == nil {
						h.Broadcast("device.updated", dev)
					}
					aud.Record(ctx, audit.Entry{
						ActorType:    "system",
						DeviceID:     &id,
						Action:       "agent.heartbeat_timeout",
						ResourceType: "device",
						ResourceID:   id,
						Outcome:      "success",
					})
				}
			}
		}
	}()

	httpServer := &http.Server{
		Addr:              cfg.ListenAddr,
		Handler:           srv.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       120 * time.Second,
	}

	go func() {
		logger.Info("Orbit control plane listening",
			"addr", cfg.ListenAddr,
			"env", cfg.Env,
			"db", cfg.DBPath,
			"seed_demo", cfg.SeedDemo,
			"cookie_secure", cfg.CookieSecure,
		)
		if err := httpServer.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			logger.Error("http server failed", "error", err)
			stop()
		}
	}()

	<-ctx.Done()
	logger.Info("shutting down Orbit control plane")
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	return httpServer.Shutdown(shutdownCtx)
}
