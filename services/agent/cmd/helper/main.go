// Command orbit-helper is the optional, privileged part of Orbit. An
// administrator installs it on a device by hand; see docs/security.md. It has
// no network port and runs no commands of others: package helper defines the
// few typed changes it can make.
package main

import (
	"bufio"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"

	"github.com/vctr/compute-hub/services/agent/internal/helper"
	"github.com/vctr/compute-hub/services/agent/internal/host"
)

// Exit codes the agent's command line understands.
const (
	exitFailed  = 1
	exitUndone  = 3
	exitRefused = 4
)

const usage = `Usage: orbit-helper <command>

  install    Set the helper up on this device (needs --user, --device, --server-key, --allow)
  uninstall  Remove it again; --purge also deletes backups and the log
  status     Show the policy, a pending change and the backups
  policy     Change what is allowed: --allow ssh,firewall  --allow-weaken=true|false
  enable     Accept changes again
  disable    Refuse all changes
  restore    Go back to a backup listed by status
  version`

func main() {
	safePath()
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, usage)
		os.Exit(2)
	}
	args := os.Args[2:]
	var err error
	switch os.Args[1] {
	case "install":
		err = cmdInstall(args)
	case "uninstall":
		err = cmdUninstall(args)
	case "status":
		err = cmdStatus()
	case "policy":
		err = cmdPolicy(args)
	case "enable", "disable":
		err = setDisabled(os.Args[1] == "disable")
	case "restore":
		err = cmdRestore(args)
	case "serve":
		err = cmdServe()
	case "once":
		os.Exit(cmdOnce(args))
	case "version":
		fmt.Printf("orbit-helper %s (%s/%s)\n", helper.Version, runtime.GOOS, runtime.GOARCH)
	default:
		fmt.Fprintln(os.Stderr, usage)
		os.Exit(2)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(exitFailed)
	}
}

// safePath keeps programs a user put into their own PATH out of reach.
func safePath() {
	path := "/usr/sbin:/usr/bin:/sbin:/bin"
	if runtime.GOOS == "windows" {
		path = `C:\Windows\System32;C:\Windows;C:\Windows\System32\WindowsPowerShell\v1.0`
	}
	_ = os.Setenv("PATH", path)
	for _, name := range []string{"LD_PRELOAD", "LD_LIBRARY_PATH", "DYLD_INSERT_LIBRARIES", "DYLD_LIBRARY_PATH", "PYTHONPATH", "PYTHONHOME", "PSModulePath"} {
		_ = os.Unsetenv(name)
	}
}

func load() (helper.Dirs, helper.Config, error) {
	if err := needAdmin(); err != nil {
		return helper.Dirs{}, helper.Config{}, err
	}
	dirs := helper.DefaultDirs()
	cfg, err := helper.LoadConfig(host.Real{}, dirs.Config)
	if errors.Is(err, os.ErrNotExist) {
		return dirs, cfg, errors.New("the helper is not installed on this device")
	}
	return dirs, cfg, err
}

func cmdServe() error {
	dirs, cfg, err := load()
	if err != nil {
		return err
	}
	logger := slog.New(slog.NewTextHandler(os.Stderr, nil))
	engine, err := helper.NewEngine(host.Real{}, dirs, cfg)
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	engine.Start(ctx)
	ln, err := helper.Listen(dirs.Socket, cfg)
	if err != nil {
		return err
	}
	logger.Info("orbit helper ready", "version", helper.Version, "allow", cfg.Allow, "disabled", cfg.Disabled)
	return helper.Serve(ctx, ln, engine, cfg, logger)
}

func parseAreas(raw string) []string {
	out := []string{}
	for _, a := range strings.Split(raw, ",") {
		if a = strings.TrimSpace(a); a != "" {
			out = append(out, a)
		}
	}
	return out
}

