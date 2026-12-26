package config

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

type Config struct {
	Env               string
	ListenAddr        string
	DBPath            string
	AllowedOrigins    []string
	CookieSecure      bool
	SessionTTL        time.Duration
	HeartbeatInterval time.Duration
	HeartbeatTimeout  time.Duration
	WolBroadcast      string
	WolPort           int
	AdminEmail        string
	AdminPassword     string
	AdminName         string
	SetupToken        string
	SetupTokenFile    string
	SeedDemo          bool
	LogFormat         string
	Version           string
	// MetricsRetention bounds how long per-heartbeat samples are kept.
	MetricsRetention time.Duration
	// SSHKeyPath is an optional 0600 private key path used as fallback for SSH sessions.
	SSHKeyPath     string
	SessionIdleTTL time.Duration
	SessionMaxTTL  time.Duration
	// NotifyWebhookURL is an optional self-hosted webhook endpoint (e.g., ntfy/Gotify/HA)
	// that receives every message. Empty = none.
	NotifyWebhookURL string
	// PushKeyPath holds the server's own key for push messages; empty puts it
	// beside the database. PushContact is the address push services ask for.
	PushKeyPath string
	PushContact string
	// HelperKeyPath holds the key that signs changes for privileged helpers;
	// empty puts it beside the database.
	HelperKeyPath string
	// EnergyDir holds the access tokens of power meters (0600), out of backups.
	EnergyDir string
	// ReleaseDir holds the signed agent release offered to self-updating agents.
	ReleaseDir string
	// TunnelHost is the address temporary port tunnels listen on; empty picks
	// the server's Tailscale address.
	TunnelHost string
	// Server self-update. UpdaterUnit is empty unless the installer set it up.
	UpdaterUnit   string
	UpdatesDir    string
	CIDir         string // holds the CI settings and GitHub token
	UpdateKeyPath string
	// AppDir is the version link the services run from.
	AppDir string
	// GatewayURL is where the updater checks that a new version works.
	GatewayURL string
	// GitHubAPI overrides the release API, for GitHub Enterprise and tests.
	GitHubAPI string
}

// Version is stamped at build time from the VERSION file.
var Version = "0.16.0"

