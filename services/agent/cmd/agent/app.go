package main

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/vctr/compute-hub/services/agent/internal/config"
	"github.com/vctr/compute-hub/services/agent/internal/services"
)

type stringList []string

func (l *stringList) String() string     { return strings.Join(*l, " ") }
func (l *stringList) Set(v string) error { *l = append(*l, v); return nil }

// cmdApp manages the programs and services that Orbit may start and stop here.
func cmdApp(args []string) error {
	usage := "usage: compute-hub-agent app <add|list|remove> [--name N] [--path P | --unit U] [--arg A]… [--port N]"
	if len(args) == 0 {
		return fmt.Errorf("%s", usage)
	}
	fs := flag.NewFlagSet("app "+args[0], flag.ContinueOnError)
	configPath := fs.String("config", config.DefaultPath(), "Agent configuration file")
	name := fs.String("name", "", "Display name")
	path := fs.String("path", "", "Program to start (an .app bundle on macOS)")
	unit := fs.String("unit", "", "systemd user unit, launchd label or Windows service")
	port := fs.Int("port", 0, "Local TCP port that answers when it is up")
	id := fs.String("id", "", "Entry to remove")
	var argv stringList
	fs.Var(&argv, "arg", "Argument for the program (repeatable)")
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	cfg, err := config.Load(*configPath)
	if err != nil {
		return err
	}
	switch args[0] {
	case "list":
		if len(cfg.Apps) == 0 {
			fmt.Println("No applications registered.")
		}
		for _, a := range cfg.Apps {
			fmt.Printf("%s  %s  %s%s %s\n", a.ID, a.Name, a.Path, a.Unit, strings.Join(a.Args, " "))
		}
		return nil
	case "add":
		app := services.App{ID: services.AppID(*name), Name: strings.TrimSpace(*name), Args: argv, Unit: strings.TrimSpace(*unit), Port: *port}
		if app.ID == "" || (*path == "") == (app.Unit == "") {
			return fmt.Errorf("give --name and exactly one of --path or --unit")
		}
		if app.Port < 0 || app.Port > 65535 || strings.HasPrefix(app.Unit, "-") {
			return fmt.Errorf("invalid --port or --unit")
		}
		if *path != "" {
			abs, err := filepath.Abs(*path)
			if err != nil {
				return err
			}
			if _, err := os.Stat(abs); err != nil {
				return fmt.Errorf("program not found: %w", err)
			}
			app.Path = abs
		}
		cfg.Apps = slices.DeleteFunc(cfg.Apps, func(a services.App) bool { return a.ID == app.ID })
		cfg.Apps = append(cfg.Apps, app)
		fmt.Printf("Registered %s (id %s).\n", app.Name, app.ID)
	case "remove":
		key := *id
		if key == "" {
			key = services.AppID(*name)
		}
		before := len(cfg.Apps)
		cfg.Apps = slices.DeleteFunc(cfg.Apps, func(a services.App) bool { return a.ID == key })
		if len(cfg.Apps) == before {
			return fmt.Errorf("no application %q is registered", key)
		}
		fmt.Println("Removed.")
	default:
		return fmt.Errorf("%s", usage)
	}
	if err := config.Save(*configPath, cfg); err != nil {
		return err
	}
	if !cfg.AllowServiceControl {
		fmt.Println("Starting and stopping is off on this device: compute-hub-agent configure --allow-service-control")
	}
	fmt.Println("Restart the agent for the change to take effect.")
	return nil
}
