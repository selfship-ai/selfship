package auth

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"time"
)

// EnsureSession reports an existing sign-in. An access token inside its
// lifetime is used as-is. An expired one is refreshed. A rejected refresh
// token returns ErrSignedOut so the caller can start a device grant.
// When the token endpoint cannot be reached, the stored session is returned
// so an install does not open a browser while offline.
func EnsureSession(ctx context.Context, home string, ep Endpoints) (Credentials, error) {
	current, err := Load(home)
	if err != nil {
		return Credentials{}, err
	}
	if !current.SignedIn() {
		if current.SignedOutAt.IsZero() {
			return current, ErrNotSignedIn
		}
		return current, ErrSignedOut
	}
	if current.AccessToken != "" && current.ExpiresAt.After(now().Add(time.Minute)) {
		return current, nil
	}
	updated, err := Refresh(ctx, home, ep)
	if err == nil {
		return updated, nil
	}
	if err == ErrSignedOut {
		return updated, err
	}
	return current, nil
}

// LoginOptions says how the device sign-in can reach the person.
type LoginOptions struct {
	// OpenBrowser opens the sign-in page. False is --no-browser: print the link and wait.
	OpenBrowser bool
	// Interactive is true when a person is at the terminal and can finish sign-in on
	// another device if no browser opens here.
	Interactive bool
}

// ErrNoBrowser means sign-in needs a browser or a person, and this run has neither.
var ErrNoBrowser = errors.New("no browser could be opened and no terminal is attached. Run selfship login in a terminal, or selfship login --no-browser to sign in from another device")

// Test seams.
var (
	browserAvailable = canOpenBrowser
	openBrowserURL   = openURL
)

// Login runs the device grant and writes the credential file only after
// aptsy.selfship.ai confirms the account. A first sign-in creates the Selfship user.
func Login(ctx context.Context, home string, ep Endpoints, opts LoginOptions) (Credentials, error) {
	if ep.ClientID == "" {
		return Credentials{}, fmt.Errorf("SELFSHIP_CLI_CLIENT_ID is not set")
	}
	// A script or service with no browser would otherwise wait out the device code
	// (about 10 minutes) for a sign-in nobody can do.
	if opts.OpenBrowser && !opts.Interactive && !browserAvailable() {
		return Credentials{}, ErrNoBrowser
	}
	client := &http.Client{Timeout: 30 * time.Second}
	meta, err := fetchMetadata(ctx, client, ep.Issuer)
	if err != nil {
		return Credentials{}, err
	}
	form := url.Values{}
	form.Set("client_id", ep.ClientID)
	form.Set("scope", "openid email profile offline_access")
	body, status, err := postForm(ctx, client, meta.DeviceAuthorizationEndpoint, form)
	if err != nil {
		return Credentials{}, err
	}
	if status != http.StatusOK {
		return Credentials{}, fmt.Errorf("device authorization: %s", strings.TrimSpace(string(body)))
	}
	var code deviceCode
	if err := json.Unmarshal(body, &code); err != nil {
		return Credentials{}, err
	}
	if code.Interval <= 0 {
		code.Interval = 5
	}
	loginURL := strings.TrimRight(ep.API, "/") + "/cli?user_code=" + url.QueryEscape(code.UserCode)
	fmt.Printf("Sign in at %s\nCode: %s\n", loginURL, code.UserCode)
	if code.VerificationURI != "" {
		fmt.Printf("Or open %s and enter the code.\n", code.VerificationURI)
	}
	if opts.OpenBrowser {
		opened := browserAvailable() && openBrowserURL(loginURL) == nil
		if !opened {
			if !opts.Interactive {
				return Credentials{}, ErrNoBrowser
			}
			fmt.Println("Could not open a browser here. Open the link above on any device to sign in.")
		}
	}
	wait := time.Duration(code.ExpiresIn) * time.Second
	if code.ExpiresIn <= 0 {
		wait = 10 * time.Minute
	}
	deadline := now().Add(wait)
	fmt.Printf("Waiting for sign-in (up to %d minutes). Press Ctrl+C to cancel.\n", int(wait.Round(time.Minute)/time.Minute))
	interval := time.Duration(code.Interval) * time.Second
	var tok tokenResponse
	for {
		if now().After(deadline) {
			return Credentials{}, fmt.Errorf("device code expired; run selfship login again")
		}
		select {
		case <-ctx.Done():
			return Credentials{}, ctx.Err()
		case <-time.After(interval):
		}
		poll := url.Values{}
		poll.Set("client_id", ep.ClientID)
		poll.Set("grant_type", "urn:ietf:params:oauth:grant-type:device_code")
		poll.Set("device_code", code.DeviceCode)
		body, _, err = postForm(ctx, client, meta.TokenEndpoint, poll)
		if err != nil {
			if interval < 30*time.Second {
				interval += 5 * time.Second
			}
			continue
		}
		switch tokenError(body) {
		case "":
			tok, err = parseToken(body)
			if err != nil || tok.AccessToken == "" {
				return Credentials{}, fmt.Errorf("token response was empty")
			}
		case "authorization_pending":
			continue
		case "slow_down":
			interval += 5 * time.Second
			continue
		case "access_denied":
			return Credentials{}, fmt.Errorf("sign-in was denied")
		case "expired_token":
			return Credentials{}, fmt.Errorf("device code expired; run selfship login again")
		default:
			if errCode := tokenError(body); errCode != "" {
				return Credentials{}, fmt.Errorf("sign-in failed: %s", errCode)
			}
			continue
		}
		break
	}
	me, err := fetchMe(ctx, client, ep.API, tok.AccessToken)
	if err != nil {
		return Credentials{}, err
	}
	creds := Credentials{
		Issuer:       ep.Issuer,
		ClientID:     ep.ClientID,
		AccessToken:  tok.AccessToken,
		RefreshToken: tok.RefreshToken,
		ExpiresAt:    now().Add(time.Duration(tok.ExpiresIn) * time.Second),
		Sub:          subjectOf(tok.AccessToken),
		Email:        me.Email,
		ObtainedAt:   now(),
	}
	if err := Save(home, creds); err != nil {
		return Credentials{}, err
	}
	return creds, nil
}

