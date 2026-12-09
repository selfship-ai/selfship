//go:build !darwin

package evaluation

import (
	"context"
	"os/exec"
)

func commandInUserSession(_ context.Context, cmd *exec.Cmd) *exec.Cmd {
	return cmd
}

func userSessionCommand(context.Context, string, []string) (*exec.Cmd, bool) {
	return nil, false
}
