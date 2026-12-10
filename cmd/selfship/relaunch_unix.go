//go:build !windows

package main

import (
	"os"
	"syscall"
)

// relaunch replaces this process with path. The process id stays the same,
// so launchd and systemd keep supervising the daemon without a restart.
func relaunch(path string) error {
	return syscall.Exec(path, os.Args, os.Environ())
}
