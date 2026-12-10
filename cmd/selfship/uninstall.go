package main

import (
	"bufio"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/selfship-ai/selfship/internal/apphome"
	initpkg "github.com/selfship-ai/selfship/internal/init"
	"golang.org/x/term"
)

func runUninstall() int {
	yes := false
	for _, arg := range os.Args[2:] {
		switch arg {
		case "--yes", "-y":
			yes = true
		default:
			fmt.Fprintf(os.Stderr, "unknown option %q\n", arg)
			return 2
		}
	}
	if !yes && !confirmUninstall() {
		fmt.Println("Uninstall cancelled.")
		return 0
	}

	fmt.Println("Stopping Selfship and removing the boot service...")
	if err := removeService(); err != nil {
		fmt.Fprintf(os.Stderr, "selfship: %v\n", err)
		return 1
	}
	if err := removeLegacyService(); err != nil {
		fmt.Fprintf(os.Stderr, "selfship: %v\n", err)
		return 1
	}
	stopLegacyProcess()
	if err := stopRecordedProcess(); err != nil && !os.IsNotExist(err) {
		fmt.Fprintf(os.Stderr, "selfship: %v\n", err)
		return 1
	}

	home, err := os.UserHomeDir()
	if err != nil {
		fmt.Fprintf(os.Stderr, "selfship: %v\n", err)
		return 1
	}
	fmt.Println("Removing hook and MCP entries...")
	for _, warning := range initpkg.RemoveInstalledConfig(home) {
		fmt.Fprintf(os.Stderr, "selfship: %s\n", warning)
	}

	fmt.Println("Removing the selfship command...")
	if err := removeBinaries(home); err != nil {
		fmt.Fprintf(os.Stderr, "selfship: %v\n", err)
		return 1
	}

	fmt.Println("Removing ~/.selfship/sship-oss ...")
	for _, dir := range []string{initpkg.SelfshipHome(), initpkg.LegacyHome()} {
		if err := os.RemoveAll(dir); err != nil {
			fmt.Fprintf(os.Stderr, "selfship: %v\n", err)
			return 1
		}
	}
	removeSharedRootIfUnused(apphome.RootDir())
	fmt.Println("Selfship has been uninstalled.")
	return 0
}

func confirmUninstall() bool {
	fmt.Fprint(os.Stderr, "Uninstall Selfship? This removes the boot service, hooks, ~/.selfship/sship-oss, and the selfship command. [y/N]: ")
	reader := bufio.NewReader(os.Stdin)
	if !stdinIsTerminal() {
		tty, err := os.Open("/dev/tty")
		if err != nil {
			fmt.Fprintln(os.Stderr, "\nNo terminal. Re-run with --yes to uninstall.")
			return false
		}
		defer tty.Close()
		reader = bufio.NewReader(tty)
	}
	line, err := reader.ReadString('\n')
	if err != nil && line == "" {
		return false
	}
	answer := strings.TrimSpace(line)
	return answer == "y" || answer == "Y"
}

func stdinIsTerminal() bool {
	return isTerminal(os.Stdin)
}

// isTerminal asks the OS whether f is a terminal. A character-device check is not
// enough: /dev/null is a character device, and scripts often redirect stdin from it.
func isTerminal(f *os.File) bool {
	return term.IsTerminal(int(f.Fd()))
}

func samePath(a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	if runtime.GOOS == "windows" {
		return strings.EqualFold(filepath.Clean(a), filepath.Clean(b))
	}
	return filepath.Clean(a) == filepath.Clean(b)
}

func binaryPaths(home, exe string) []string {
	var paths []string
	for _, name := range []string{"selfship", legacyName} {
		paths = append(paths,
			"/usr/local/bin/"+name,
			filepath.Join(home, ".local", "bin", name),
		)
		if runtime.GOOS == "windows" {
			paths = append(paths, filepath.Join(home, ".local", "bin", name+".exe"))
		}
	}
	if exe != "" {
		// Updates leave the replaced binary beside the new one.
		paths = append(paths, exe, exe+".prev", exe+".new", exe+".old")
	}
	return paths
}

func removeBinaries(home string) error {
	exe, _ := executablePath()
	seen := map[string]bool{}
	for _, path := range binaryPaths(home, exe) {
		if path == "" || seen[path] {
			continue
		}
		seen[path] = true
		info, err := os.Lstat(path)
		if err != nil {
			if os.IsNotExist(err) {
				continue
			}
			return err
		}
		if info.IsDir() {
			continue
		}
		if err := os.Remove(path); err != nil {
			if runtime.GOOS == "windows" && samePath(path, exe) {
				if derr := deleteAfterExit(path); derr != nil {
					return derr
				}
				continue
			}
			if err := sudo("rm", "-f", path); err != nil {
				return err
			}
		}
	}
	return nil
}

// removeSharedRootIfUnused removes ~/.selfship once no other Selfship product
// has a folder there. A credentials.json left by an older build or another
// Selfship product goes with it; while another product is installed it stays.
func removeSharedRootIfUnused(root string) {
	entries, err := os.ReadDir(root)
	if err != nil {
		return
	}
	for _, entry := range entries {
		switch entry.Name() {
		case "credentials.json", "credentials.json.tmp":
		default:
			return
		}
	}
	_ = os.RemoveAll(root)
}
