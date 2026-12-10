package update

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestNewer(t *testing.T) {
	cases := []struct {
		cur, latest string
		want        bool
	}{
		{"0.8.0", "0.9.0", true},
		{"0.8.0", "0.8.1", true},
		{"0.9.9", "1.0.0", true},
		{"0.10.0", "0.9.0", false},
		{"0.8.0", "0.8.0", false},
		{"v0.8.0", "v0.8.1", true},
		{"dev", "0.9.0", false},
		{"0.8.0-SNAPSHOT-abc", "0.9.0", false},
		{"0.8.0", "0.9.0-rc1", false},
		{"0.8.0", "+1.0.0", false},
		{"0.8.0", "01.0.0", false},
	}
	for _, c := range cases {
		if got := Newer(c.cur, c.latest); got != c.want {
			t.Errorf("Newer(%q, %q) = %v, want %v", c.cur, c.latest, got, c.want)
		}
	}
}

func TestChecksumFor(t *testing.T) {
	sum := strings.Repeat("ab", 32)
	sums := []byte(sum + "  selfship_0.9.0_linux_amd64.tar.gz\n" + strings.Repeat("cd", 32) + "  selfship_0.9.0_darwin_arm64.tar.gz\n")
	got, err := checksumFor(sums, "selfship_0.9.0_linux_amd64.tar.gz")
	if err != nil || got != sum {
		t.Fatalf("got %q, %v", got, err)
	}
	if _, err := checksumFor(sums, "selfship_0.9.0_linux_arm64.tar.gz"); err == nil {
		t.Fatal("missing entry was accepted")
	}
}

// fakeRelease serves a GitHub API and one release archive whose selfship
// binary is a shell script that prints its version.
type fakeRelease struct {
	srv      *httptest.Server
	archive  []byte
	badSum   bool
	tag      string
	apiCalls int
}

func newFakeRelease(t *testing.T, version string) *fakeRelease {
	t.Helper()
	f := &fakeRelease{tag: "v" + version}
	daemon := fmt.Sprintf("#!/bin/sh\necho 'selfship %s (commit test, built now)'\n", version)
	f.archive = tarGz(t, map[string]string{"selfship": daemon, "selfship-bridge": "#!/bin/sh\nexit 0\n", "README.md": "x"})
	name := ArchiveName(version, runtime.GOOS, runtime.GOARCH)
	mux := http.NewServeMux()
	mux.HandleFunc("/repos/"+Repo+"/releases/latest", func(w http.ResponseWriter, r *http.Request) {
		f.apiCalls++
		json.NewEncoder(w).Encode(map[string]any{
			"tag_name": f.tag,
			"assets": []map[string]string{
				{"name": name, "browser_download_url": f.srv.URL + "/dl/" + name},
				{"name": "checksums.txt", "browser_download_url": f.srv.URL + "/dl/checksums.txt"},
			},
		})
	})
	mux.HandleFunc("/dl/"+name, func(w http.ResponseWriter, r *http.Request) { w.Write(f.archive) })
	mux.HandleFunc("/dl/checksums.txt", func(w http.ResponseWriter, r *http.Request) {
		sum := sha256.Sum256(f.archive)
		hexSum := hex.EncodeToString(sum[:])
		if f.badSum {
			hexSum = strings.Repeat("0", 64)
		}
		fmt.Fprintf(w, "%s  %s\n", hexSum, name)
	})
	f.srv = httptest.NewServer(mux)
	t.Cleanup(f.srv.Close)
	old := APIBase
	APIBase = f.srv.URL
	t.Cleanup(func() { APIBase = old })
	return f
}

func tarGz(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for name, body := range files {
		if err := tw.WriteHeader(&tar.Header{Name: name, Mode: 0o755, Size: int64(len(body)), Typeflag: tar.TypeReg}); err != nil {
			t.Fatal(err)
		}
		tw.Write([]byte(body))
	}
	tw.Close()
	gz.Close()
	return buf.Bytes()
}

