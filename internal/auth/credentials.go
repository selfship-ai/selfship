// Package auth is the desktop login for aptsy.selfship.ai.
// The CLI uses Clerk's OAuth device grant. Access tokens last a day and are
// refreshed; refresh tokens do not expire. Capture does not stop when a token
// is expired or revoked.
package auth

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/selfship-ai/selfship/internal/apphome"

	"github.com/selfship-ai/selfship/internal/envname"
)

const (
	defaultIssuer = "https://clerk.selfship.ai"
	defaultAPI    = "https://aptsy.selfship.ai"
	// publishedCLIClientID is the public "Selfship CLI" OAuth client.
	// SELFSHIP_CLI_CLIENT_ID overrides it. The client secret is not in this repo.
	publishedCLIClientID = "swMWICAMv5e9OR3o"
)

// Endpoints are the Clerk and Selfship URLs the CLI talks to.
type Endpoints struct {
	Issuer   string
	API      string
	ClientID string
}

// FromEnv reads SELFSHIP_ISSUER, SELFSHIP_API_URL, and SELFSHIP_CLI_CLIENT_ID.
func FromEnv() Endpoints {
	return Endpoints{
		Issuer:   envname.Or("ISSUER", defaultIssuer),
		API:      envname.Or("API_URL", defaultAPI),
		ClientID: envname.Or("CLI_CLIENT_ID", publishedCLIClientID),
	}
}

// Credentials is ~/.selfship/credentials.json, shared by every Selfship
// product so one login covers them all. Tokens are never logged.
type Credentials struct {
	Issuer        string    `json:"issuer"`
	ClientID      string    `json:"client_id"`
	AccessToken   string    `json:"access_token,omitempty"`
	RefreshToken  string    `json:"refresh_token,omitempty"`
	ExpiresAt     time.Time `json:"expires_at,omitempty"`
	Sub           string    `json:"sub,omitempty"`
	Email         string    `json:"email,omitempty"`
	ObtainedAt    time.Time `json:"obtained_at,omitempty"`
	SignedOutAt   time.Time `json:"signed_out_at,omitempty"`
	SignedOut     string    `json:"signed_out_reason,omitempty"`
	AccountStatus string    `json:"account_status,omitempty"`
	CheckedAt     time.Time `json:"checked_at,omitempty"`
}

func (c Credentials) SignedIn() bool {
	return c.RefreshToken != "" && c.SignedOutAt.IsZero()
}

// Path is the credential file for a home directory.
func Path(home string) string {
	return apphome.InRoot(home, "credentials.json")
}

// Load reads the credential file. A missing file is ErrNotSignedIn.
func Load(home string) (Credentials, error) {
	b, err := os.ReadFile(Path(home))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return Credentials{}, ErrNotSignedIn
		}
		return Credentials{}, err
	}
	var c Credentials
	if err := json.Unmarshal(b, &c); err != nil {
		return Credentials{}, fmt.Errorf("credentials: %w", err)
	}
	return c, nil
}

// Save writes the credential file as mode 0600.
func Save(home string, c Credentials) error {
	dir := apphome.InRoot(home)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	b, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}
	b = append(b, '\n')
	target := Path(home)
	tmp := target + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, target)
}

// Delete removes the credential file. Missing is success.
func Delete(home string) error {
	err := os.Remove(Path(home))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

// ErrNotSignedIn is returned when no credential file exists.
var ErrNotSignedIn = errors.New("not signed in")

// loginRequired is set to "true" at link time for official release builds
// (.goreleaser.yaml). Builds from source leave it unset, so an account is
// optional there.
var loginRequired = "false"

// LoginRequired reports whether this build refuses init and start without a
// credential file.
func LoginRequired() bool { return loginRequired == "true" }

// RequireFile reports whether init and start may proceed in a build where
// login is required.
func RequireFile(home string) error {
	if _, err := os.Stat(Path(home)); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("%w. Create a free account at %s if you have not already, then run: selfship login", ErrNotSignedIn, defaultAPI)
		}
		return err
	}
	return nil
}

// CheckAccount is the account gate for init, start, and the boot service.
// Release builds return an error without a credential file. Source builds
// return a notice instead, or "" when a credential file exists.
func CheckAccount(home string) (notice string, err error) {
	if LoginRequired() {
		return "", RequireFile(home)
	}
	return SignedOutNotice(home), nil
}

// SignedOutNotice is the line init and start print when this machine has no
// credential file. An account is optional: capture, the local UI, and the
// local MCP server work without one. It returns "" when a credential file
// exists, even an expired or signed-out one.
func SignedOutNotice(home string) string {
	if _, err := os.Stat(Path(home)); err == nil || !errors.Is(err, os.ErrNotExist) {
		return ""
	}
	return fmt.Sprintf("Not signed in. Chats are captured and kept on this machine. Run selfship login to also use the hosted service at %s.", defaultAPI)
}

// Summary is safe to print. It does not include tokens.
func Summary(c Credentials) string {
	if c.SignedOutAt.IsZero() == false {
		reason := c.SignedOut
		if reason == "" {
			reason = "signed out"
		}
		if c.Email != "" {
			return fmt.Sprintf("account: signed out (%s) — was %s. Local capture continues. Run selfship login.", reason, c.Email)
		}
		return fmt.Sprintf("account: signed out (%s). Local capture continues. Run selfship login.", reason)
	}
	if c.Email == "" && c.AccessToken == "" {
		return "account: credential file is unreadable or empty"
	}
	switch c.AccountStatus {
	case "suspended":
		return fmt.Sprintf("account: %s is suspended. Local capture continues. Cloud features are off until the account is active.", c.Email)
	case "not_enrolled":
		return fmt.Sprintf("account: %s is not set up on Selfship yet. Run selfship login. Local capture continues.", c.Email)
	}
	until := ""
	if !c.ExpiresAt.IsZero() {
		until = " access token until " + c.ExpiresAt.UTC().Format(time.RFC3339)
	}
	return fmt.Sprintf("account: %s%s", c.Email, until)
}

// redact is used by tests to prove logs do not contain the token.
func redact(token string) string {
	if token == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(token))
	return fmt.Sprintf("sha256:%x", sum[:4])
}
