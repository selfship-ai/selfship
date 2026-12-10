package main

import (
	"context"
	"errors"
	"fmt"
	"html"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"os/user"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/selfship-ai/selfship/internal/app"
	"github.com/selfship-ai/selfship/internal/config"
	initpkg "github.com/selfship-ai/selfship/internal/init"
	"github.com/selfship-ai/selfship/internal/version"
)

const serviceEnv = "SELFSHIP_SERVICE"

// legacyName is the name boot services and binaries had before the Aptsy rename.
const legacyName = "aptsy"

func serviceLogPath(goos, home string) string {
	switch goos {
	case "darwin":
		return filepath.Join(home, "Library", "Logs", "selfship.log")
	case "windows":
		base := os.Getenv("LOCALAPPDATA")
		if base == "" {
			base = filepath.Join(home, "AppData", "Local")
		}
		return filepath.Join(base, "selfship", "selfship.log")
	default:
		return filepath.Join("/var/log/selfship", "selfship.log")
	}
}

func userStateLogPath(home string) string {
	return filepath.Join(home, ".local", "state", "selfship", "selfship.log")
}

func runDev() int {
	cfg, err := config.Parse(os.Args[2:])
	if err != nil {
		fmt.Fprintf(os.Stderr, "config error: %v\n", err)
		return 2
	}
	logger := newLogger(cfg.LogJSON)
	logger.Info("starting selfship dev",
		"version", version.Version,
		"commit", version.Commit,
		"data_dir", cfg.DataDir,
		"web", cfg.WebServerAddr,
	)
	fmt.Fprintf(os.Stderr, "selfship dev  http://%s  data %s\n", cfg.WebServerAddr, cfg.DataDir)
	fmt.Fprintln(os.Stderr, "Boot service is not running this process. Bring it back later with: selfship start")

	if err := acquirePID(); err != nil {
		logger.Error("pid file", "error", err)
		return 1
	}
	defer releasePID()

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	if err := app.Run(ctx, cfg, logger); err != nil {
		logger.Error("selfship exited with error", "error", err)
		return 1
	}
	logger.Info("selfship dev stopped")
	return 0
}

func runService() int {
	if os.Getenv(serviceEnv) != "1" {
		fmt.Fprintln(os.Stderr, "selfship runs in the background. Use selfship start.")
		return 2
	}
	// Rewrite retired listener ports before they are read. The parent start
	// command does this too; boot runs this process directly.
	if err := initpkg.RetargetLegacyListeners(); err != nil {
		fmt.Fprintf(os.Stderr, "selfship: %v\n", err)
		return 1
	}
	cfg, err := config.Parse(os.Args[2:])
	if err != nil {
		fmt.Fprintf(os.Stderr, "config error: %v\n", err)
		return 2
	}
	home, _ := os.UserHomeDir()
	_, logPath := readServiceMode()
	if logPath == "" {
		logPath = serviceLogPath(runtime.GOOS, home)
	}
	if err := redirectLogs(logPath); err != nil {
		fmt.Fprintf(os.Stderr, "selfship: log file: %v\n", err)
		return 1
	}

	logger := newLogger(cfg.LogJSON)
	logger.Info("starting selfship",
		"version", version.Version,
		"commit", version.Commit,
		"built", version.Date,
		"log", logPath,
	)

	if err := acquirePID(); err != nil {
		logger.Error("pid file", "error", err)
		return 1
	}

	updater, err := newDaemonUpdater(logger)
	if err != nil {
		logger.Warn("automatic updates are off", "error", err)
	}
	// A new version that keeps failing to start is replaced by the previous one.
	if updater != nil && updater.started() {
		releasePID()
		return relaunchOrFail(updater.exe, logger)
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	var restart atomic.Bool
	if updater != nil {
		go updater.confirmWhenHealthy(ctx, cfg.WebServerAddr)
		go updater.loop(ctx, func() {
			restart.Store(true)
			cancel()
		})
	}

	runErr := app.Run(ctx, cfg, logger)
	releasePID()
	if runErr != nil {
		logger.Error("selfship exited with error", "error", runErr)
		if updater != nil && updater.failed(runErr) {
			return relaunchOrFail(updater.exe, logger)
		}
		return 1
	}
	if restart.Load() {
		logger.Info("restarting into the new version")
		return relaunchOrFail(updater.exe, logger)
	}
	logger.Info("selfship stopped cleanly")
	return 0
}

// relaunchOrFail runs the installed binary in place of this process. On Unix
// it does not return when it works.
func relaunchOrFail(exe string, logger *slog.Logger) int {
	if err := relaunch(relaunchPath(exe)); err != nil {
		logger.Error("relaunch failed", "error", err)
		return 1
	}
	return 0
}

func redirectLogs(path string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	os.Stdout = f
	os.Stderr = f
	return nil
}

// serviceReadyTimeout covers opening a large database. The legacy message
// backfill scans the messages table once and can take longer than a small file.
const serviceReadyTimeout = 2 * time.Minute

var healthClient = &http.Client{Timeout: 2 * time.Second}

func waitHealthy(addr, logPath string, logOffset int64, noted *bool) error {
	url := "http://" + addr + "/health"
	deadline := time.Now().Add(serviceReadyTimeout)
	started := time.Now()
	var last error
	for time.Now().Before(deadline) {
		resp, err := healthClient.Get(url)
		if err == nil {
			resp.Body.Close()
			if resp.StatusCode < 500 {
				return nil
			}
			last = fmt.Errorf("health returned %s", resp.Status)
		} else {
			last = err
		}
		if msg := startupFailure(readLogSince(logPath, logOffset)); msg != "" {
			return errors.New(msg)
		}
		if noted != nil && !*noted && time.Since(started) > 3*time.Second {
			fmt.Fprintln(os.Stderr, "selfship is opening its database. A large database can take a minute.")
			*noted = true
		}
		time.Sleep(300 * time.Millisecond)
	}
	if msg := startupFailure(readLogSince(logPath, logOffset)); msg != "" {
		return errors.New(msg)
	}
	if last == nil {
		last = fmt.Errorf("timed out")
	}
	return fmt.Errorf("not listening after %s: %w", serviceReadyTimeout, last)
}

func logLen(path string) int64 {
	fi, err := os.Stat(path)
	if err != nil {
		return 0
	}
	return fi.Size()
}

func readLogSince(path string, offset int64) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil || fi.Size() <= offset {
		return ""
	}
	start := offset
	if start < 0 {
		start = 0
	}
	const max = 64 << 10
	if fi.Size()-start > max {
		start = fi.Size() - max
	}
	if _, err := f.Seek(start, io.SeekStart); err != nil {
		return ""
	}
	b, err := io.ReadAll(f)
	if err != nil {
		return ""
	}
	return string(b)
}

