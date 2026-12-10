//go:build darwin

package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
)

const launchdLabel = "ai.selfship.daemon"
const launchdPlist = "/Library/LaunchDaemons/ai.selfship.daemon.plist"

func startBackground(args []string) error {
	u, err := currentUser()
	if err != nil {
		return err
	}
	exe, err := executablePath()
	if err != nil {
		return err
	}
	logPath := serviceLogPath("darwin", u.HomeDir)
	if err := os.MkdirAll(filepath.Dir(logPath), 0o755); err != nil {
		return err
	}
	if err := sudo("-v"); err != nil {
		return err
	}
	tmp, err := writeTemp("selfship-*.plist", darwinPlist(exe, u.Username, u.HomeDir, logPath, args))
	if err != nil {
		return err
	}
	defer os.Remove(tmp)
	if err := sudo("cp", tmp, launchdPlist); err != nil {
		return err
	}
	if err := sudo("chown", "root:wheel", launchdPlist); err != nil {
		return err
	}
	if err := sudo("chmod", "644", launchdPlist); err != nil {
		return err
	}
	// A first install has nothing to unload. bootout prints "No such process"
	// in that case, which looks like a failure even though start continues.
	if launchdServiceLoaded() {
		fmt.Fprintln(os.Stderr, "Replacing the running Selfship service.")
		_ = sudo("launchctl", "bootout", "system/"+launchdLabel)
	}
	logOffset := logLen(logPath)
	if err := sudo("launchctl", "bootstrap", "system", launchdPlist); err != nil {
		return err
	}
	_ = sudo("launchctl", "enable", "system/"+launchdLabel)
	if err := writeServiceMode("launchd", logPath); err != nil {
		return err
	}
	if err := waitServices(args, logPath, logOffset); err != nil {
		return fmt.Errorf("did not become healthy: %w (see %s)", err, logPath)
	}
	announceStarted(logPath)
	return nil
}

func removeService() error {
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	mode, logPath := readServiceMode()
	if mode == "launchd" || fileExists(launchdPlist) {
		if err := sudo("-v"); err != nil {
			return err
		}
		if launchdServiceLoaded() {
			_ = sudo("launchctl", "bootout", "system/"+launchdLabel)
		}
		if err := sudo("rm", "-f", launchdPlist); err != nil {
			return err
		}
	}
	if logPath == "" {
		logPath = serviceLogPath("darwin", home)
	}
	_ = os.Remove(logPath)
	return nil
}

func launchdServiceLoaded() bool {
	return exec.Command("launchctl", "print", "system/"+launchdLabel).Run() == nil
}

func stopService() (bool, error) {
	mode, _ := readServiceMode()
	if mode != "launchd" {
		return false, nil
	}
	if !launchdServiceLoaded() {
		return false, nil
	}
	if err := sudo("launchctl", "bootout", "system/"+launchdLabel); err != nil {
		return false, nil
	}
	announceStopped()
	return true, nil
}

const legacyLaunchdLabel = "ai." + legacyName + ".daemon"
const legacyLaunchdPlist = "/Library/LaunchDaemons/" + legacyLaunchdLabel + ".plist"

// removeLegacyService removes the launchd job an Aptsy install registered,
// so it does not hold the listen ports. It does nothing when there is none.
func removeLegacyService() error {
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	if fileExists(legacyLaunchdPlist) {
		fmt.Fprintln(os.Stderr, "Removing the Aptsy boot service.")
		if err := sudo("-v"); err != nil {
			return err
		}
		if exec.Command("launchctl", "print", "system/"+legacyLaunchdLabel).Run() == nil {
			_ = sudo("launchctl", "bootout", "system/"+legacyLaunchdLabel)
		}
		if err := sudo("rm", "-f", legacyLaunchdPlist); err != nil {
			return err
		}
	}
	_ = os.Remove(filepath.Join(home, "Library", "Logs", legacyName+".log"))
	return nil
}

// restartService restarts a running launchd daemon so it runs the binary now
// installed. It returns false when no daemon is loaded.
func restartService() (bool, error) {
	mode, _ := readServiceMode()
	if mode != "launchd" || !launchdServiceLoaded() {
		return false, nil
	}
	return true, sudo("launchctl", "kickstart", "-k", "system/"+launchdLabel)
}
