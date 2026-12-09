package auth

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"
)

func TestLoginNotEnrolledLeavesNoFile(t *testing.T) {
	home := t.TempDir()
	var posts int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "oauth-authorization-server"):
			_ = json.NewEncoder(w).Encode(Metadata{
				DeviceAuthorizationEndpoint: "http://" + r.Host + "/device",
				TokenEndpoint:               "http://" + r.Host + "/token",
				RevocationEndpoint:          "http://" + r.Host + "/revoke",
			})
		case r.URL.Path == "/device":
			_ = json.NewEncoder(w).Encode(deviceCode{DeviceCode: "dev", UserCode: "ABCD-EFGH", ExpiresIn: 600, Interval: 1})
		case r.URL.Path == "/token":
			posts++
			if posts == 1 {
				_ = json.NewEncoder(w).Encode(map[string]string{"error": "authorization_pending"})
				return
			}
			_ = json.NewEncoder(w).Encode(tokenResponse{AccessToken: "header.e30.sig", RefreshToken: "refresh-secret", ExpiresIn: 3600})
		case r.URL.Path == "/api/v1/me":
			w.WriteHeader(http.StatusForbidden)
			_ = json.NewEncoder(w).Encode(meResponse{Error: "not_enrolled"})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	ep := Endpoints{Issuer: srv.URL, API: srv.URL, ClientID: "client"}
	_, err := Login(context.Background(), home, ep, LoginOptions{})
	if err == nil || !strings.Contains(err.Error(), "not set up on Selfship") {
		t.Fatalf("login error = %v", err)
	}
	if _, statErr := os.Stat(Path(home)); !os.IsNotExist(statErr) {
		t.Fatal("credential file was written for a user who is not enrolled")
	}
}

func TestRefreshInvalidGrantKeepsFileAndCapture(t *testing.T) {
	home := t.TempDir()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "oauth-authorization-server") {
			_ = json.NewEncoder(w).Encode(Metadata{TokenEndpoint: "http://" + r.Host + "/token", DeviceAuthorizationEndpoint: "http://" + r.Host + "/device"})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]string{"error": "invalid_grant"})
	}))
	defer srv.Close()
	if err := Save(home, Credentials{
		Issuer: srv.URL, ClientID: "client",
		AccessToken: "access-secret", RefreshToken: "refresh-secret",
		Email: "a@b.c", ExpiresAt: time.Now().Add(-time.Hour),
	}); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(Path(home))
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("mode = %o", info.Mode().Perm())
	}
	_, err = Refresh(context.Background(), home, Endpoints{Issuer: srv.URL, API: srv.URL, ClientID: "client"})
	if err != ErrSignedOut {
		t.Fatalf("refresh = %v", err)
	}
	got, err := Load(home)
	if err != nil {
		t.Fatal(err)
	}
	if got.RefreshToken != "" || got.SignedOutAt.IsZero() {
		t.Fatalf("signed-out file = %+v", got)
	}
	if err := RequireFile(home); err != nil {
		t.Fatalf("capture gate rejected a signed-out file: %v", err)
	}
	if strings.Contains(Summary(got), "refresh-secret") || strings.Contains(Summary(got), "access-secret") {
		t.Fatal("summary leaked a token")
	}
}

func TestRefreshNetworkErrorLeavesTokens(t *testing.T) {
	home := t.TempDir()
	original := Credentials{ClientID: "client", AccessToken: "access-secret", RefreshToken: "refresh-secret", Email: "a@b.c", ExpiresAt: time.Now().Add(time.Hour)}
	if err := Save(home, original); err != nil {
		t.Fatal(err)
	}
	_, err := Refresh(context.Background(), home, Endpoints{Issuer: "http://127.0.0.1:1", ClientID: "client"})
	if err == nil {
		t.Fatal("expected a network error")
	}
	got, err := Load(home)
	if err != nil {
		t.Fatal(err)
	}
	if got.RefreshToken != "refresh-secret" || got.AccessToken != "access-secret" {
		t.Fatalf("tokens changed on network error: %+v", got)
	}
}

