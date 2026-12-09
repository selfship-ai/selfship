package evaluation

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLookupFindsUserInstallDirWhenDaemonPathIsEmpty(t *testing.T) {
	home := t.TempDir()
	bin := filepath.Join(home, ".local", "bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	tool := filepath.Join(bin, "cursor-agent")
	if err := os.WriteFile(tool, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	claude := filepath.Join(bin, "claude")
	if err := os.WriteFile(claude, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	t.Setenv("PATH", "/usr/bin:/bin:/usr/sbin:/sbin")
	prev := pathSource
	pathSource = func() string { return "" }
	t.Cleanup(func() { pathSource = prev })
	resetCommandDirsForTest()
	t.Cleanup(resetCommandDirsForTest)

	got, err := userLookPath("cursor-agent")
	if err != nil || got != tool {
		t.Fatalf("cursor-agent = %q err %v", got, err)
	}
	got, err = userLookPath("claude")
	if err != nil || got != claude {
		t.Fatalf("claude = %q err %v", got, err)
	}
}

func TestLookupUsesLoginPath(t *testing.T) {
	dir := t.TempDir()
	tool := filepath.Join(dir, "opencode")
	if err := os.WriteFile(tool, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", "/usr/bin:/bin:/usr/sbin:/sbin")
	prev := pathSource
	pathSource = func() string { return dir }
	t.Cleanup(func() { pathSource = prev })
	resetCommandDirsForTest()
	t.Cleanup(resetCommandDirsForTest)

	got, err := userLookPath("opencode")
	if err != nil || got != tool {
		t.Fatalf("opencode = %q err %v", got, err)
	}
}

func TestDaemonPathFindsInstalledAgents(t *testing.T) {
	if os.Getenv("SELFSHIP_PATH_CHECK") == "" {
		t.Skip()
	}
	t.Setenv("PATH", "/usr/bin:/bin:/usr/sbin:/sbin")
	resetCommandDirsForTest()
	t.Cleanup(resetCommandDirsForTest)
	prev := lookPath
	lookPath = userLookPath
	t.Cleanup(func() { lookPath = prev })

	for _, agent := range Agents(nil) {
		t.Logf("%s callable=%v reason=%s", agent.ID, agent.Callable, agent.Reason)
	}
	for _, id := range []string{"cursor", "claude_code", "opencode"} {
		agent, ok := Find(id, nil)
		if !ok || !agent.Callable {
			t.Fatalf("%s is unavailable: %s", id, agent.Reason)
		}
	}
}
