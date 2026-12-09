//go:build darwin

package evaluation

import (
	"context"
	"os/exec"
)

// commandInUserSession runs cmd as a child of this process.
// The daemon does not call launchctl asuser. Joining the GUI audit session
// requires root, and the LaunchDaemon runs as the user, so that call fails
// with "Could not switch to audit session … Operation not permitted" before
// the agent starts. Cursor and Claude instead receive a key Selfship stores,
// which the child can use from the daemon's own session.
func commandInUserSession(_ context.Context, cmd *exec.Cmd) *exec.Cmd {
	return cmd
}

func userSessionCommand(context.Context, string, []string) (*exec.Cmd, bool) {
	return nil, false
}
