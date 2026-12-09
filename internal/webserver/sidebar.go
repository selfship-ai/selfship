package webserver

import (
	"os"

	"github.com/selfship-ai/selfship/internal/auth"
	"github.com/selfship-ai/selfship/internal/version"
)

// SidebarMeta is shown in the local UI shell (account line and build version).
type SidebarMeta struct {
	Email       string
	NotSignedIn bool
	Version     string
}

// sidebarMeta reads ~/.selfship/sship-oss/credentials.json. Tokens are not exposed.
func sidebarMeta() SidebarMeta {
	meta := SidebarMeta{Version: version.Version}
	home, err := os.UserHomeDir()
	if err != nil {
		meta.NotSignedIn = true
		return meta
	}
	creds, err := auth.Load(home)
	if err != nil || !creds.SignedIn() {
		meta.NotSignedIn = true
		return meta
	}
	meta.Email = creds.Email
	return meta
}