type meResponse struct {
	Email string `json:"email"`
	Error string `json:"error"`
	URL   string `json:"url"`
}

func fetchMe(ctx context.Context, client *http.Client, api, access string) (meResponse, error) {
	me, status, err := getMe(ctx, client, api, access, true)
	if err != nil {
		return meResponse{}, err
	}
	if status == http.StatusForbidden && me.Error == "not_enrolled" {
		// Servers enroll on first contact now; an older server may still answer this.
		url := me.URL
		if url == "" {
			url = strings.TrimRight(api, "/")
		}
		return meResponse{}, fmt.Errorf("this account is not set up on Selfship yet. Sign in at %s, then run selfship login again", url)
	}
	if status == http.StatusForbidden && me.Error == "suspended" {
		return meResponse{}, fmt.Errorf("this Selfship account is suspended")
	}
	if status != http.StatusOK {
		if me.Error == "" {
			me.Error = http.StatusText(status)
		}
		return meResponse{}, fmt.Errorf("account check failed: %s", me.Error)
	}
	return me, nil
}

// Refresh exchanges the refresh token. invalid_grant marks the file signed out
// and returns ErrSignedOut. A network error leaves the file unchanged.
func Refresh(ctx context.Context, home string, ep Endpoints) (Credentials, error) {
	current, err := Load(home)
	if err != nil {
		return Credentials{}, err
	}
	if current.RefreshToken == "" {
		return current, ErrSignedOut
	}
	client := &http.Client{Timeout: 30 * time.Second}
	meta, err := fetchMetadata(ctx, client, firstNonEmpty(current.Issuer, ep.Issuer))
	if err != nil {
		return current, err
	}
	form := url.Values{}
	form.Set("client_id", firstNonEmpty(current.ClientID, ep.ClientID))
	form.Set("grant_type", "refresh_token")
	form.Set("refresh_token", current.RefreshToken)
	body, _, err := postForm(ctx, client, meta.TokenEndpoint, form)
	if err != nil {
		return current, err
	}
	if code := tokenError(body); code == "invalid_grant" {
		current.AccessToken = ""
		current.RefreshToken = ""
		current.SignedOutAt = now()
		current.SignedOut = "invalid_grant"
		if saveErr := Save(home, current); saveErr != nil {
			return current, saveErr
		}
		return current, ErrSignedOut
	}
	tok, err := parseToken(body)
	if err != nil || tok.AccessToken == "" {
		return current, fmt.Errorf("refresh failed")
	}
	current.AccessToken = tok.AccessToken
	if tok.RefreshToken != "" {
		current.RefreshToken = tok.RefreshToken
	}
	if tok.ExpiresIn > 0 {
		current.ExpiresAt = now().Add(time.Duration(tok.ExpiresIn) * time.Second)
	}
	current.SignedOutAt = time.Time{}
	current.SignedOut = ""
	if err := Save(home, current); err != nil {
		return current, err
	}
	return current, nil
}

