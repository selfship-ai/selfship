//go:build windows

package main

import (
	"os"
	"os/exec"
	"syscall"
)

// relaunch starts path as a new detached daemon. The caller exits after it.
func relaunch(path string) error {
	cmd := exec.Command(path, os.Args[1:]...)
	cmd.Env = os.Environ()
	cmd.SysProcAttr = &syscall.SysProcAttr{
		CreationFlags: syscall.CREATE_NEW_PROCESS_GROUP | 0x00000008, // DETACHED_PROCESS
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	return cmd.Process.Release()
}