// startupFailure reads log text written since this start and returns a reason
// the process cannot become healthy. Empty means it is still starting.
func startupFailure(chunk string) string {
	var found string
	for _, line := range strings.Split(chunk, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		switch {
		case strings.Contains(line, "database is locked") || strings.Contains(line, "SQLITE_BUSY"):
			found = "the database is locked by another process. Close any other selfship or sqlite session using the Selfship database, then start again."
		case strings.Contains(line, "disk image is malformed") || strings.Contains(line, "SQLITE_CORRUPT"):
			found = "the database is corrupt."
		case strings.Contains(line, "database or disk is full") || strings.Contains(line, "SQLITE_FULL"):
			found = "the disk is full, so the database could not be opened."
		case strings.Contains(line, "address already in use"):
			found = "the listen address is already in use."
		case strings.Contains(line, "level=ERROR"):
			if msg := slogValue(line, "error"); msg != "" {
				found = msg
			} else if msg := slogValue(line, "msg"); msg != "" {
				found = msg
			} else {
				found = line
			}
		}
	}
	return found
}

func slogValue(line, key string) string {
	needle := key + `="`
	i := strings.Index(line, needle)
	if i < 0 {
		return ""
	}
	rest := line[i+len(needle):]
	var b strings.Builder
	for i := 0; i < len(rest); i++ {
		if rest[i] == '\\' && i+1 < len(rest) {
			b.WriteByte(rest[i+1])
			i++
			continue
		}
		if rest[i] == '"' {
			return b.String()
		}
		b.WriteByte(rest[i])
	}
	return ""
}

func currentUser() (*user.User, error) {
	u, err := user.Current()
	if err != nil {
		return nil, fmt.Errorf("current user: %w", err)
	}
	if u.HomeDir == "" || u.Username == "" {
		return nil, fmt.Errorf("current user has no name or home directory")
	}
	return u, nil
}

func executablePath() (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	if resolved, err := filepath.EvalSymlinks(exe); err == nil {
		exe = resolved
	}
	return exe, nil
}

func quoteExec(parts ...string) string {
	quoted := make([]string, 0, len(parts))
	for _, part := range parts {
		if strings.ContainsAny(part, " \t\"") {
			part = `"` + strings.ReplaceAll(part, `"`, `\"`) + `"`
		}
		quoted = append(quoted, part)
	}
	return strings.Join(quoted, " ")
}

func linuxUnit(bin, username, home string, args []string) string {
	execStart := quoteExec(append([]string{bin, "run"}, args...)...)
	return strings.TrimSpace(fmt.Sprintf(`
[Unit]
Description=Selfship
After=network-online.target
Wants=network-online.target

[Service]
Type=simple
User=%s
Environment=HOME=%s
Environment=%s=1
WorkingDirectory=%s
ExecStart=%s
Restart=on-failure
RestartSec=2

[Install]
WantedBy=multi-user.target
`, username, home, serviceEnv, home, execStart)) + "\n"
}

