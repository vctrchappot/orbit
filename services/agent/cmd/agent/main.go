package main

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net/netip"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"

	"github.com/vctr/compute-hub/services/agent/internal/actions"
	"github.com/vctr/compute-hub/services/agent/internal/client"
	"github.com/vctr/compute-hub/services/agent/internal/config"
	"github.com/vctr/compute-hub/services/agent/internal/files"
	"github.com/vctr/compute-hub/services/agent/internal/logbuf"
	"github.com/vctr/compute-hub/services/agent/internal/metrics"
	"github.com/vctr/compute-hub/services/agent/internal/services"
	"github.com/vctr/compute-hub/services/agent/internal/update"
	"github.com/vctr/compute-hub/services/agent/internal/workloads"
)

func main() {
	if len(os.Args) < 2 {
		usage()
		os.Exit(2)
	}

	var err error
	switch os.Args[1] {
	case "enroll":
		err = cmdEnroll(os.Args[2:])
	case "run":
		err = cmdRun(os.Args[2:])
	case "status":
		err = cmdStatus(os.Args[2:])
	case "app":
		err = cmdApp(os.Args[2:])
	case "configure":
		err = cmdConfigure(os.Args[2:])
	case "metrics":
		err = cmdMetrics()
	case "helper":
		err = cmdHelper(os.Args[2:])
	case "security":
		err = cmdSecurity(os.Args[2:])
	case "workloads":
		err = cmdWorkloads(os.Args[2:])
	case "version":
		fmt.Printf("compute-hub-agent %s (%s/%s)\n", client.AgentVersion, runtime.GOOS, runtime.GOARCH)
	default:
		usage()
		os.Exit(2)
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
}

func usage() {
	fmt.Println("Usage: compute-hub-agent <enroll|run|status|configure|app|helper|security|workloads|metrics|version> [flags]")
}

// safeServer refuses to send the tokens in the clear. Inside a tailnet, plain
// http is encrypted by Tailscale.
func safeServer(raw string) error {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || (u.Scheme != "https" && u.Scheme != "http") {
		return errors.New("--server must look like https://host.example.ts.net")
	}
	if u.Scheme == "https" || u.Hostname() == "localhost" || strings.HasSuffix(u.Hostname(), ".ts.net") {
		return nil
	}
	ip, err := netip.ParseAddr(u.Hostname())
	if err == nil && (ip.IsLoopback() || netip.MustParsePrefix("100.64.0.0/10").Contains(ip) || netip.MustParsePrefix("fd7a:115c:a1e0::/48").Contains(ip)) {
		return nil
	}
	return errors.New("use https: plain http is only allowed for this computer and inside your tailnet")
}

func cmdEnroll(args []string) error {
	fs := flag.NewFlagSet("enroll", flag.ContinueOnError)
	serverURL := fs.String("server", "", "Control plane base URL (e.g. https://vivo.tailnet.ts.net)")
	token := fs.String("token", "", "Single-use enrollment token from the dashboard")
	configPath := fs.String("config", config.DefaultPath(), "Path to write agent config (0600)")
	name := fs.String("name", "", "Optional display name for this device")
	allowPower := fs.Bool("allow-power-actions", false, "Allow sleep/restart/shutdown actions from control plane")
	allowService := fs.Bool("allow-service-control", false, "Allow start/stop of Ollama, Docker containers, registered or recognised apps and own processes")
	fileRootsRaw := fs.String("file-roots", "", "Comma-separated allowlisted directories for scoped file browsing (empty = disabled)")
	allowFileWrite := fs.Bool("allow-file-write", false, "Allow file uploads inside allowlisted --file-roots directories")
	updateKey := fs.String("update-key", "", "Release public key; enables signed self-updates from the control plane")
	allowTerminal := fs.Bool("allow-terminal", false, "Allow an interactive shell as this user from the dashboard")
	allowTunnels := fs.Bool("allow-tunnels", false, "Allow forwarding this machine's TCP ports (also VNC and RDP)")
	allowUnlock := fs.Bool("allow-unlock", false, "Allow an administrator to unlock this user's screen from the dashboard (Linux only)")
	allowSSHKeys := fs.Bool("allow-ssh-keys", false, "Allow adding and removing SSH keys for this account from the dashboard")
	ciFlags := addCIFlags(fs)
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *updateKey != "" {
		if _, err := update.ParsePublicKey(*updateKey); err != nil {
			return err
		}
	}
	if *serverURL == "" || *token == "" {
		return fmt.Errorf("--server and --token are required")
	}
	if err := safeServer(*serverURL); err != nil {
		return err
	}
	fileRoots := parseCSVPaths(*fileRootsRaw)

	res, err := client.Enroll(context.Background(), *serverURL, *token, *name, *allowPower, *allowService, fileRoots, *allowFileWrite)
	if err != nil {
		return err
	}
	if !config.ValidDeviceID(res.DeviceID) {
		return errors.New("the server answered with an invalid device id")
	}
	cfg := config.Config{
		ServerURL:                *serverURL,
		DeviceID:                 res.DeviceID,
		DeviceName:               res.DeviceName,
		AgentToken:               res.AgentToken,
		HeartbeatIntervalSeconds: res.HeartbeatIntervalSeconds,
		AllowPowerActions:        *allowPower,
		AllowServiceControl:      *allowService,
		FileRoots:                fileRoots,
		AllowFileWrite:           *allowFileWrite,
		AllowTerminal:            *allowTerminal,
		AllowTunnels:             *allowTunnels,
		AllowUnlock:              *allowUnlock,
		AllowSSHKeys:             *allowSSHKeys,
		AllowSelfUpdate:          *updateKey != "",
		UpdatePublicKey:          *updateKey,
	}
	ciFlags.apply(fs, &cfg)
	if err := config.Save(*configPath, cfg); err != nil {
		return err
	}
	fmt.Printf("Enrolled successfully!\n  Device: %s (%s)\n  Config: %s (mode 0600)\n  Power actions enabled: %v\n  Service control enabled: %v\n  File roots: %v (write=%v)\n",
		res.DeviceName, res.DeviceID, *configPath, *allowPower, *allowService, cfg.FileRoots, cfg.AllowFileWrite)
	return nil
}

func cmdRun(args []string) error {
	fs := flag.NewFlagSet("run", flag.ContinueOnError)
	configPath := fs.String("config", config.DefaultPath(), "Path to agent config")
	logFile := fs.String("log-file", "", "Write logs to this file instead of stdout (default on windowless Windows builds)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *logFile == "" && !stdoutUsable() {
		*logFile = config.DefaultLogPath()
	}
	var out io.Writer = os.Stdout
	if *logFile != "" {
		f, err := openLogFile(*logFile)
		if err != nil {
			return err
		}
		defer f.Close()
		out = f
	}
	cfg, err := config.Load(*configPath)
	if err != nil {
		return err
	}
	logger := slog.New(slog.NewTextHandler(logbuf.Tee(out), &slog.HandlerOptions{Level: slog.LevelInfo}))
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	// Resolve the binary before any update renames it.
	exe, err := os.Executable()
	if err == nil {
		exe, err = filepath.EvalSymlinks(exe)
	}
	if err != nil {
		logger.Warn("cannot locate own binary; self-update is unavailable", "error", err)
		exe = ""
	}
	runner := client.NewRunner(cfg, logger)
	runner.KeepPrivate(*configPath)
	runner.EnablePauses(*configPath + ".pauses.json")
	if runtime.GOOS == "linux" {
		runner.EnableRelays(udpPath(*configPath), homePath(*configPath))
	}
	if cfg.WorkloadAgent {
		home, err := os.UserHomeDir()
		if err != nil {
			return err
		}
		runner = client.NewWorkloadRunner(cfg, logger, home, *configPath+".workloads.json")
	}
	runner.EnableSelfUpdate(exe, *configPath+".update.json")
	err = runner.Run(ctx)
	if errors.Is(err, client.ErrRestart) {
		stop()
		logger.Info("restarting agent", "binary", exe)
		return restartSelf(exe)
	}
	return err
}

func cmdStatus(args []string) error {
	fs := flag.NewFlagSet("status", flag.ContinueOnError)
	configPath := fs.String("config", config.DefaultPath(), "Path to agent config")
	if err := fs.Parse(args); err != nil {
		return err
	}
	cfg, err := config.Load(*configPath)
	if err != nil {
		return err
	}
	prefix := cfg.AgentToken
	if len(prefix) > 10 {
		prefix = prefix[:10] + "..."
	}
	wolMAC := metrics.PrimaryMAC(context.Background())
	if wolMAC == "" {
		wolMAC = "(no physical adapter detected)"
	}
	browser := files.NewBrowser(cfg.FileRoots, cfg.AllowFileWrite)
	fmt.Printf("Device: %s (%s)\nServer: %s\nToken:  %s\nPower actions enabled: %v\nService control enabled: %v\nFile roots: %v (write=%v)\nAdvertised actions: %v\nSelf-update enabled: %v\nHeartbeat: every %ds\nPrimary NIC MAC (Wake-on-LAN target): %s\n",
		cfg.DeviceName, cfg.DeviceID, cfg.ServerURL, prefix, cfg.AllowPowerActions, cfg.AllowServiceControl,
		cfg.FileRoots, cfg.AllowFileWrite,
		client.BuildCapabilities(cfg.Allow(), cfg.AllowServiceControl, browser).Actions, cfg.AllowSelfUpdate, cfg.HeartbeatIntervalSeconds, wolMAC)
	return nil
}

// cmdConfigure changes local opt-ins without re-enrolling. Only flags that are
// passed explicitly are changed; restart the agent to apply.
func cmdConfigure(args []string) error {
	fs := flag.NewFlagSet("configure", flag.ContinueOnError)
	configPath := fs.String("config", config.DefaultPath(), "Path to agent config")
	allowPower := fs.Bool("allow-power-actions", false, "Allow sleep/restart/shutdown actions from control plane")
	allowService := fs.Bool("allow-service-control", false, "Allow start/stop of Ollama, Docker containers, registered or recognised apps and own processes")
	fileRootsRaw := fs.String("file-roots", "", "Comma-separated allowlisted directories for scoped file browsing (empty clears)")
	allowFileWrite := fs.Bool("allow-file-write", false, "Allow file uploads inside allowlisted --file-roots directories")
	allowUpdate := fs.Bool("allow-self-update", false, "Allow installing signed agent releases from the control plane")
	allowTerminal := fs.Bool("allow-terminal", false, "Allow an interactive shell as this user from the dashboard")
	allowTunnels := fs.Bool("allow-tunnels", false, "Allow forwarding this machine's TCP ports (also VNC and RDP)")
	allowUnlock := fs.Bool("allow-unlock", false, "Allow an administrator to unlock this user's screen from the dashboard (Linux only)")
	allowSSHKeys := fs.Bool("allow-ssh-keys", false, "Allow adding and removing SSH keys for this account from the dashboard")
	allowWork := fs.Bool("allow-workloads", false, "Allow opening the ports of containers in this device's workload account to the tailnet")
	reach := fs.String("workload-reach", "", "How far an administrator may open single ports of containers: tailnet, home (this device's network) or public (the internet)")
	updateKey := fs.String("update-key", "", "Release public key that signed updates must match")
	ciFlags := addCIFlags(fs)
	if err := fs.Parse(args); err != nil {
		return err
	}
	cfg, err := config.Load(*configPath)
	if err != nil {
		return err
	}
	changed := ciFlags.apply(fs, &cfg)
	var wrong error
	fs.Visit(func(f *flag.Flag) {
		switch f.Name {
		case "workload-reach":
			known := map[string]string{"tailnet": "", workloads.ReachHome: workloads.ReachHome, workloads.ReachPublic: workloads.ReachPublic}
			value, ok := known[*reach]
			if !ok {
				wrong = fmt.Errorf("--workload-reach must be tailnet, home or public")
			}
			cfg.WorkloadReach, changed = value, true
		case "allow-power-actions":
			cfg.AllowPowerActions, changed = *allowPower, true
		case "allow-service-control":
			cfg.AllowServiceControl, changed = *allowService, true
		case "file-roots":
			cfg.FileRoots, changed = parseCSVPaths(*fileRootsRaw), true
		case "allow-file-write":
			cfg.AllowFileWrite, changed = *allowFileWrite, true
		case "allow-terminal":
			cfg.AllowTerminal, changed = *allowTerminal, true
		case "allow-tunnels":
			cfg.AllowTunnels, changed = *allowTunnels, true
		case "allow-unlock":
			cfg.AllowUnlock, changed = *allowUnlock, true
		case "allow-ssh-keys":
			cfg.AllowSSHKeys, changed = *allowSSHKeys, true
		case "allow-workloads":
			cfg.AllowWorkloads, changed = *allowWork, true
		case "allow-self-update":
			cfg.AllowSelfUpdate, changed = *allowUpdate, true
		case "update-key":
			cfg.UpdatePublicKey, changed = strings.TrimSpace(*updateKey), true
		}
	})
	if wrong != nil {
		return wrong
	}
	if !changed {
		return fmt.Errorf("nothing to change: pass --allow-terminal, --allow-tunnels, --allow-unlock, --allow-ssh-keys, --allow-power-actions, --allow-service-control, --file-roots, --allow-file-write, --allow-self-update, --update-key, --allow-workloads, --workload-reach and/or --allow-ci")
	}
	if cfg.AllowSelfUpdate {
		if _, err := update.ParsePublicKey(cfg.UpdatePublicKey); err != nil {
			return fmt.Errorf("self-update needs --update-key: %w", err)
		}
	}
	if err := config.Save(*configPath, cfg); err != nil {
		return err
	}
	fmt.Printf("  Terminal: %v, port forwarding: %v, unlock: %v, SSH keys: %v\n", cfg.AllowTerminal, cfg.AllowTunnels, cfg.AllowUnlock, cfg.AllowSSHKeys)
	printCI(cfg)
	fmt.Printf("  Workloads: %v, ports may be opened to: %s\n", cfg.AllowWorkloads, cmp.Or(cfg.WorkloadReach, "tailnet"))
	fmt.Printf("Updated %s\n  Power actions enabled: %v\n  Service control enabled: %v\n  File roots: %v (write=%v)\nSelf-update enabled: %v\nRestart the agent for the change to take effect.\n",
		*configPath, cfg.AllowPowerActions, cfg.AllowServiceControl, cfg.FileRoots, cfg.AllowFileWrite, cfg.AllowSelfUpdate)
	return nil
}

func parseCSVPaths(raw string) []string {
	var out []string
	for _, part := range strings.Split(raw, ",") {
		p := strings.TrimSpace(part)
		if p != "" {
			out = append(out, p)
		}
	}
	return out
}

func cmdMetrics() error {
	hb := client.CollectHeartbeat(context.Background(), client.BuildCapabilities(actions.Allow{}, false, nil), services.NewProber(false), true)
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	return enc.Encode(hb)
}

// stdoutUsable reports whether stdout is a real handle. It is not for the
// windowless (-H=windowsgui) build launched by the Scheduled Task.
func stdoutUsable() bool {
	_, err := os.Stdout.Stat()
	return err == nil
}

const maxLogBytes = 10 << 20

// openLogFile appends to path (0600), rotating once to path+".1" past 10 MiB.
func openLogFile(path string) (*os.File, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, fmt.Errorf("create log directory: %w", err)
	}
	if st, err := os.Stat(path); err == nil && st.Size() > maxLogBytes {
		_ = os.Rename(path, path+".1")
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, fmt.Errorf("open log file: %w", err)
	}
	return f, nil
}