// SyncAccount calls GET /api/v1/me and records suspension or missing enrollment.
// Tokens stay in the file. A rejected refresh token is handled by Refresh.
func SyncAccount(ctx context.Context, home string, ep Endpoints) (Credentials, error) {
	current, err := Load(home)
	if err != nil {
		return Credentials{}, err
	}
	if current.AccessToken == "" {
		return current, ErrSignedOut
	}
	client := &http.Client{Timeout: 30 * time.Second}
	me, status, err := getMe(ctx, client, firstNonEmpty(ep.API, defaultAPI), current.AccessToken, false)
	if err != nil {
		return current, err
	}
	current.CheckedAt = now()
	switch status {
	case http.StatusOK:
		current.AccountStatus = "active"
		if me.Email != "" {
			current.Email = me.Email
		}
	case http.StatusForbidden:
		if me.Error == "suspended" || me.Error == "not_enrolled" {
			current.AccountStatus = me.Error
			break
		}
		return current, fmt.Errorf("account check failed: %s", me.Error)
	default:
		if me.Error == "" {
			me.Error = http.StatusText(status)
		}
		return current, fmt.Errorf("account check failed: %s", me.Error)
	}
	if err := Save(home, current); err != nil {
		return current, err
	}
	return current, nil
}

// getMe asks for the account. enroll is set only by an interactive sign-in, so a
// background check never recreates an account whose Selfship data was deleted.
func getMe(ctx context.Context, client *http.Client, api, access string, enroll bool) (meResponse, int, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(api, "/")+"/api/v1/me", nil)
	if err != nil {
		return meResponse{}, 0, err
	}
	req.Header.Set("Authorization", "Bearer "+access)
	if enroll {
		req.Header.Set("X-Aptsy-Enroll", "1")
	}
	if host, err := os.Hostname(); err == nil {
		req.Header.Set("X-Aptsy-Hostname", host)
	}
	resp, err := client.Do(req)
	if err != nil {
		return meResponse{}, 0, err
	}
	defer resp.Body.Close()
	var me meResponse
	if err := json.NewDecoder(resp.Body).Decode(&me); err != nil {
		return meResponse{}, resp.StatusCode, err
	}
	return me, resp.StatusCode, nil
}

// ErrSignedOut means the refresh token was rejected.
var ErrSignedOut = fmt.Errorf("signed out")

// Revoke tells Clerk to drop the refresh token, then deletes the local file.
func Revoke(ctx context.Context, home string, ep Endpoints) error {
	current, err := Load(home)
	if err != nil {
		if err == ErrNotSignedIn {
			return nil
		}
		return err
	}
	if current.RefreshToken != "" || current.AccessToken != "" {
		client := &http.Client{Timeout: 15 * time.Second}
		issuer := firstNonEmpty(current.Issuer, ep.Issuer)
		meta, metaErr := fetchMetadata(ctx, client, issuer)
		if metaErr == nil && meta.RevocationEndpoint != "" {
			form := url.Values{}
			form.Set("client_id", firstNonEmpty(current.ClientID, ep.ClientID))
			token := current.RefreshToken
			hint := "refresh_token"
			if token == "" {
				token = current.AccessToken
				hint = "access_token"
			}
			form.Set("token", token)
			form.Set("token_type_hint", hint)
			_, _, _ = postForm(ctx, client, meta.RevocationEndpoint, form)
		}
	}
	return Delete(home)
}

func subjectOf(access string) string {
	parts := strings.Split(access, ".")
	if len(parts) < 2 {
		return ""
	}
	raw, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return ""
	}
	var claims struct {
		Sub string `json:"sub"`
	}
	if json.Unmarshal(raw, &claims) != nil {
		return ""
	}
	return claims.Sub
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if v != "" {
			return v
		}
	}
	return ""
}

// canOpenBrowser reports whether this session can show a browser to the person at it.
func canOpenBrowser() bool {
	if os.Getenv("SSH_CONNECTION") != "" || os.Getenv("SSH_TTY") != "" {
		return false
	}
	switch runtime.GOOS {
	case "darwin", "windows":
		return true
	default:
		if os.Getenv("DISPLAY") == "" && os.Getenv("WAYLAND_DISPLAY") == "" {
			return false
		}
		_, err := exec.LookPath("xdg-open")
		return err == nil
	}
}

func openURL(raw string) error {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		cmd = exec.Command("open", raw)
	case "windows":
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", raw)
	default:
		cmd = exec.Command("xdg-open", raw)
	}
	return cmd.Start()
}