func cmdInstall(args []string) error {
	fs := flag.NewFlagSet("install", flag.ContinueOnError)
	user := fs.String("user", "", "Account the Orbit agent runs as")
	device := fs.String("device", "", "Device id in Orbit")
	key := fs.String("server-key", "", "Public key of the Orbit server")
	allow := fs.String("allow", "ssh,firewall", "What may be changed: ssh, firewall")
	weaken := fs.Bool("allow-weaken", false, "Also allow changes that lower the protection")
	yes := fs.Bool("yes", false, "Do not ask")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if err := needAdmin(); err != nil {
		return err
	}
	// Before the old policy is read, because it is kept.
	if err := helper.TrustedDir(filepath.Dir(helper.DefaultDirs().Config)); err != nil {
		return err
	}
	account, uid, err := lookupAccount(*user)
	if err != nil {
		return err
	}
	cfg := helper.Config{DeviceID: *device, ServerKey: *key, User: account, UID: uid, Allow: parseAreas(*allow), AllowWeaken: *weaken}
	// Installing again, for example to update, keeps the policy unless asked otherwise.
	given := map[string]bool{}
	fs.Visit(func(f *flag.Flag) { given[f.Name] = true })
	if old, err := helper.LoadConfig(host.Real{}, helper.DefaultDirs().Config); err == nil && old.DeviceID == cfg.DeviceID && old.ServerKey == cfg.ServerKey {
		if !given["allow"] {
			cfg.Allow = old.Allow
		}
		if !given["allow-weaken"] {
			cfg.AllowWeaken = old.AllowWeaken
		}
		cfg.Disabled = old.Disabled
	}
	if err := cfg.Validate(); err != nil {
		return err
	}
	pub, _ := helper.ParseKey(cfg.ServerKey)
	fmt.Printf("Orbit helper %s\n\n  Runs as:       administrator (root)\n  Serves:        only the account %s, through a local socket\n  Trusts:        the Orbit server with key %s\n  May change:    %s\n  May weaken:    %s\n  Program:       %s\n  Log:           %s\n\nCompare the key with the one on the device's security page in Orbit.\n",
		helper.Version, *user, helper.KeyID(pub), strings.Join(cfg.Allow, ", "), map[bool]string{true: "yes", false: "no"}[cfg.AllowWeaken], helper.Program(), helper.DefaultDirs().Log)
	if !*yes && !ask("Install?") {
		return errors.New("nothing was installed")
	}
	if err := stopService(); err != nil {
		return err
	}
	if err := installFiles(cfg); err != nil {
		return err
	}
	if err := startService(); err != nil {
		return err
	}
	fmt.Println("Installed. Orbit shows the helper within a minute.")
	return nil
}

func cmdUninstall(args []string) error {
	fs := flag.NewFlagSet("uninstall", flag.ContinueOnError)
	purge := fs.Bool("purge", false, "Also delete backups and the log")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if err := needAdmin(); err != nil {
		return err
	}
	if err := stopService(); err != nil {
		return err
	}
	// An unconfirmed change must not become final by removing its guard.
	dirs := helper.DefaultDirs()
	if cfg, err := helper.LoadConfig(host.Real{}, dirs.Config); err == nil {
		if engine, err := helper.NewEngine(host.Real{}, dirs, cfg); err == nil {
			engine.Start(context.Background())
			if engine.PendingChange() != nil {
				return errors.New("an unconfirmed change could not be undone; see the log. The helper is stopped but not removed")
			}
		}
	}
	if err := removeFiles(*purge); err != nil {
		return err
	}
	fmt.Println("Removed. SSH and firewall settings stay as they are now.")
	if !*purge {
		fmt.Printf("Backups are kept in %s.\n", dirs.State)
	}
	return nil
}

func cmdStatus() error {
	dirs, cfg, err := load()
	if err != nil {
		return err
	}
	res, err := helper.Call(context.Background(), dirs.Socket, helper.Request{Op: "status"})
	if err != nil {
		return err
	}
	st := res.Status
	if st == nil {
		return errors.New(res.Message)
	}
	fmt.Printf("Version:     %s\nAccepts:     %v\nAccount:     %s\nServer key:  %s\nAllowed:     %s (weakening: %v)\n", st.Version, st.Enabled, cfg.User, st.KeyID, strings.Join(st.Allow, ", "), st.AllowWeaken)
	if st.Pending != nil {
		fmt.Printf("Pending:     %s, undone at %s unless confirmed\n", st.Pending.ChangeID, st.Pending.Deadline.Local().Format("15:04:05"))
	}
	fmt.Println("Backups:")
	for _, b := range st.Backups {
		fmt.Printf("  %s  %s\n", b.ID, b.Summary)
	}
	return nil
}

func restart(change func(*helper.Config) error) error {
	dirs, cfg, err := load()
	if err != nil {
		return err
	}
	if err := change(&cfg); err != nil {
		return err
	}
	if err := helper.SaveConfig(host.Real{}, dirs.Config, cfg); err != nil {
		return err
	}
	if err := stopService(); err != nil {
		return err
	}
	return startService()
}

