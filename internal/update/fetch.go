package update

import (
	"archive/tar"
	"archive/zip"
	"bufio"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"strings"
	"time"
)

const (
	maxArchive = 256 << 20
	maxBinary  = 256 << 20
	maxSums    = 1 << 20
)

// Staged is a release unpacked into a temporary folder.
type Staged struct {
	Version string
	Daemon  string // the selfship binary
	Bridge  string // the selfship-bridge binary
}

// ArchiveName is the GoReleaser archive for one platform.
func ArchiveName(version, goos, goarch string) string {
	ext := "tar.gz"
	if goos == "windows" {
		ext = "zip"
	}
	return fmt.Sprintf("selfship_%s_%s_%s.%s", version, goos, goarch, ext)
}

// Fetch downloads the archive for goos/goarch into dir, checks it against
// checksums.txt, and unpacks the two binaries.
func Fetch(ctx context.Context, c *http.Client, rel Release, goos, goarch, dir string) (Staged, error) {
	if c == nil {
		c = DefaultClient
	}
	name := ArchiveName(rel.Version, goos, goarch)
	archiveURL, ok := rel.Assets[name]
	if !ok {
		return Staged{}, fmt.Errorf("release %s has no %s", rel.Tag, name)
	}
	sumsURL, ok := rel.Assets["checksums.txt"]
	if !ok {
		return Staged{}, fmt.Errorf("release %s has no checksums.txt", rel.Tag)
	}

	sums, err := download(ctx, c, sumsURL, maxSums, io.Discard)
	if err != nil {
		return Staged{}, fmt.Errorf("download checksums.txt: %w", err)
	}
	want, err := checksumFor(sums.body, name)
	if err != nil {
		return Staged{}, err
	}

	archivePath := filepath.Join(dir, name)
	f, err := os.Create(archivePath)
	if err != nil {
		return Staged{}, err
	}
	got, err := download(ctx, c, archiveURL, maxArchive, f)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return Staged{}, fmt.Errorf("download %s: %w", name, err)
	}
	if got.sum != want {
		return Staged{}, fmt.Errorf("checksum mismatch for %s", name)
	}

	exe := ""
	if goos == "windows" {
		exe = ".exe"
	}
	out := filepath.Join(dir, "bin")
	if err := os.MkdirAll(out, 0o755); err != nil {
		return Staged{}, err
	}
	wanted := map[string]bool{"selfship" + exe: true, "selfship-bridge" + exe: true}
	if goos == "windows" {
		err = unzip(archivePath, out, wanted)
	} else {
		err = untar(archivePath, out, wanted)
	}
	if err != nil {
		return Staged{}, fmt.Errorf("unpack %s: %w", name, err)
	}
	st := Staged{
		Version: rel.Version,
		Daemon:  filepath.Join(out, "selfship"+exe),
		Bridge:  filepath.Join(out, "selfship-bridge"+exe),
	}
	for _, p := range []string{st.Daemon, st.Bridge} {
		if fi, err := os.Stat(p); err != nil || fi.Size() == 0 {
			return Staged{}, fmt.Errorf("%s has no %s", name, filepath.Base(p))
		}
	}
	return st, nil
}

// Preflight runs the staged selfship binary once and checks that it reports
// the version it was downloaded as. A binary for the wrong platform, or one
// that cannot start, fails here before anything is replaced.
func Preflight(ctx context.Context, binary, version string) error {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, binary, "version")
	cmd.Env = append(os.Environ(), "SELFSHIP_EVALUATION=1")
	out, err := cmd.Output()
	if err != nil {
		return fmt.Errorf("new binary did not run: %w", err)
	}
	if !strings.HasPrefix(strings.TrimSpace(string(out)), "selfship "+version+" ") {
		return fmt.Errorf("new binary reports %q, want version %s", strings.TrimSpace(string(out)), version)
	}
	return nil
}

type fetched struct {
	sum  string
	body []byte
}

// download streams url into w and returns its sha256. When w is io.Discard
// the body is also returned, for small files such as checksums.txt.
func download(ctx context.Context, c *http.Client, url string, limit int64, w io.Writer) (fetched, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return fetched{}, err
	}
	req.Header.Set("User-Agent", userAgent)
	req.Header.Set("Accept", "application/octet-stream")
	resp, err := c.Do(req)
	if err != nil {
		return fetched{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fetched{}, fmt.Errorf("server returned %s", resp.Status)
	}
	h := sha256.New()
	var buf strings.Builder
	dst := io.MultiWriter(h, w)
	if w == io.Discard {
		dst = io.MultiWriter(h, &buf)
	}
	n, err := io.Copy(dst, io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return fetched{}, err
	}
	if n > limit {
		return fetched{}, fmt.Errorf("larger than %d bytes", limit)
	}
	return fetched{sum: hex.EncodeToString(h.Sum(nil)), body: []byte(buf.String())}, nil
}

func checksumFor(sums []byte, name string) (string, error) {
	sc := bufio.NewScanner(strings.NewReader(string(sums)))
	for sc.Scan() {
		fields := strings.Fields(sc.Text())
		if len(fields) == 2 && strings.TrimPrefix(fields[1], "*") == name {
			sum := strings.ToLower(fields[0])
			if len(sum) != sha256.Size*2 {
				break
			}
			return sum, nil
		}
	}
	return "", fmt.Errorf("checksums.txt has no entry for %s", name)
}

func untar(archive, out string, wanted map[string]bool) error {
	f, err := os.Open(archive)
	if err != nil {
		return err
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return err
	}
	defer gz.Close()
	tr := tar.NewReader(gz)
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		base := path.Base(hdr.Name)
		if hdr.Typeflag != tar.TypeReg || !wanted[base] {
			continue
		}
		if err := writeBinary(filepath.Join(out, base), tr); err != nil {
			return err
		}
	}
}

func unzip(archive, out string, wanted map[string]bool) error {
	zr, err := zip.OpenReader(archive)
	if err != nil {
		return err
	}
	defer zr.Close()
	for _, zf := range zr.File {
		base := path.Base(zf.Name)
		if zf.FileInfo().IsDir() || !wanted[base] {
			continue
		}
		rc, err := zf.Open()
		if err != nil {
			return err
		}
		err = writeBinary(filepath.Join(out, base), rc)
		rc.Close()
		if err != nil {
			return err
		}
	}
	return nil
}

func writeBinary(dst string, r io.Reader) error {
	f, err := os.OpenFile(dst, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o755)
	if err != nil {
		return err
	}
	n, err := io.Copy(f, io.LimitReader(r, maxBinary+1))
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	if n > maxBinary {
		return fmt.Errorf("%s is larger than %d bytes", filepath.Base(dst), maxBinary)
	}
	return nil
}