func TestSyncAccountSuspendedKeepsTokens(t *testing.T) {
	home := t.TempDir()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusForbidden)
		_ = json.NewEncoder(w).Encode(meResponse{Error: "suspended"})
	}))
	defer srv.Close()
	if err := Save(home, Credentials{
		Issuer: srv.URL, ClientID: "client", Email: "a@b.c",
		AccessToken: "access-secret", RefreshToken: "refresh-secret",
		ExpiresAt: time.Now().Add(time.Hour),
	}); err != nil {
		t.Fatal(err)
	}
	got, err := SyncAccount(context.Background(), home, Endpoints{API: srv.URL, ClientID: "client"})
	if err != nil {
		t.Fatal(err)
	}
	if got.RefreshToken != "refresh-secret" || got.AccountStatus != "suspended" {
		t.Fatalf("file = %+v", got)
	}
	if !strings.Contains(Summary(got), "suspended") || strings.Contains(Summary(got), "access-secret") {
		t.Fatalf("summary = %s", Summary(got))
	}
}

func TestRequireFileExpiredStillAllowsCapture(t *testing.T) {
	home := t.TempDir()
	if err := Save(home, Credentials{
		AccessToken: "access-secret", RefreshToken: "",
		SignedOutAt: time.Now(), SignedOut: "invalid_grant", Email: "a@b.c",
	}); err != nil {
		t.Fatal(err)
	}
	if err := RequireFile(home); err != nil {
		t.Fatal(err)
	}
}

func TestRequireFileMissing(t *testing.T) {
	err := RequireFile(t.TempDir())
	if err == nil || !strings.Contains(err.Error(), "selfship login") {
		t.Fatalf("err = %v", err)
	}
}

func TestEnsureSessionKeepsUnexpiredToken(t *testing.T) {
	home := t.TempDir()
	want := Credentials{
		Email: "a@b.c", AccessToken: "access-secret", RefreshToken: "refresh-secret",
		ExpiresAt: time.Now().Add(2 * time.Hour),
	}
	if err := Save(home, want); err != nil {
		t.Fatal(err)
	}
	got, err := EnsureSession(context.Background(), home, Endpoints{Issuer: "http://127.0.0.1:1", ClientID: "client"})
	if err != nil {
		t.Fatal(err)
	}
	if got.AccessToken != "access-secret" || got.Email != "a@b.c" {
		t.Fatalf("session = %+v", got)
	}
}

func TestEnsureSessionRefreshesExpiredToken(t *testing.T) {
	home := t.TempDir()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "well-known") {
			_ = json.NewEncoder(w).Encode(Metadata{
				DeviceAuthorizationEndpoint: "http://" + r.Host + "/device",
				TokenEndpoint:               "http://" + r.Host + "/token",
			})
			return
		}
		_ = json.NewEncoder(w).Encode(tokenResponse{AccessToken: "new-access", RefreshToken: "new-refresh", ExpiresIn: 3600})
	}))
	defer srv.Close()
	if err := Save(home, Credentials{
		Issuer: srv.URL, ClientID: "client", Email: "a@b.c",
		AccessToken: "old-access", RefreshToken: "refresh-secret",
		ExpiresAt: time.Now().Add(-time.Hour),
	}); err != nil {
		t.Fatal(err)
	}
	got, err := EnsureSession(context.Background(), home, Endpoints{Issuer: srv.URL, ClientID: "client"})
	if err != nil {
		t.Fatal(err)
	}
	if got.AccessToken != "new-access" || got.RefreshToken != "new-refresh" {
		t.Fatalf("session = %+v", got)
	}
}

func TestEnsureSessionRejectedRefreshNeedsLogin(t *testing.T) {
	home := t.TempDir()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "well-known") {
			_ = json.NewEncoder(w).Encode(Metadata{
				DeviceAuthorizationEndpoint: "http://" + r.Host + "/device",
				TokenEndpoint:               "http://" + r.Host + "/token",
			})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]string{"error": "invalid_grant"})
	}))
	defer srv.Close()
	if err := Save(home, Credentials{
		Issuer: srv.URL, ClientID: "client", Email: "a@b.c",
		AccessToken: "old-access", RefreshToken: "refresh-secret",
		ExpiresAt: time.Now().Add(-time.Hour),
	}); err != nil {
		t.Fatal(err)
	}
	_, err := EnsureSession(context.Background(), home, Endpoints{Issuer: srv.URL, ClientID: "client"})
	if err != ErrSignedOut {
		t.Fatalf("err = %v", err)
	}
}

