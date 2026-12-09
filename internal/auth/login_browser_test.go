package auth

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

// deviceServer answers the device grant. Sign-in completes on the second poll and
// /api/v1/me accepts the token, so a login that waits will succeed.
func deviceServer(t *testing.T, requests *int32) *httptest.Server {
	t.Helper()
	var polls int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(requests, 1)
		switch {
		case strings.Contains(r.URL.Path, "well-known"):
			_ = json.NewEncoder(w).Encode(Metadata{DeviceAuthorizationEndpoint: "http://" + r.Host + "/device", TokenEndpoint: "http://" + r.Host + "/token"})
		case r.URL.Path == "/device":
			_ = json.NewEncoder(w).Encode(deviceCode{DeviceCode: "dev", UserCode: "AAAA-BBBB", ExpiresIn: 30, Interval: 1})
		case r.URL.Path == "/token":
			if atomic.AddInt32(&polls, 1) == 1 {
				_ = json.NewEncoder(w).Encode(map[string]string{"error": "authorization_pending"})
				return
			}
			_ = json.NewEncoder(w).Encode(tokenResponse{AccessToken: "header.e30.sig", RefreshToken: "refresh", ExpiresIn: 3600})
		case r.URL.Path == "/api/v1/me":
			_ = json.NewEncoder(w).Encode(meResponse{Email: "dev@example.com"})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func withBrowser(t *testing.T, available bool, openErr error) *int32 {
	t.Helper()
	var opened int32
	prevAvail, prevOpen := browserAvailable, openBrowserURL
	browserAvailable = func() bool { return available }
	openBrowserURL = func(string) error {
		atomic.AddInt32(&opened, 1)
		return openErr
	}
	t.Cleanup(func() { browserAvailable, openBrowserURL = prevAvail, prevOpen })
	return &opened
}

func TestLoginWithoutBrowserOrTerminalFailsAtOnce(t *testing.T) {
	withBrowser(t, false, nil)
	var requests int32
	srv := deviceServer(t, &requests)
	_, err := Login(context.Background(), t.TempDir(), Endpoints{Issuer: srv.URL, API: srv.URL, ClientID: "client"}, LoginOptions{OpenBrowser: true})
	if !errors.Is(err, ErrNoBrowser) {
		t.Fatalf("err = %v, want ErrNoBrowser", err)
	}
	if requests != 0 {
		t.Fatalf("made %d requests before giving up; want none", requests)
	}
}

func TestLoginBrowserFailsToOpenWithoutTerminal(t *testing.T) {
	withBrowser(t, true, errors.New("xdg-open: not found"))
	var requests int32
	srv := deviceServer(t, &requests)
	_, err := Login(context.Background(), t.TempDir(), Endpoints{Issuer: srv.URL, API: srv.URL, ClientID: "client"}, LoginOptions{OpenBrowser: true})
	if !errors.Is(err, ErrNoBrowser) {
		t.Fatalf("err = %v, want ErrNoBrowser", err)
	}
}

func TestLoginWithoutBrowserWaitsWhenSomeoneIsAtTheTerminal(t *testing.T) {
	opened := withBrowser(t, false, nil)
	var requests int32
	srv := deviceServer(t, &requests)
	creds, err := Login(context.Background(), t.TempDir(), Endpoints{Issuer: srv.URL, API: srv.URL, ClientID: "client"}, LoginOptions{OpenBrowser: true, Interactive: true})
	if err != nil {
		t.Fatalf("login: %v", err)
	}
	if creds.Email != "dev@example.com" {
		t.Fatalf("email = %q", creds.Email)
	}
	if *opened != 0 {
		t.Fatal("tried to open a browser the session cannot show")
	}
}

func TestLoginNoBrowserFlagStillWaitsInScripts(t *testing.T) {
	opened := withBrowser(t, false, nil)
	var requests int32
	srv := deviceServer(t, &requests)
	if _, err := Login(context.Background(), t.TempDir(), Endpoints{Issuer: srv.URL, API: srv.URL, ClientID: "client"}, LoginOptions{}); err != nil {
		t.Fatalf("login --no-browser: %v", err)
	}
	if *opened != 0 {
		t.Fatal("opened a browser despite --no-browser")
	}
}

func TestOnlyLoginAsksToEnroll(t *testing.T) {
	withBrowser(t, true, nil)
	var enrollHeaders []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.Contains(r.URL.Path, "well-known"):
			_ = json.NewEncoder(w).Encode(Metadata{DeviceAuthorizationEndpoint: "http://" + r.Host + "/device", TokenEndpoint: "http://" + r.Host + "/token"})
		case r.URL.Path == "/device":
			_ = json.NewEncoder(w).Encode(deviceCode{DeviceCode: "dev", UserCode: "AAAA-BBBB", ExpiresIn: 30, Interval: 1})
		case r.URL.Path == "/token":
			_ = json.NewEncoder(w).Encode(tokenResponse{AccessToken: "header.e30.sig", RefreshToken: "refresh", ExpiresIn: 3600})
		case r.URL.Path == "/api/v1/me":
			enrollHeaders = append(enrollHeaders, r.Header.Get("X-Aptsy-Enroll"))
			_ = json.NewEncoder(w).Encode(meResponse{Email: "dev@example.com"})
		}
	}))
	defer srv.Close()
	home := t.TempDir()
	ep := Endpoints{Issuer: srv.URL, API: srv.URL, ClientID: "client"}
	if _, err := Login(context.Background(), home, ep, LoginOptions{OpenBrowser: true, Interactive: true}); err != nil {
		t.Fatalf("login: %v", err)
	}
	if _, err := SyncAccount(context.Background(), home, ep); err != nil {
		t.Fatalf("sync: %v", err)
	}
	if len(enrollHeaders) != 2 || enrollHeaders[0] != "1" || enrollHeaders[1] != "" {
		t.Fatalf("X-Aptsy-Enroll on login, sync = %q; want [1 \"\"]", enrollHeaders)
	}
}
