package services

// Well-known programs the agent recognises without registration. The paths are
// fixed here, so the control plane still cannot name a program to run; starting
// and stopping them needs --allow-service-control like every other entry.

import (
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
)

// known is a program and where its installer puts it, per operating system.
// Paths may use %VARIABLES% (Windows), ~ and wildcards.
type known struct {
	id, name string
	darwin   []string
	windows  []string
	// unit is a systemd user unit on Linux; system units need root to control.
	unit string
	// also names executables that belong to the program but live elsewhere.
	also []string
}

// Programs that would cut the connection to the device (Tailscale, VPNs) are
// left out on purpose, as are those that need administrator rights.
var catalog = []known{
	{id: "t3-code", name: "T3 Code", darwin: []string{"/Applications/T3 Code*.app"}, windows: []string{`%LOCALAPPDATA%\Programs\*\T3 Code*.exe`}},
	{id: "docker-desktop", name: "Docker Desktop", darwin: []string{"/Applications/Docker.app"}, windows: []string{`%ProgramFiles%\Docker\Docker\Docker Desktop.exe`}},
	{id: "orbstack", name: "OrbStack", darwin: []string{"/Applications/OrbStack.app"}},
	{id: "steam", name: "Steam", darwin: []string{"/Applications/Steam.app"}, windows: []string{`%ProgramFiles(x86)%\Steam\steam.exe`},
		also: []string{"~/Library/Application Support/Steam/Steam.AppBundle/Steam/Contents/MacOS/steam_osx"}},
	{id: "epic-games", name: "Epic Games Launcher", windows: []string{
		`%ProgramFiles(x86)%\Epic Games\Launcher\Portal\Binaries\Win64\EpicGamesLauncher.exe`,
		`%ProgramFiles%\Epic Games\Launcher\Portal\Binaries\Win64\EpicGamesLauncher.exe`}},
	{id: "gog-galaxy", name: "GOG Galaxy", windows: []string{`%ProgramFiles(x86)%\GOG Galaxy\GalaxyClient.exe`}},
	{id: "playnite", name: "Playnite", windows: []string{`%LOCALAPPDATA%\Playnite\Playnite.DesktopApp.exe`}},
	{id: "obs", name: "OBS Studio", darwin: []string{"/Applications/OBS.app"}, windows: []string{`%ProgramFiles%\obs-studio\bin\64bit\obs64.exe`}},
	{id: "spotify", name: "Spotify", darwin: []string{"/Applications/Spotify.app"}, windows: []string{`%APPDATA%\Spotify\Spotify.exe`}},
	{id: "blender", name: "Blender", darwin: []string{"/Applications/Blender.app"}, windows: []string{`%ProgramFiles%\Blender Foundation\Blender *\blender.exe`}},
	{id: "plex-server", name: "Plex Media Server", darwin: []string{"/Applications/Plex Media Server.app"}, windows: []string{
		`%ProgramFiles%\Plex\Plex Media Server\Plex Media Server.exe`,
		`%ProgramFiles(x86)%\Plex\Plex Media Server\Plex Media Server.exe`}},
	{id: "jellyfin-server", name: "Jellyfin", darwin: []string{"/Applications/Jellyfin.app"}, unit: "jellyfin.service"},
	{id: "syncthing", name: "Syncthing", darwin: []string{"/Applications/Syncthing.app"}, unit: "syncthing.service"},
	{id: "lm-studio", name: "LM Studio", darwin: []string{"/Applications/LM Studio.app"}, windows: []string{`%LOCALAPPDATA%\Programs\LM Studio\LM Studio.exe`}},
}

// installedApps returns the catalog entries found on this device.
func installedApps() []App {
	out := []App{}
	for _, k := range catalog {
		if runtime.GOOS == "linux" {
			if k.unit != "" && userUnitExists(k.unit) {
				out = append(out, App{ID: k.id, Name: k.name, Unit: k.unit})
			}
			continue
		}
		patterns := k.darwin
		if runtime.GOOS == "windows" {
			patterns = k.windows
		}
		if path := firstMatch(patterns, os.Getenv); path != "" {
			a := App{ID: k.id, Name: k.name, Path: path}
			for _, p := range k.also {
				a.also = append(a.also, expand(p, os.Getenv))
			}
			out = append(out, a)
		}
	}
	return out
}

// userUnitExists looks for a unit file the user installed or enabled. A file
// that the distribution merely ships does not count.
func userUnitExists(unit string) bool {
	home, err := os.UserHomeDir()
	if err != nil {
		return false
	}
	dir := filepath.Join(home, ".config", "systemd", "user")
	return fileExists(filepath.Join(dir, unit)) || fileExists(filepath.Join(dir, "default.target.wants", unit))
}

// firstMatch resolves patterns to the first program that exists. With several
// versions installed, the last one by name wins.
func firstMatch(patterns []string, env func(string) string) string {
	for _, p := range patterns {
		p = expand(p, env)
		if p == "" {
			continue
		}
		found, _ := filepath.Glob(p)
		if len(found) > 0 {
			return found[len(found)-1]
		}
	}
	return ""
}

// expand fills in ~ and %VARIABLES%; it returns "" when one is not set.
func expand(p string, env func(string) string) string {
	if rest, ok := strings.CutPrefix(p, "~/"); ok {
		home, err := os.UserHomeDir()
		if err != nil {
			return ""
		}
		return filepath.Join(home, rest)
	}
	if rest, ok := strings.CutPrefix(p, "%"); ok {
		name, tail, ok := strings.Cut(rest, "%")
		value := env(name)
		if !ok || value == "" {
			return ""
		}
		return value + tail
	}
	return p
}

// allApps is what the owner registered, followed by recognised programs that
// are not registered already.
func (p *Prober) allApps() []App {
	apps := slices.Clone(p.apps)
	for _, a := range p.recognise() {
		if !slices.ContainsFunc(p.apps, func(b App) bool {
			return b.ID == a.ID || (a.Unit != "" && b.Unit == a.Unit) ||
				(a.Path != "" && (samePath(b.Path, a.Path) || strings.HasPrefix(b.Path, a.Path+"/")))
		}) {
			apps = append(apps, a)
		}
	}
	return apps
}
