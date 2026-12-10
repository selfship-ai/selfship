package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestReadLogSinceIgnoresEarlierBytes(t *testing.T) {
	dir := t.TempDir()
	path := dir + "/selfship.log"
	earlier := []byte("time=2026-09-30T10:00:00.000+05:30 level=ERROR msg=\"selfship exited with error\" error=\"database is locked (5) (SQLITE_BUSY)\"\n")
	if err := os.WriteFile(path, earlier, 0o644); err != nil {
		t.Fatal(err)
	}
	offset := logLen(path)
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString("time=2026-09-30T13:54:12.979+05:30 level=INFO msg=\"starting selfship\"\n"); err != nil {
		t.Fatal(err)
	}
	f.Close()
	if got := startupFailure(readLogSince(path, offset)); got != "" {
		t.Fatalf("new log = %q", got)
	}
	if got := startupFailure(readLogSince(path, 0)); !strings.Contains(got, "locked") {
		t.Fatalf("full log = %q", got)
	}
}

func TestStartupFailure(t *testing.T) {
	old := "time=2026-09-30T10:00:00.000+05:30 level=ERROR msg=\"selfship exited with error\" error=\"database is locked (5) (SQLITE_BUSY)\"\n"
	if got := startupFailure(old); !strings.Contains(got, "locked by another process") {
		t.Fatalf("locked = %q", got)
	}
	if got := startupFailure("time=2026-09-30T10:00:00.000+05:30 level=INFO msg=\"starting selfship\"\n"); got != "" {
		t.Fatalf("info = %q", got)
	}
	chunk := "time=2026-09-30T13:54:44.255+05:30 level=ERROR msg=\"selfship exited with error\" error=\"open storage: storage: ping: database disk image is malformed\"\n"
	if got := startupFailure(chunk); got != "the database is corrupt." {
		t.Fatalf("corrupt = %q", got)
	}
	full := "time=2026-09-30T13:54:44.255+05:30 level=ERROR msg=\"selfship exited with error\" error=\"open storage: storage: ping: database or disk is full\"\n"
	if got := startupFailure(full); got != "the disk is full, so the database could not be opened." {
		t.Fatalf("full = %q", got)
	}
	busy := "time=2026-09-30T13:54:44.255+05:30 level=ERROR msg=\"selfship exited with error\" error=\"listen tcp 127.0.0.1:45117: bind: address already in use\"\n"
	if got := startupFailure(busy); got != "the listen address is already in use." {
		t.Fatalf("bind = %q", got)
	}
	other := "time=2026-09-30T13:54:44.255+05:30 level=ERROR msg=\"selfship exited with error\" error=\"open storage: storage: apply migration 9 (example): no such table\"\n"
	if got := startupFailure(other); got != "open storage: storage: apply migration 9 (example): no such table" {
		t.Fatalf("migration = %q", got)
	}
}

func TestServiceLogPaths(t *testing.T) {
	if got := serviceLogPath("darwin", "/Users/me"); got != "/Users/me/Library/Logs/selfship.log" {
		t.Fatal(got)
	}
	if got := serviceLogPath("linux", "/home/me"); got != "/var/log/selfship/selfship.log" {
		t.Fatal(got)
	}
	if got := userStateLogPath("/home/me"); got != "/home/me/.local/state/selfship/selfship.log" {
		t.Fatal(got)
	}
}

func TestLinuxUnitStartsAtBoot(t *testing.T) {
	unit := linuxUnit("/usr/local/bin/selfship", "ada", "/home/ada", []string{"-data-dir", "/tmp/x"})
	for _, want := range []string{
		"WantedBy=multi-user.target",
		"User=ada",
		"SELFSHIP_SERVICE=1",
		"/usr/local/bin/selfship run -data-dir /tmp/x",
	} {
		if !strings.Contains(unit, want) {
			t.Fatalf("missing %q\n%s", want, unit)
		}
	}
	if strings.Contains(unit, "foreground") {
		t.Fatal(unit)
	}
}

func TestBinaryPathsIncludesInstallLocations(t *testing.T) {
	got := binaryPaths("/Users/me", "/usr/local/bin/selfship")
	want := []string{
		"/usr/local/bin/selfship",
		"/Users/me/.local/bin/selfship",
		// The command was called aptsy before the rename.
		"/usr/local/bin/aptsy",
		"/Users/me/.local/bin/aptsy",
		"/usr/local/bin/selfship",
		// Updates keep the replaced binary beside it.
		"/usr/local/bin/selfship.prev",
		"/usr/local/bin/selfship.new",
		"/usr/local/bin/selfship.old",
	}
	if len(got) != len(want) {
		t.Fatal(got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("got %q want %q", got[i], want[i])
		}
	}
}
func TestDarwinPlistStartsAtBoot(t *testing.T) {
	plist := darwinPlist("/usr/local/bin/selfship", "ada", "/Users/ada", "/Users/ada/Library/Logs/selfship.log", nil)
	for _, want := range []string{
		"<key>RunAtLoad</key>",
		"<true/>",
		"<string>run</string>",
		"/Users/ada/Library/Logs/selfship.log",
		"SELFSHIP_SERVICE",
		"<key>UserName</key>",
	} {
		if !strings.Contains(plist, want) {
			t.Fatalf("missing %q\n%s", want, plist)
		}
	}
}

func TestRemoveSharedRootIfUnused(t *testing.T) {
	root := filepath.Join(t.TempDir(), ".selfship")
	if err := os.MkdirAll(filepath.Join(root, "other-product"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "credentials.json"), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	removeSharedRootIfUnused(root)
	if _, err := os.Stat(filepath.Join(root, "credentials.json")); err != nil {
		t.Fatalf("login removed while another product is installed: %v", err)
	}
	if err := os.Remove(filepath.Join(root, "other-product")); err != nil {
		t.Fatal(err)
	}
	removeSharedRootIfUnused(root)
	if _, err := os.Stat(root); !os.IsNotExist(err) {
		t.Fatalf("~/.selfship should be removed: %v", err)
	}
}