// installed lays out a daemon binary and a hook bridge as an install would.
func installed(t *testing.T) (daemon, bridge, statePath string) {
	t.Helper()
	dir := t.TempDir()
	daemon = filepath.Join(dir, "bin", "selfship")
	bridge = filepath.Join(dir, "hooks", "selfship-bridge")
	for _, p := range []string{daemon, bridge} {
		os.MkdirAll(filepath.Dir(p), 0o755)
		if err := os.WriteFile(p, []byte("old "+filepath.Base(p)), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return daemon, bridge, filepath.Join(dir, "update.json")
}

func skipWindows(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the fake release binary is a shell script")
	}
}

func readFile(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestInstallReplacesBinariesAndRecordsPending(t *testing.T) {
	skipWindows(t)
	newFakeRelease(t, "0.9.0")
	daemon, bridge, statePath := installed(t)
	rel, err := Latest(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := Install(context.Background(), nil, rel, "0.8.0", daemon, []string{bridge}, statePath); err != nil {
		t.Fatal(err)
	}
	if got := readFile(t, daemon); !strings.Contains(got, "selfship 0.9.0") {
		t.Fatalf("daemon not replaced: %q", got)
	}
	if got := readFile(t, daemon+".prev"); got != "old selfship" {
		t.Fatalf("prev = %q", got)
	}
	if got := readFile(t, bridge); !strings.Contains(got, "exit 0") {
		t.Fatalf("bridge not replaced: %q", got)
	}
	st, _ := LoadState(statePath)
	if st.Pending == nil || st.Pending.From != "0.8.0" || st.Pending.To != "0.9.0" || len(st.Pending.Backups) != 2 {
		t.Fatalf("pending = %+v", st.Pending)
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(statePath), "update.lock")); !os.IsNotExist(err) {
		t.Fatal("lock left behind")
	}
}

func TestInstallRefusesChecksumMismatch(t *testing.T) {
	skipWindows(t)
	f := newFakeRelease(t, "0.9.0")
	f.badSum = true
	daemon, bridge, statePath := installed(t)
	rel, _ := Latest(context.Background(), nil)
	err := Install(context.Background(), nil, rel, "0.8.0", daemon, []string{bridge}, statePath)
	if err == nil || !strings.Contains(err.Error(), "checksum mismatch") {
		t.Fatalf("err = %v", err)
	}
	if got := readFile(t, daemon); got != "old selfship" {
		t.Fatalf("daemon replaced after a bad checksum: %q", got)
	}
}

func TestInstallRefusesBinaryWithWrongVersion(t *testing.T) {
	skipWindows(t)
	f := newFakeRelease(t, "0.9.0")
	f.archive = tarGz(t, map[string]string{"selfship": "#!/bin/sh\necho 'selfship 0.8.0 (x)'\n", "selfship-bridge": "b"})
	daemon, bridge, statePath := installed(t)
	rel, _ := Latest(context.Background(), nil)
	if err := Install(context.Background(), nil, rel, "0.8.0", daemon, []string{bridge}, statePath); err == nil {
		t.Fatal("installed a binary that reports another version")
	}
	if got := readFile(t, daemon); got != "old selfship" {
		t.Fatalf("daemon replaced: %q", got)
	}
}

func TestStartedRollsBackAfterRepeatedStarts(t *testing.T) {
	skipWindows(t)
	newFakeRelease(t, "0.9.0")
	daemon, bridge, statePath := installed(t)
	rel, _ := Latest(context.Background(), nil)
	if err := Install(context.Background(), nil, rel, "0.8.0", daemon, []string{bridge}, statePath); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < maxStarts; i++ {
		if rolled, err := Started(statePath, "0.9.0"); rolled || err != nil {
			t.Fatalf("start %d rolled back early (%v)", i+1, err)
		}
	}
	rolled, err := Started(statePath, "0.9.0")
	if !rolled || err != nil {
		t.Fatalf("rolled = %v, err = %v", rolled, err)
	}
	if got := readFile(t, daemon); got != "old selfship" {
		t.Fatalf("daemon not restored: %q", got)
	}
	if got := readFile(t, bridge); got != "old selfship-bridge" {
		t.Fatalf("bridge not restored: %q", got)
	}
	st, _ := LoadState(statePath)
	if st.Pending != nil || len(st.Skip) != 1 || st.Skip[0] != "0.9.0" || !strings.Contains(st.Error, "Restored 0.8.0") {
		t.Fatalf("state = %+v", st)
	}
	// The restored binary starts with nothing left to confirm.
	if rolled, _ := Started(statePath, "0.8.0"); rolled {
		t.Fatal("old version rolled back")
	}
}

func TestHealthyConfirmsAndFailedRollsBack(t *testing.T) {
	skipWindows(t)
	newFakeRelease(t, "0.9.0")
	daemon, bridge, statePath := installed(t)
	rel, _ := Latest(context.Background(), nil)
	Install(context.Background(), nil, rel, "0.8.0", daemon, []string{bridge}, statePath)
	if err := Healthy(statePath, "0.9.0"); err != nil {
		t.Fatal(err)
	}
	st, _ := LoadState(statePath)
	if st.Pending != nil || st.UpdatedFrom != "0.8.0" {
		t.Fatalf("state = %+v", st)
	}
	// Once confirmed, a later error is not blamed on the update.
	if rolled, _ := Failed(statePath, "0.9.0", fmt.Errorf("boom")); rolled {
		t.Fatal("confirmed install rolled back")
	}

	daemon, bridge, statePath = installed(t)
	Install(context.Background(), nil, rel, "0.8.0", daemon, []string{bridge}, statePath)
	if rolled, _ := Failed(statePath, "0.9.0", fmt.Errorf("address already in use")); !rolled {
		t.Fatal("pending install was not rolled back")
	}
	if got := readFile(t, daemon); got != "old selfship" {
		t.Fatalf("daemon not restored: %q", got)
	}
}

func tickOptions(daemon, bridge, statePath string, auto bool, every time.Duration) Options {
	return Options{
		Current:   "0.8.0",
		Daemon:    daemon,
		Bridges:   []string{bridge},
		StatePath: statePath,
		Settings:  func() Settings { return Settings{Auto: auto, Every: every} },
		Restart:   func() {},
		Logger:    slog.New(slog.NewTextHandler(io.Discard, nil)),
	}
}

func TestTickInstallsInAutoMode(t *testing.T) {
	skipWindows(t)
	newFakeRelease(t, "0.9.0")
	daemon, bridge, statePath := installed(t)
	o := tickOptions(daemon, bridge, statePath, true, 24*time.Hour)
	if !o.Tick(context.Background()) {
		st, _ := LoadState(statePath)
		t.Fatalf("no install: %+v", st)
	}
	if got := readFile(t, daemon); !strings.Contains(got, "selfship 0.9.0") {
		t.Fatalf("daemon = %q", got)
	}
}

func TestTickOnlyReportsWhenOff(t *testing.T) {
	skipWindows(t)
	newFakeRelease(t, "0.9.0")
	daemon, bridge, statePath := installed(t)
	o := tickOptions(daemon, bridge, statePath, false, 24*time.Hour)
	if o.Tick(context.Background()) {
		t.Fatal("installed with updates off")
	}
	st, _ := LoadState(statePath)
	if st.Latest != "0.9.0" || !strings.Contains(st.Note, "selfship update") || st.Pending != nil {
		t.Fatalf("state = %+v", st)
	}
	if got := readFile(t, daemon); got != "old selfship" {
		t.Fatalf("daemon replaced: %q", got)
	}
}

func TestTickSkipsAVersionThatFailedBefore(t *testing.T) {
	skipWindows(t)
	newFakeRelease(t, "0.9.0")
	daemon, bridge, statePath := installed(t)
	Mutate(statePath, func(st *State) { st.Skip = []string{"0.9.0"} })
	o := tickOptions(daemon, bridge, statePath, true, 24*time.Hour)
	if o.Tick(context.Background()) {
		t.Fatal("installed a skipped version")
	}
}

func TestTickWaitsForInterval(t *testing.T) {
	skipWindows(t)
	f := newFakeRelease(t, "0.8.0")
	daemon, bridge, statePath := installed(t)
	hourly := tickOptions(daemon, bridge, statePath, true, time.Hour)
	hourly.Tick(context.Background())
	hourly.Tick(context.Background())
	if f.apiCalls != 1 {
		t.Fatalf("checked %d times within the hour", f.apiCalls)
	}
	Mutate(statePath, func(st *State) { st.CheckedAt = time.Now().Add(-61 * time.Minute) })
	hourly.Tick(context.Background())
	if f.apiCalls != 2 {
		t.Fatalf("hourly check did not run after an hour: %d", f.apiCalls)
	}
	daily := tickOptions(daemon, bridge, statePath, true, 24*time.Hour)
	Mutate(statePath, func(st *State) { st.CheckedAt = time.Now().Add(-2 * time.Hour) })
	daily.Tick(context.Background())
	if f.apiCalls != 2 {
		t.Fatalf("daily check ran after two hours: %d", f.apiCalls)
	}
}

func TestBridgeTargetsListsExistingCopies(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "selfship-bridge")
	os.WriteFile(p, []byte("x"), 0o755)
	if got := BridgeTargets(p); len(got) != 1 || got[0] != p {
		t.Fatalf("got %v", got)
	}
	os.WriteFile(p+".exe", []byte("x"), 0o755)
	if got := BridgeTargets(p); len(got) != 2 {
		t.Fatalf("got %v", got)
	}
}

func TestTickRestartsIntoAPendingInstallWithoutReinstalling(t *testing.T) {
	skipWindows(t)
	f := newFakeRelease(t, "0.9.0")
	daemon, bridge, statePath := installed(t)
	rel, _ := Latest(context.Background(), nil)
	if err := Install(context.Background(), nil, rel, "0.8.0", daemon, []string{bridge}, statePath); err != nil {
		t.Fatal(err)
	}
	f.archive = []byte("must not be downloaded again")
	Mutate(statePath, func(st *State) { st.CheckedAt = time.Time{} })
	o := tickOptions(daemon, bridge, statePath, true, 24*time.Hour)
	if !o.Tick(context.Background()) {
		t.Fatal("did not restart into the installed version")
	}
	if got := readFile(t, daemon+".prev"); got != "old selfship" {
		t.Fatalf("prev overwritten: %q", got)
	}
}