func linuxUserUnit(bin, home string, args []string) string {
	execStart := quoteExec(append([]string{bin, "run"}, args...)...)
	return strings.TrimSpace(fmt.Sprintf(`
[Unit]
Description=Selfship
After=network-online.target

[Service]
Type=simple
Environment=HOME=%s
Environment=%s=1
WorkingDirectory=%s
ExecStart=%s
Restart=on-failure
RestartSec=2

[Install]
WantedBy=default.target
`, home, serviceEnv, home, execStart)) + "\n"
}

func darwinPlist(bin, username, home, logPath string, args []string) string {
	var argv strings.Builder
	for _, part := range append([]string{bin, "run"}, args...) {
		argv.WriteString("    <string>")
		argv.WriteString(html.EscapeString(part))
		argv.WriteString("</string>\n")
	}
	return fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
  <key>Label</key>
  <string>ai.selfship.daemon</string>
  <key>UserName</key>
  <string>%s</string>
  <key>ProgramArguments</key>
  <array>
%s  </array>
  <key>EnvironmentVariables</key>
  <dict>
    <key>HOME</key>
    <string>%s</string>
    <key>%s</key>
    <string>1</string>
  </dict>
  <key>RunAtLoad</key>
  <true/>
  <key>KeepAlive</key>
  <dict>
    <key>SuccessfulExit</key>
    <false/>
  </dict>
  <key>StandardOutPath</key>
  <string>%s</string>
  <key>StandardErrorPath</key>
  <string>%s</string>
</dict>
</plist>
`, html.EscapeString(username), argv.String(), html.EscapeString(home), serviceEnv, html.EscapeString(logPath), html.EscapeString(logPath))
}

func fileExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

func serviceModePath() string {
	return filepath.Join(initpkg.SelfshipHome(), "service.mode")
}

func writeServiceMode(mode, logPath string) error {
	if err := os.MkdirAll(filepath.Dir(serviceModePath()), 0o755); err != nil {
		return err
	}
	body := mode + "\n" + logPath + "\n"
	return os.WriteFile(serviceModePath(), []byte(body), 0o644)
}

func readServiceMode() (mode, logPath string) {
	b, err := os.ReadFile(serviceModePath())
	if err != nil {
		return "", ""
	}
	lines := strings.Split(strings.TrimSpace(string(b)), "\n")
	mode = lines[0]
	if len(lines) > 1 {
		logPath = lines[1]
	}
	return mode, logPath
}

func sudo(args ...string) error {
	cmd := exec.Command("sudo", args...)
	cmd.Stdin = os.Stdin
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("sudo %s: %w", strings.Join(args, " "), err)
	}
	return nil
}

func runCmd(name string, args ...string) error {
	cmd := exec.Command(name, args...)
	cmd.Stdin = os.Stdin
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("%s %s: %w", name, strings.Join(args, " "), err)
	}
	return nil
}

func writeTemp(pattern, body string) (string, error) {
	f, err := os.CreateTemp("", pattern)
	if err != nil {
		return "", err
	}
	path := f.Name()
	if _, err := f.WriteString(body); err != nil {
		f.Close()
		os.Remove(path)
		return "", err
	}
	if err := f.Close(); err != nil {
		os.Remove(path)
		return "", err
	}
	return path, nil
}

func announceStarted(logPath string) {
	fmt.Printf("selfship started in the background.\nlog: %s\nIt will start again when the machine boots.\n", logPath)
}

func announceStopped() {
	fmt.Println("selfship stopped.")
	if runtime.GOOS == "windows" {
		fmt.Println("Run selfship start again after you sign in.")
		return
	}
	fmt.Println("It will start again when the machine boots.")
}

func stopBackground() error {
	stopped, err := stopService()
	if err != nil {
		return err
	}
	if stopped {
		return nil
	}
	if err := stopRecordedProcess(); err != nil {
		if os.IsNotExist(err) {
			fmt.Println("selfship is not running.")
			return nil
		}
		return err
	}
	announceStopped()
	return nil
}

// serviceAddrs is where this start will listen. The web server and MCP server
// come up in parallel, so a web health check alone can succeed while MCP is
// still binding.
func serviceAddrs(args []string) (web, mcp string) {
	web, mcp = "127.0.0.1:45117", "127.0.0.1:45118"
	cfg, err := config.Parse(args)
	if err != nil {
		return web, mcp
	}
	if cfg.WebServerAddr != "" {
		web = cfg.WebServerAddr
	}
	if cfg.MCPAddr != "" {
		mcp = cfg.MCPAddr
	}
	return web, mcp
}

// waitServices returns only after both listeners answer /health.
// logOffset is the log file size before this process was started, so an error
// from an earlier run is not treated as this start failing.
func waitServices(args []string, logPath string, logOffset int64) error {
	if logPath == "" {
		_, logPath = readServiceMode()
	}
	web, mcp := serviceAddrs(args)
	noted := false
	if err := waitHealthy(web, logPath, logOffset, &noted); err != nil {
		return err
	}
	if mcp == web {
		return nil
	}
	if err := waitHealthy(mcp, logPath, logOffset, &noted); err != nil {
		return fmt.Errorf("mcp: %w", err)
	}
	return nil
}
