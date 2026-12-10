package config

import (
	"flag"
	"os"
	"strconv"
	"time"

	"github.com/selfship-ai/selfship/internal/apphome"

	"github.com/selfship-ai/selfship/internal/envname"
)

// Config holds runtime settings for all services.
type Config struct {
	WebServerAddr       string
	MCPAddr             string
	DataDir             string
	LogJSON             bool
	AllowRemote         bool
	AuthToken           string
	InsecureAllowRemote bool
	// UpdateMode is UpdateAuto or UpdateOff.
	UpdateMode string
	// UpdateInterval is UpdateHourly or UpdateDaily.
	UpdateInterval string
}

// Default returns production-friendly defaults for local development.
func Default() Config {
	home, _ := os.UserHomeDir()
	return Config{
		WebServerAddr:  "127.0.0.1:45117",
		MCPAddr:        "127.0.0.1:45118",
		DataDir:        apphome.In(home, "ingest_data"),
		LogJSON:        false,
		UpdateMode:     UpdateAuto,
		UpdateInterval: UpdateDaily,
	}
}

// Parse reads flags and environment variables. Flags take precedence over env.
func Parse(args []string) (Config, error) {
	cfg := Default()

	// Load config file defaults first.
	home, _ := os.UserHomeDir()
	cfgFile := apphome.In(home, "config.yml")
	if fileCfg, err := LoadConfigFile(cfgFile); err == nil {
		cfg = mergeConfig(cfg, fileCfg)
	}

	fs := flag.NewFlagSet("selfship", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)

	webserver := fs.String("webserver-addr", cfg.WebServerAddr, "webserver HTTP listen address")
	mcp := fs.String("mcp-addr", cfg.MCPAddr, "MCP HTTP listen address")
	dataDir := fs.String("data-dir", cfg.DataDir, "data directory for ingested chats")
	logJSON := fs.Bool("log-json", cfg.LogJSON, "emit structured JSON logs")
	allowRemote := fs.Bool("insecure-allow-remote", cfg.InsecureAllowRemote, "allow non-loopback binds")

	if err := fs.Parse(args); err != nil {
		return Config{}, err
	}

	cfg.WebServerAddr = envString("WEBSERVER_ADDR", *webserver)
	cfg.MCPAddr = envString("MCP_ADDR", *mcp)
	cfg.DataDir = envname.Or("DATA_DIR", *dataDir)
	cfg.LogJSON = envBool("LOG_JSON", *logJSON)
	cfg.InsecureAllowRemote = envBool("INSECURE_ALLOW_REMOTE", *allowRemote)
	cfg.AllowRemote = cfg.InsecureAllowRemote
	cfg.AuthToken = envname.Or("TOKEN", cfg.AuthToken)

	return cfg, nil
}

type fileConfig struct {
	Version       int    `yaml:"version"`
	WebServerAddr string `yaml:"webserver_addr"`
	MCPAddr       string `yaml:"mcp_addr"`
	DataDir       string `yaml:"data_dir"`
	WebServer     struct {
		Addr    string `yaml:"addr"`
		DataDir string `yaml:"data_dir"`
	} `yaml:"webserver"`
	MCP struct {
		Addr string `yaml:"addr"`
	} `yaml:"mcp"`
	LogJSON bool `yaml:"log_json"`
	Update  struct {
		Mode     string `yaml:"mode"`
		Interval string `yaml:"interval"`
	} `yaml:"update"`
}

// LoadConfigFile reads ~/.selfship/sship-oss/config.yml and returns overrides.
// The file init writes is nested (webserver.addr, mcp.addr). Flat keys are
// still accepted when the nested value is empty.
func LoadConfigFile(path string) (Config, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return Default(), err
	}
	doc, err := parseDocument(b)
	if err != nil {
		return Default(), err
	}
	return doc.Config(), nil
}

func mergeConfig(base, over Config) Config {
	if over.WebServerAddr != "" {
		base.WebServerAddr = over.WebServerAddr
	}
	if over.MCPAddr != "" {
		base.MCPAddr = over.MCPAddr
	}
	if over.DataDir != "" {
		base.DataDir = over.DataDir
	}
	base.LogJSON = over.LogJSON
	if over.UpdateMode != "" {
		base.UpdateMode = over.UpdateMode
	}
	if over.UpdateInterval != "" {
		base.UpdateInterval = over.UpdateInterval
	}
	return base
}

func envString(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

func envBool(key string, fallback bool) bool {
	v := os.Getenv(key)
	switch v {
	case "1", "true", "TRUE", "yes", "YES":
		return true
	case "0", "false", "FALSE", "no", "NO":
		return false
	default:
		return fallback
	}
}

// EnvInt reads an optional int env.
func EnvInt(key string, fallback int) int {
	v := os.Getenv(key)
	if v == "" {
		return fallback
	}
	n, err := strconv.Atoi(v)
	if err != nil {
		return fallback
	}
	return n
}

// UpdateEvery is how long the daemon waits between release checks.
func (c Config) UpdateEvery() time.Duration {
	if c.UpdateInterval == UpdateHourly {
		return time.Hour
	}
	return 24 * time.Hour
}
