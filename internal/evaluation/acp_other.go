//go:build !unix

package evaluation

import "os/exec"

func isolateProcess(cmd *exec.Cmd) {}

func stopProcess(cmd *exec.Cmd) {
	if cmd == nil || cmd.Process == nil {
		return
	}
	_ = cmd.Process.Kill()
	_, _ = cmd.Process.Wait()
}
