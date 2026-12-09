package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	initpkg "github.com/selfship-ai/selfship/internal/init"
)

func pidPath() string {
	return filepath.Join(initpkg.AptsyHome(), "aptsy.pid")
}

func acquirePID() error {
	path := pidPath()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	pid := os.Getpid()
	for attempt := 0; attempt < 2; attempt++ {
		f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
		if err == nil {
			_, werr := fmt.Fprintf(f, "%d\n", pid)
			cerr := f.Close()
			if werr != nil {
				return werr
			}
			return cerr
		}
		if !os.IsExist(err) {
			return err
		}
		existing, rerr := readPID()
		if rerr == nil && existing == pid {
			return nil
		}
		if rerr != nil || !processAlive(existing) {
			_ = os.Remove(path)
			continue
		}
		return fmt.Errorf("aptsy is already running (pid %d). Stop it with: aptsy stop", existing)
	}
	return fmt.Errorf("could not write %s", path)
}

func releasePID() {
	path := pidPath()
	existing, err := readPID()
	if err != nil || existing != os.Getpid() {
		return
	}
	_ = os.Remove(path)
}

func readPID() (int, error) {
	b, err := os.ReadFile(pidPath())
	if err != nil {
		return 0, err
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(b)))
	if err != nil || pid <= 0 {
		return 0, fmt.Errorf("pid file is not a process id")
	}
	return pid, nil
}

func runStop() int {
	if err := stopBackground(); err != nil {
		fmt.Fprintf(os.Stderr, "aptsy: %v\n", err)
		return 1
	}
	return 0
}

func stopRecordedProcess() error {
	pid, err := readPID()
	if err != nil {
		return err
	}
	if !processAlive(pid) {
		_ = os.Remove(pidPath())
		return os.ErrNotExist
	}
	proc, err := os.FindProcess(pid)
	if err != nil {
		return err
	}
	if err := stopProcess(proc); err != nil {
		return fmt.Errorf("could not signal pid %d: %w", pid, err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if !processAlive(pid) {
			_ = os.Remove(pidPath())
			return nil
		}
		time.Sleep(100 * time.Millisecond)
	}
	_ = proc.Kill()
	time.Sleep(200 * time.Millisecond)
	_ = os.Remove(pidPath())
	return nil
}
