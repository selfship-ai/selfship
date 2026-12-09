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
		return fmt.Errorf("systemd is required to start aptsy")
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
		fmt.Fprintf(os.Stderr, "aptsy: system service was not installed (%v).\nInstalling a per-user service instead.\n", err)
		system = false
		logPath = userStateLogPath(u.HomeDir)
		if err := installSystemdUser(exe, u.HomeDir, logPath, args); err != nil {
			return err
		}
	}
	logOffset := logLen(logPath)
	var startErr error
	if system {
		startErr = sudo("systemctl", "restart", "aptsy")
	} else {
		startErr = runCmd("systemctl", "--user", "restart", "aptsy")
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
	tmp, err := writeTemp("aptsy-*.service", linuxUnit(exe, username, home, args))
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
	if err := sudo("cp", tmp, "/etc/systemd/system/aptsy.service"); err != nil {
		return err
	}
	if err := sudo("systemctl", "daemon-reload"); err != nil {
		return err
	}
	if err := sudo("systemctl", "enable", "aptsy"); err != nil {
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
	unit := filepath.Join(dir, "aptsy.service")
	if err := os.WriteFile(unit, []byte(linuxUserUnit(exe, home, args)), 0o644); err != nil {
		return err
	}
	if err := runCmd("systemctl", "--user", "daemon-reload"); err != nil {
		return err
	}
	if err := runCmd("systemctl", "--user", "enable", "aptsy"); err != nil {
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
	systemUnit := "/etc/systemd/system/aptsy.service"
	if mode == "system" || fileExists(systemUnit) || fileExists("/var/log/aptsy") {
		if err := sudo("-v"); err != nil {
			return err
		}
		_ = sudo("systemctl", "disable", "--now", "aptsy")
		_ = sudo("rm", "-f", systemUnit)
		_ = sudo("systemctl", "daemon-reload")
		_ = sudo("rm", "-rf", "/var/log/aptsy")
	}
	userUnit := filepath.Join(home, ".config", "systemd", "user", "aptsy.service")
	if mode == "user" || fileExists(userUnit) {
		_ = runCmd("systemctl", "--user", "disable", "--now", "aptsy")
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
		if err := exec.Command("systemctl", "is-active", "--quiet", "aptsy").Run(); err != nil {
			return false, nil
		}
		if err := sudo("systemctl", "stop", "aptsy"); err != nil {
			return false, nil
		}
	case "user":
		if err := exec.Command("systemctl", "--user", "is-active", "--quiet", "aptsy").Run(); err != nil {
			return false, nil
		}
		if err := runCmd("systemctl", "--user", "stop", "aptsy"); err != nil {
			return false, nil
		}
	default:
		return false, nil
	}
	announceStopped()
	return true, nil
}
