package update

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
)

// Target is one installed file and the staged file that replaces it.
type Target struct {
	Src string `json:"-"`
	Dst string `json:"dst"`
}

// Backup records where a replaced file was kept. Prev is empty when Dst did
// not exist before the update.
type Backup struct {
	Dst  string `json:"dst"`
	Prev string `json:"prev,omitempty"`
}

// Writable reports whether this user can replace path. Replacing writes a new
// file beside it and renames it over, so the folder must be writable.
func Writable(path string) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".selfship-write-*")
	if err != nil {
		return err
	}
	name := f.Name()
	f.Close()
	return os.Remove(name)
}

// Swap replaces each target's Dst with its Src. The file it replaces is
// copied to Dst+".prev" first. When one target fails, the ones already
// replaced are put back.
func Swap(targets []Target) ([]Backup, error) {
	var done []Backup
	for _, t := range targets {
		b, err := swapOne(t.Src, t.Dst)
		if err != nil {
			if rerr := Restore(done); rerr != nil {
				err = fmt.Errorf("%w (restoring the previous files also failed: %v)", err, rerr)
			}
			return nil, fmt.Errorf("replace %s: %w", t.Dst, err)
		}
		done = append(done, b)
	}
	return done, nil
}

// Restore puts each backup back over the file that replaced it, last first.
func Restore(backups []Backup) error {
	var errs []error
	for i := len(backups) - 1; i >= 0; i-- {
		b := backups[i]
		if b.Prev == "" {
			continue
		}
		tmp := b.Dst + ".new"
		if err := copyFile(b.Prev, tmp); err != nil {
			errs = append(errs, err)
			continue
		}
		if err := replaceFile(tmp, b.Dst); err != nil {
			_ = os.Remove(tmp)
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

func swapOne(src, dst string) (Backup, error) {
	b := Backup{Dst: dst}
	if _, err := os.Stat(dst); err == nil {
		b.Prev = dst + ".prev"
		if err := copyFile(dst, b.Prev); err != nil {
			return Backup{}, err
		}
	} else if !os.IsNotExist(err) {
		return Backup{}, err
	}
	tmp := dst + ".new"
	if err := copyFile(src, tmp); err != nil {
		_ = os.Remove(tmp)
		return Backup{}, err
	}
	if err := replaceFile(tmp, dst); err != nil {
		_ = os.Remove(tmp)
		return Backup{}, err
	}
	return b, nil
}

// replaceFile moves tmp over dst. On Unix a rename replaces the path while
// a running process keeps the old file. Windows cannot rename over a running
// executable, but it can rename the executable itself out of the way.
func replaceFile(tmp, dst string) error {
	if runtime.GOOS == "windows" {
		old := dst + ".old"
		_ = os.Remove(old)
		if err := os.Rename(dst, old); err != nil && !os.IsNotExist(err) {
			return err
		}
		if err := os.Rename(tmp, dst); err != nil {
			_ = os.Rename(old, dst)
			return err
		}
		return nil
	}
	return os.Rename(tmp, dst)
}

// copyFile writes a new file at dst with src's bytes. It never writes into an
// existing file in place: on macOS that can kill a process running it.
func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	_ = os.Remove(dst)
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o755)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	if err := out.Sync(); err != nil {
		out.Close()
		return err
	}
	if err := out.Close(); err != nil {
		return err
	}
	return os.Chmod(dst, 0o755)
}
