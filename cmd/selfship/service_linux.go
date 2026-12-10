//go:build linux

package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
)

func startBackground(args []string) error {
	if _, err := exec.LookPath("systemctl"); err != nil {
		return fmt.Errorf("systemd is required to start selfship")
	}
	u, err := currentUser()
	if err != nil {
		return err
	}
	exe, err := executablePath()
	if err != nil {
		return err
	}
	logPath := serviceLogPath("linux", u.HomeDir)
	system := true
	if err := installSystemdSystem(exe, u.Username, u.HomeDir, logPath, args); err != nil {
		fmt.Fprintf(os.Stderr, "selfship: system service was not installed (%v).\nInstalling a per-user service instead.\n", err)
		system = false
		logPath = userStateLogPath(u.HomeDir)
		if err := installSystemdUser(exe, u.HomeDir, logPath, args); err != nil {
			return err
		}
	}
	logOffset := logLen(logPath)
	var startErr error
	if system {
		startErr = sudo("systemctl", "restart", "selfship")
	} else {
		startErr = runCmd("systemctl", "--user", "restart", "selfship")
	}
	if startErr != nil {
		return startErr
	}
	if err := waitServices(args, logPath, logOffset); err != nil {
		return fmt.Errorf("did not become healthy: %w (see %s)", err, logPath)
	}
	announceStarted(logPath)
	return nil
}

func installSystemdSystem(exe, username, home, logPath string, args []string) error {
	if err := sudo("-v"); err != nil {
		return err
	}
	tmp, err := writeTemp("selfship-*.service", linuxUnit(exe, username, home, args))
	if err != nil {
		return err
	}
	defer os.Remove(tmp)
	if err := sudo("mkdir", "-p", filepath.Dir(logPath)); err != nil {
		return err
	}
	if err := sudo("chown", username, filepath.Dir(logPath)); err != nil {
		return err
	}
	if err := sudo("cp", tmp, "/etc/systemd/system/selfship.service"); err != nil {
		return err
	}
	if err := sudo("systemctl", "daemon-reload"); err != nil {
		return err
	}
	if err := sudo("systemctl", "enable", "selfship"); err != nil {
		return err
	}
	return writeServiceMode("system", logPath)
}

func installSystemdUser(exe, home, logPath string, args []string) error {
	dir := filepath.Join(home, ".config", "systemd", "user")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(logPath), 0o755); err != nil {
		return err
	}
	unit := filepath.Join(dir, "selfship.service")
	if err := os.WriteFile(unit, []byte(linuxUserUnit(exe, home, args)), 0o644); err != nil {
		return err
	}
	if err := runCmd("systemctl", "--user", "daemon-reload"); err != nil {
		return err
	}
	if err := runCmd("systemctl", "--user", "enable", "selfship"); err != nil {
		return err
	}
	if u, err := currentUser(); err == nil {
		_ = runCmd("loginctl", "enable-linger", u.Username)
	}
	return writeServiceMode("user", logPath)
}

func removeService() error {
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	mode, logPath := readServiceMode()
	systemUnit := "/etc/systemd/system/selfship.service"
	if mode == "system" || fileExists(systemUnit) || fileExists("/var/log/selfship") {
		if err := sudo("-v"); err != nil {
			return err
		}
		_ = sudo("systemctl", "disable", "--now", "selfship")
		_ = sudo("rm", "-f", systemUnit)
		_ = sudo("systemctl", "daemon-reload")
		_ = sudo("rm", "-rf", "/var/log/selfship")
	}
	userUnit := filepath.Join(home, ".config", "systemd", "user", "selfship.service")
	if mode == "user" || fileExists(userUnit) {
		_ = runCmd("systemctl", "--user", "disable", "--now", "selfship")
		_ = os.Remove(userUnit)
		_ = runCmd("systemctl", "--user", "daemon-reload")
	}
	if logPath != "" {
		_ = os.Remove(logPath)
	}
	userLog := userStateLogPath(home)
	_ = os.Remove(userLog)
	_ = os.Remove(filepath.Dir(userLog))
	return nil
}

func stopService() (bool, error) {
	mode, _ := readServiceMode()
	switch mode {
	case "system":
		if err := exec.Command("systemctl", "is-active", "--quiet", "selfship").Run(); err != nil {
			return false, nil
		}
		if err := sudo("systemctl", "stop", "selfship"); err != nil {
			return false, nil
		}
	case "user":
		if err := exec.Command("systemctl", "--user", "is-active", "--quiet", "selfship").Run(); err != nil {
			return false, nil
		}
		if err := runCmd("systemctl", "--user", "stop", "selfship"); err != nil {
			return false, nil
		}
	default:
		return false, nil
	}
	announceStopped()
	return true, nil
}

// removeLegacyService removes the boot service an Aptsy install registered,
// so it does not hold the listen ports. It does nothing when there is none.
func removeLegacyService() error {
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	systemUnit := "/etc/systemd/system/" + legacyName + ".service"
	systemLogs := "/var/log/" + legacyName
	if fileExists(systemUnit) || fileExists(systemLogs) {
		fmt.Fprintln(os.Stderr, "Removing the Aptsy boot service.")
		if err := sudo("-v"); err != nil {
			return err
		}
		_ = sudo("systemctl", "disable", "--now", legacyName)
		_ = sudo("rm", "-f", systemUnit)
		_ = sudo("systemctl", "daemon-reload")
		_ = sudo("rm", "-rf", systemLogs)
	}
	userUnit := filepath.Join(home, ".config", "systemd", "user", legacyName+".service")
	if fileExists(userUnit) {
		fmt.Fprintln(os.Stderr, "Removing the Aptsy user service.")
		_ = runCmd("systemctl", "--user", "disable", "--now", legacyName)
		_ = os.Remove(userUnit)
		_ = runCmd("systemctl", "--user", "daemon-reload")
	}
	_ = os.RemoveAll(filepath.Join(home, ".local", "state", legacyName))
	return nil
}

// restartService restarts a running systemd daemon so it runs the binary now
// installed. It returns false when the daemon is not running.
func restartService() (bool, error) {
	mode, _ := readServiceMode()
	switch mode {
	case "system":
		if exec.Command("systemctl", "is-active", "--quiet", "selfship").Run() != nil {
			return false, nil
		}
		return true, sudo("systemctl", "restart", "selfship")
	case "user":
		if exec.Command("systemctl", "--user", "is-active", "--quiet", "selfship").Run() != nil {
			return false, nil
		}
		return true, runCmd("systemctl", "--user", "restart", "selfship")
	}
	return false, nil
}
