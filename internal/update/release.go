// Package update finds, downloads, and installs Selfship releases.
//
// A release is the GitHub release GoReleaser publishes for each VERSION. The
// archive is checked against the release's checksums.txt, the new selfship
// binary is run once with "version", and only then are the installed
// binaries replaced. The replaced files are kept beside them with a .prev
// suffix, and the daemon puts them back when the new version does not start.
package update

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// Repo is the GitHub repository that publishes Selfship releases.
const Repo = "selfship-ai/selfship"

// APIBase is the GitHub API root. Tests point it at a local server.
var APIBase = "https://api.github.com"

const userAgent = "selfship-updater"

// Release is one published Selfship version.
type Release struct {
	Tag     string
	Version string
	// Assets maps an asset file name to its download URL.
	Assets map[string]string
}

// DefaultClient is used when a caller passes nil. Downloads have their own
// deadline from the context, so the client only bounds a stalled connection.
var DefaultClient = &http.Client{Timeout: 10 * time.Minute}

// Latest returns the newest published release. GitHub leaves drafts and
// pre-releases out of /releases/latest.
func Latest(ctx context.Context, c *http.Client) (Release, error) {
	if c == nil {
		c = DefaultClient
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, APIBase+"/repos/"+Repo+"/releases/latest", nil)
	if err != nil {
		return Release{}, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", userAgent)
	resp, err := c.Do(req)
	if err != nil {
		return Release{}, fmt.Errorf("check for updates: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return Release{}, fmt.Errorf("check for updates: GitHub returned %s", resp.Status)
	}
	var body struct {
		TagName string `json:"tag_name"`
		Assets  []struct {
			Name string `json:"name"`
			URL  string `json:"browser_download_url"`
		} `json:"assets"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&body); err != nil {
		return Release{}, fmt.Errorf("check for updates: %w", err)
	}
	rel := Release{Tag: body.TagName, Version: strings.TrimPrefix(body.TagName, "v"), Assets: map[string]string{}}
	if !IsRelease(rel.Version) {
		return Release{}, fmt.Errorf("check for updates: latest release tag %q is not a version", body.TagName)
	}
	for _, a := range body.Assets {
		rel.Assets[a.Name] = a.URL
	}
	return rel, nil
}

// IsRelease reports whether v is a plain MAJOR.MINOR.PATCH version. Builds
// from source ("dev") and snapshots ("0.8.0-SNAPSHOT-abc") are not, and they
// are never updated.
func IsRelease(v string) bool {
	_, ok := parseVersion(v)
	return ok
}

// Newer reports whether latest is a later release than current.
func Newer(current, latest string) bool {
	c, ok := parseVersion(current)
	if !ok {
		return false
	}
	l, ok := parseVersion(latest)
	if !ok {
		return false
	}
	for i := range c {
		if l[i] != c[i] {
			return l[i] > c[i]
		}
	}
	return false
}

func parseVersion(v string) ([3]int, bool) {
	var out [3]int
	parts := strings.Split(strings.TrimPrefix(strings.TrimSpace(v), "v"), ".")
	if len(parts) != 3 {
		return out, false
	}
	for i, p := range parts {
		if p == "" || strings.Trim(p, "0123456789") != "" || (len(p) > 1 && p[0] == '0') {
			return out, false
		}
		n, err := strconv.Atoi(p)
		if err != nil {
			return out, false
		}
		out[i] = n
	}
	return out, true
}
