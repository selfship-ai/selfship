package apphome

import (
	"path/filepath"
	"testing"
)

func TestDirIsProductFolderUnderSelfship(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	if got, want := Dir("config.yml"), filepath.Join(home, ".selfship", "sship-oss", "config.yml"); got != want {
		t.Fatalf("Dir = %q, want %q", got, want)
	}
	if got, want := RootDir(), filepath.Join(home, ".selfship"); got != want {
		t.Fatalf("RootDir = %q, want %q", got, want)
	}
}