func cmdPolicy(args []string) error {
	fs := flag.NewFlagSet("policy", flag.ContinueOnError)
	allow := fs.String("allow", "", "What may be changed: ssh, firewall (empty for nothing)")
	weaken := fs.Bool("allow-weaken", false, "Allow changes that lower the protection")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NFlag() == 0 {
		return errors.New("pass --allow and/or --allow-weaken")
	}
	err := restart(func(c *helper.Config) error {
		fs.Visit(func(f *flag.Flag) {
			switch f.Name {
			case "allow":
				c.Allow = parseAreas(*allow)
			case "allow-weaken":
				c.AllowWeaken = *weaken
			}
		})
		return nil
	})
	if err == nil {
		fmt.Println("Saved.")
	}
	return err
}

func setDisabled(off bool) error {
	err := restart(func(c *helper.Config) error { c.Disabled = off; return nil })
	if err == nil {
		fmt.Println(map[bool]string{true: "Turned off.", false: "Turned on."}[off])
	}
	return err
}

func cmdRestore(args []string) error {
	if len(args) != 1 {
		return errors.New("usage: orbit-helper restore <backup id>")
	}
	dirs, cfg, err := load()
	if err != nil {
		return err
	}
	// Two engines must not work on one state, so the service pauses.
	if err := stopService(); err != nil {
		return err
	}
	engine, err := helper.NewEngine(host.Real{}, dirs, cfg)
	if err == nil {
		err = engine.LocalRestore(context.Background(), args[0])
	}
	if err := errors.Join(err, startService()); err != nil {
		return err
	}
	fmt.Println("Restored.")
	return nil
}

// cmdOnce applies one signed change without an installed helper. The agent's
// command line starts it through sudo and says "ask" on stdin once it has
// checked the connection. Only then is the person asked whether to keep the
// change. Anything else, including silence, undoes.
//
// All questions are asked here: sudo also reads the terminal to pass it on, so
// a second program asking there would lose answers to it.
func cmdOnce(args []string) int {
	fs := flag.NewFlagSet("once", flag.ContinueOnError)
	device := fs.String("device", "", "Device id in Orbit")
	key := fs.String("server-key", "", "Public key of the Orbit server")
	raw := fs.String("change", "", "Signed change")
	fail := func(code int, err error) int {
		fmt.Fprintln(os.Stderr, "error:", err)
		return code
	}
	if err := fs.Parse(args); err != nil {
		return fail(exitRefused, err)
	}
	if err := needAdmin(); err != nil {
		return fail(exitRefused, err)
	}
	dirs := helper.DefaultDirs()
	if _, err := os.Stat(dirs.Config); err == nil {
		return fail(exitRefused, errors.New("the helper is installed on this device; apply the change in the dashboard"))
	}
	var env helper.Envelope
	b, err := base64.StdEncoding.DecodeString(*raw)
	if err == nil {
		err = json.Unmarshal(b, &env)
	}
	if err != nil {
		return fail(exitRefused, errors.New("the change is damaged"))
	}
	if err := prepareState(dirs); err != nil {
		return fail(exitFailed, err)
	}
	// The administrator confirms every step on the screen, so the policy is open.
	cfg := helper.Config{DeviceID: *device, ServerKey: *key, User: "administrator", Allow: helper.Areas, AllowWeaken: true}
	engine, err := helper.NewEngine(host.Real{}, dirs, cfg)
	if err != nil {
		return fail(exitFailed, err)
	}
	// Closing the terminal must lead to the way back, not cut it off.
	signals := make(chan os.Signal, 4)
	signal.Notify(signals, os.Interrupt, syscall.SIGTERM, hangup)
	ctx := context.Background()
	err = engine.Once(ctx, env, func(p helper.Plan) bool {
		fmt.Println("\nThis changes on this device:")
		for _, s := range p.Steps {
			mark := " "
			if s.Weakens {
				mark = "!"
			}
			fmt.Printf("  %s %s: %s → %s\n", mark, s.Setting, s.From, s.To)
		}
		for _, w := range p.Warnings {
			fmt.Println("  Note:", w)
		}
		return ask("Apply?")
	})
	if err != nil {
		return fail(exitRefused, err)
	}
	fmt.Println("ORBIT-APPLIED")
	answers := make(chan bool, 1)
	go func() {
		line, _ := bufio.NewReader(os.Stdin).ReadString('\n')
		answers <- strings.TrimSpace(line) == "ask" && ask("Keep the change? Without an answer it is undone in five minutes.")
	}()
	keep := false
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
wait:
	for {
		select {
		case keep = <-answers:
			break wait
		case <-signals:
			break wait
		case <-tick.C:
			if engine.PendingChange() == nil {
				break wait
			}
		}
	}
	kept, err := engine.Finish(ctx, keep)
	switch {
	case err != nil:
		return fail(exitFailed, err)
	case !kept:
		fmt.Println("Undone. The device is as it was before.")
		return exitUndone
	}
	fmt.Println("Kept.")
	return 0
}