func TestEnsureSessionOfflineKeepsExpiredSession(t *testing.T) {
	home := t.TempDir()
	if err := Save(home, Credentials{
		Email: "a@b.c", AccessToken: "access-secret", RefreshToken: "refresh-secret",
		ExpiresAt: time.Now().Add(-time.Hour), Issuer: "http://127.0.0.1:1", ClientID: "client",
	}); err != nil {
		t.Fatal(err)
	}
	got, err := EnsureSession(context.Background(), home, Endpoints{Issuer: "http://127.0.0.1:1", ClientID: "client"})
	if err != nil {
		t.Fatal(err)
	}
	if got.RefreshToken != "refresh-secret" {
		t.Fatalf("session = %+v", got)
	}
}

func TestEnsureSessionMissingOrSignedOut(t *testing.T) {
	home := t.TempDir()
	if _, err := EnsureSession(context.Background(), home, Endpoints{}); err != ErrNotSignedIn {
		t.Fatalf("missing = %v", err)
	}
	if err := Save(home, Credentials{Email: "a@b.c", SignedOutAt: time.Now(), SignedOut: "invalid_grant"}); err != nil {
		t.Fatal(err)
	}
	if _, err := EnsureSession(context.Background(), home, Endpoints{}); err != ErrSignedOut {
		t.Fatalf("signed out = %v", err)
	}
}

func TestDeviceDeniedAndSlowDown(t *testing.T) {
	home := t.TempDir()
	var n int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "well-known") {
			_ = json.NewEncoder(w).Encode(Metadata{DeviceAuthorizationEndpoint: "http://" + r.Host + "/device", TokenEndpoint: "http://" + r.Host + "/token"})
			return
		}
		if r.URL.Path == "/device" {
			_ = json.NewEncoder(w).Encode(deviceCode{DeviceCode: "dev", UserCode: "AAAA-BBBB", ExpiresIn: 30, Interval: 1})
			return
		}
		n++
		switch n {
		case 1:
			_ = json.NewEncoder(w).Encode(map[string]string{"error": "slow_down"})
		default:
			_ = json.NewEncoder(w).Encode(map[string]string{"error": "access_denied"})
		}
	}))
	defer srv.Close()
	_, err := Login(context.Background(), home, Endpoints{Issuer: srv.URL, API: srv.URL, ClientID: "client"}, LoginOptions{})
	if err == nil || !strings.Contains(err.Error(), "denied") {
		t.Fatalf("err = %v", err)
	}
}

func TestCheckAccountSourceBuildAllowsNoLogin(t *testing.T) {
	old := loginRequired
	t.Cleanup(func() { loginRequired = old })
	loginRequired = "false"
	notice, err := CheckAccount(t.TempDir())
	if err != nil {
		t.Fatalf("source build refused without login: %v", err)
	}
	if !strings.Contains(notice, "selfship login") {
		t.Fatalf("notice = %q", notice)
	}
}

func TestCheckAccountReleaseBuildRequiresLogin(t *testing.T) {
	old := loginRequired
	t.Cleanup(func() { loginRequired = old })
	loginRequired = "true"
	if _, err := CheckAccount(t.TempDir()); err == nil || !strings.Contains(err.Error(), "selfship login") {
		t.Fatalf("err = %v", err)
	}
	home := t.TempDir()
	if err := Save(home, Credentials{Email: "a@b.c", AccessToken: "access-secret"}); err != nil {
		t.Fatal(err)
	}
	if notice, err := CheckAccount(home); err != nil || notice != "" {
		t.Fatalf("signed in: notice = %q, err = %v", notice, err)
	}
}

func TestSignedOutNoticeQuietWithAnyCredentialFile(t *testing.T) {
	home := t.TempDir()
	if err := Save(home, Credentials{
		AccessToken: "access-secret",
		SignedOutAt: time.Now(), SignedOut: "invalid_grant", Email: "a@b.c",
	}); err != nil {
		t.Fatal(err)
	}
	if got := SignedOutNotice(home); got != "" {
		t.Fatalf("notice = %q, want none", got)
	}
}
