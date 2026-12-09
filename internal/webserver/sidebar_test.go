package webserver

import (
	"testing"
	"time"

	"github.com/selfship-ai/selfship/internal/auth"
)

func TestSidebarMetaSignedIn(t *testing.T) {
	home := t.TempDir()
	if err := auth.Save(home, auth.Credentials{
		RefreshToken: "refresh",
		Email:        "dev@example.com",
		ExpiresAt:    time.Now().Add(time.Hour),
	}); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)

	meta := sidebarMeta()
	if meta.NotSignedIn {
		t.Fatal("expected signed in")
	}
	if meta.Email != "dev@example.com" {
		t.Fatalf("email = %q", meta.Email)
	}
	if meta.Version == "" {
		t.Fatal("expected version")
	}
}

func TestSidebarMetaNotSignedIn(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)

	meta := sidebarMeta()
	if !meta.NotSignedIn {
		t.Fatal("expected not signed in")
	}
	if meta.Email != "" {
		t.Fatalf("email = %q", meta.Email)
	}
}
