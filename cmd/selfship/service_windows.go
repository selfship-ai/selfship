//go:build windows

package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
)

func startBackground(args []string) error {
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	exe, err := executablePath()
	if err != nil {
		return err
	}
	logPath := serviceLogPath("windows", home)
	if err := os.MkdirAll(filepath.Dir(logPath), 0o755); err != nil {
		return err
	}
	logFile, err := os.OpenFile(logPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	cmd := exec.Command(exe, append([]string{"run"}, args...)...)
	cmd.Env = append(os.Environ(), serviceEnv+"=1")
	cmd.Stdout = logFile
	cmd.Stderr = logFile
	cmd.SysProcAttr = &syscall.SysProcAttr{
		CreationFlags: syscall.CREATE_NEW_PROCESS_GROUP | 0x00000008, // DETACHED_PROCESS
	}
	if err := writeServiceMode("process", logPath); err != nil {
		logFile.Close()
		return err
	}
	logOffset := logLen(logPath)
	if err := cmd.Start(); err != nil {
		logFile.Close()
		return err
	}
	logFile.Close()
	if err := waitServices(args, logPath, logOffset); err != nil {
		return fmt.Errorf("did not become healthy: %w (see %s)", err, logPath)
	}
	fmt.Printf("selfship started in the background.\nlog: %s\nRun selfship start again after you sign in.\n", logPath)
	return nil
}

func removeService() error {
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	_, logPath := readServiceMode()
	if logPath == "" {
		logPath = serviceLogPath("windows", home)
	}
	if logPath != "" {
		_ = os.RemoveAll(filepath.Dir(logPath))
	}
	return nil
}

func stopService() (bool, error) {
	return false, nil
}

// removeLegacyService deletes the log folder an Aptsy install left. Windows had
// no boot service; a running Aptsy daemon is stopped through its pid file,
// which the migration renamed.
func removeLegacyService() error {
	base := os.Getenv("LOCALAPPDATA")
	if base == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return err
		}
		base = filepath.Join(home, "AppData", "Local")
	}
	return os.RemoveAll(filepath.Join(base, legacyName))
}

// restartService stops a running daemon and starts the binary now installed.
// It returns false when no daemon is running.
func restartService() (bool, error) {
	pid, err := readPID()
	if err != nil || !processAlive(pid) {
		return false, nil
	}
	if err := stopRecordedProcess(); err != nil {
		return true, err
	}
	return true, startBackground(nil)
}
