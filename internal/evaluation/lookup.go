package evaluation

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
)

// pathSource returns the PATH a login shell would use. The daemon's own PATH
// is the launchd default and does not include user install locations.
var pathSource = loginPATH

var (
	dirsOnce   sync.Once
	dirsCached []string
)

func userLookPath(file string) (string, error) {
	if strings.ContainsRune(file, os.PathSeparator) {
		return exec.LookPath(file)
	}
	for _, dir := range commandDirs() {
		candidate := filepath.Join(dir, file)
		if executable(candidate) {
			return candidate, nil
		}
	}
	return "", exec.ErrNotFound
}

func commandDirs() []string {
	dirsOnce.Do(func() {
		dirsCached = buildCommandDirs()
	})
	return dirsCached
}

func buildCommandDirs() []string {
	seen := map[string]struct{}{}
	var dirs []string
	add := func(list string) {
		for _, dir := range filepath.SplitList(list) {
			dir = strings.TrimSpace(dir)
			if dir == "" {
				continue
			}
			if _, ok := seen[dir]; ok {
				continue
			}
			seen[dir] = struct{}{}
			dirs = append(dirs, dir)
		}
	}
	add(pathSource())
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		add(filepath.Join(home, ".local", "bin"))
	}
	add("/opt/homebrew/bin")
	add("/usr/local/bin")
	add(pathHelper())
	add(os.Getenv("PATH"))
	return dirs
}

func commandEnviron(extra []string) []string {
	drop := droppedEnv(extra)
	env := make([]string, 0, len(os.Environ())+len(extra)+2)
	for _, item := range os.Environ() {
		key, _, ok := strings.Cut(item, "=")
		if ok && drop[key] {
			continue
		}
		env = append(env, item)
	}
	joined := strings.Join(commandDirs(), string(os.PathListSeparator))
	found := false
	for i, item := range env {
		if strings.HasPrefix(item, "PATH=") {
			env[i] = "PATH=" + joined
			found = true
			break
		}
	}
	if !found {
		env = append(env, "PATH="+joined)
	}
	// APTSY_EVALUATION keeps a hook bridge from before the rename from capturing this call.
	env = append(env, "SELFSHIP_EVALUATION=1", "APTSY_EVALUATION=1")
	return append(env, extra...)
}

// droppedEnv removes inherited copies of the credentials this call sets.
// Claude prefers ANTHROPIC_API_KEY over a setup token, so a token call also
// drops an inherited Console key. The reverse is true for a Console key.
func droppedEnv(extra []string) map[string]bool {
	drop := map[string]bool{}
	for _, item := range extra {
		key, _, ok := strings.Cut(item, "=")
		if !ok || key == "" {
			continue
		}
		drop[key] = true
		switch key {
		case "CLAUDE_CODE_OAUTH_TOKEN":
			drop["ANTHROPIC_API_KEY"] = true
		case "ANTHROPIC_API_KEY":
			drop["CLAUDE_CODE_OAUTH_TOKEN"] = true
		}
	}
	return drop
}

func loginPATH() string {
	shell := os.Getenv("SHELL")
	if shell == "" || !filepath.IsAbs(shell) {
		if runtime.GOOS == "windows" {
			return ""
		}
		shell = "/bin/zsh"
		if _, err := os.Stat(shell); err != nil {
			shell = "/bin/sh"
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, shell, "-lc", `printf 'SELFSHIP_PATH=%s\n' "$PATH"`)
	out, err := cmd.Output()
	if err != nil {
		return ""
	}
	for _, line := range strings.Split(string(out), "\n") {
		if rest, ok := strings.CutPrefix(strings.TrimSpace(line), "SELFSHIP_PATH="); ok {
			return rest
		}
	}
	return ""
}

func pathHelper() string {
	var dirs []string
	addFile := func(path string) {
		b, err := os.ReadFile(path)
		if err != nil {
			return
		}
		for _, line := range strings.Split(string(b), "\n") {
			line = strings.TrimSpace(line)
			if line == "" || strings.HasPrefix(line, "#") {
				continue
			}
			dirs = append(dirs, line)
		}
	}
	addFile("/etc/paths")
	entries, err := os.ReadDir("/etc/paths.d")
	if err != nil {
		return strings.Join(dirs, string(os.PathListSeparator))
	}
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		addFile(filepath.Join("/etc/paths.d", entry.Name()))
	}
	return strings.Join(dirs, string(os.PathListSeparator))
}

func executable(path string) bool {
	info, err := os.Stat(path)
	if err != nil || info.IsDir() {
		return false
	}
	if runtime.GOOS == "windows" {
		return true
	}
	return info.Mode()&0o111 != 0
}

func resetCommandDirsForTest() {
	dirsOnce = sync.Once{}
	dirsCached = nil
}
