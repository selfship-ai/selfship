//go:build windows

package main

import (
	"fmt"
	"os"
	"os/exec"
	"strings"
	"syscall"
)

// PROCESS_QUERY_LIMITED_INFORMATION. Signal(0) is not implemented on Windows,
// so a liveness check has to open the process.
const processQueryLimitedInformation = 0x1000

func processAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	h, err := syscall.OpenProcess(processQueryLimitedInformation, false, uint32(pid))
	if err == nil {
		syscall.CloseHandle(h)
		return true
	}
	return err == syscall.ERROR_ACCESS_DENIED
}

func stopProcess(proc *os.Process) error {
	return proc.Kill()
}

// deleteAfterExit removes the running selfship.exe after this process exits.
// Windows refuses to delete the executable of a live process.
func deleteAfterExit(path string) error {
	quoted := strings.ReplaceAll(path, `"`, "")
	script := fmt.Sprintf(`ping -n 3 127.0.0.1 >nul & del /f /q "%s"`, quoted)
	cmd := exec.Command("cmd.exe", "/d", "/c", script)
	cmd.SysProcAttr = &syscall.SysProcAttr{
		CreationFlags: 0x08000000 | 0x00000200, // CREATE_NO_WINDOW | CREATE_NEW_PROCESS_GROUP
	}
	return cmd.Start()
}