func Load() Config {
	env := getEnv("COMPUTE_HUB_ENV", "production")
	defaultOrigins := "http://localhost:3000,http://127.0.0.1:3000"
	originsRaw := getEnv("COMPUTE_HUB_ALLOWED_ORIGINS", defaultOrigins)
	var origins []string
	for _, o := range strings.Split(originsRaw, ",") {
		o = strings.TrimSpace(strings.TrimRight(o, "/"))
		if o != "" {
			origins = append(origins, o)
		}
	}

	return Config{
		Env:               env,
		ListenAddr:        getEnv("COMPUTE_HUB_LISTEN_ADDR", "127.0.0.1:8080"),
		DBPath:            getEnv("COMPUTE_HUB_DB_PATH", "./data/compute-hub.db"),
		AllowedOrigins:    origins,
		CookieSecure:      getBool("COMPUTE_HUB_COOKIE_SECURE", env == "production"),
		SessionTTL:        getDuration("COMPUTE_HUB_SESSION_TTL", 7*24*time.Hour),
		HeartbeatInterval: getDuration("COMPUTE_HUB_HEARTBEAT_INTERVAL", 15*time.Second),
		HeartbeatTimeout:  getDuration("COMPUTE_HUB_HEARTBEAT_TIMEOUT", 45*time.Second),
		WolBroadcast:      getEnv("COMPUTE_HUB_WOL_BROADCAST", "255.255.255.255"),
		WolPort:           getInt("COMPUTE_HUB_WOL_PORT", 9),
		AdminEmail:        strings.TrimSpace(os.Getenv("COMPUTE_HUB_ADMIN_EMAIL")),
		AdminPassword:     os.Getenv("COMPUTE_HUB_ADMIN_PASSWORD"),
		AdminName:         getEnv("COMPUTE_HUB_ADMIN_NAME", "Owner"),
		SetupToken:        strings.TrimSpace(os.Getenv("COMPUTE_HUB_SETUP_TOKEN")),
		SetupTokenFile:    getEnv("COMPUTE_HUB_SETUP_TOKEN_FILE", ""),
		SeedDemo:          getBool("COMPUTE_HUB_SEED_DEMO", false),
		LogFormat:         getEnv("COMPUTE_HUB_LOG_FORMAT", "text"),
		Version:           Version,
		MetricsRetention:  getDuration("COMPUTE_HUB_METRICS_RETENTION", 7*24*time.Hour),
		SSHKeyPath:        strings.TrimSpace(os.Getenv("COMPUTE_HUB_SSH_KEY_PATH")),
		SessionIdleTTL:    getDuration("COMPUTE_HUB_SESSION_IDLE_TTL", 15*time.Minute),
		SessionMaxTTL:     getDuration("COMPUTE_HUB_SESSION_MAX_TTL", 60*time.Minute),
		NotifyWebhookURL:  strings.TrimSpace(os.Getenv("COMPUTE_HUB_NOTIFY_WEBHOOK_URL")),
		PushKeyPath:       strings.TrimSpace(os.Getenv("COMPUTE_HUB_PUSH_KEY")),
		PushContact:       getEnv("COMPUTE_HUB_PUSH_CONTACT", "mailto:orbit@example.com"),
		EnergyDir:         filepath.Dir(getEnv("COMPUTE_HUB_DB_PATH", "./data/compute-hub.db")),
		HelperKeyPath:     strings.TrimSpace(os.Getenv("COMPUTE_HUB_HELPER_KEY")),
		TunnelHost:        strings.TrimSpace(os.Getenv("COMPUTE_HUB_TUNNEL_HOST")),
		UpdaterUnit:       strings.TrimSpace(os.Getenv("COMPUTE_HUB_UPDATER_UNIT")),
		CIDir:             getEnv("COMPUTE_HUB_CI_DIR", filepath.Join(filepath.Dir(getEnv("COMPUTE_HUB_DB_PATH", "./data/compute-hub.db")), "ci")),
		UpdatesDir:        getEnv("COMPUTE_HUB_UPDATES_DIR", filepath.Join(filepath.Dir(getEnv("COMPUTE_HUB_DB_PATH", "./data/compute-hub.db")), "updates")),
		UpdateKeyPath:     getEnv("COMPUTE_HUB_UPDATE_KEY", filepath.Join(filepath.Dir(getEnv("COMPUTE_HUB_DB_PATH", "./data/compute-hub.db")), "update.pub")),
		AppDir:            strings.TrimSpace(os.Getenv("COMPUTE_HUB_APP_DIR")),
		GatewayURL:        getEnv("COMPUTE_HUB_GATEWAY_URL", "http://127.0.0.1:8443"),
		GitHubAPI:         strings.TrimSpace(os.Getenv("COMPUTE_HUB_GITHUB_API")),
		ReleaseDir:        getEnv("COMPUTE_HUB_RELEASE_DIR", filepath.Join(filepath.Dir(getEnv("COMPUTE_HUB_DB_PATH", "./data/compute-hub.db")), "releases")),
	}
}

func (c Config) Validate() error {
	if c.ListenAddr == "" {
		return fmt.Errorf("COMPUTE_HUB_LISTEN_ADDR must not be empty")
	}
	if c.DBPath == "" {
		return fmt.Errorf("COMPUTE_HUB_DB_PATH must not be empty")
	}
	if c.WolPort < 1 || c.WolPort > 65535 {
		return fmt.Errorf("COMPUTE_HUB_WOL_PORT must be between 1 and 65535")
	}
	if c.HeartbeatTimeout <= c.HeartbeatInterval {
		return fmt.Errorf("COMPUTE_HUB_HEARTBEAT_TIMEOUT must exceed COMPUTE_HUB_HEARTBEAT_INTERVAL")
	}
	if c.MetricsRetention < time.Hour || c.MetricsRetention > 366*24*time.Hour {
		return fmt.Errorf("COMPUTE_HUB_METRICS_RETENTION must be between 1h and 8784h")
	}
	return nil
}

func getEnv(key, fallback string) string {
	if v, ok := os.LookupEnv(key); ok && strings.TrimSpace(v) != "" {
		return strings.TrimSpace(v)
	}
	return fallback
}

func getBool(key string, fallback bool) bool {
	v, ok := os.LookupEnv(key)
	if !ok || strings.TrimSpace(v) == "" {
		return fallback
	}
	b, err := strconv.ParseBool(strings.TrimSpace(v))
	if err != nil {
		return fallback
	}
	return b
}

func getInt(key string, fallback int) int {
	v, ok := os.LookupEnv(key)
	if !ok || strings.TrimSpace(v) == "" {
		return fallback
	}
	n, err := strconv.Atoi(strings.TrimSpace(v))
	if err != nil {
		return fallback
	}
	return n
}

func getDuration(key string, fallback time.Duration) time.Duration {
	v, ok := os.LookupEnv(key)
	if !ok || strings.TrimSpace(v) == "" {
		return fallback
	}
	d, err := time.ParseDuration(strings.TrimSpace(v))
	if err != nil {
		return fallback
	}
	return d
}
