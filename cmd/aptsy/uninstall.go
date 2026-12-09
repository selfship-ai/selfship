package main

import (
	"bufio"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"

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

	fmt.Println("Stopping Aptsy and removing the boot service...")
	if err := removeService(); err != nil {
		fmt.Fprintf(os.Stderr, "aptsy: %v\n", err)
		return 1
	}
	if err := stopRecordedProcess(); err != nil && !os.IsNotExist(err) {
		fmt.Fprintf(os.Stderr, "aptsy: %v\n", err)
		return 1
	}

	home, err := os.UserHomeDir()
	if err != nil {
		fmt.Fprintf(os.Stderr, "aptsy: %v\n", err)
		return 1
	}
	fmt.Println("Removing hook and MCP entries...")
	for _, warning := range initpkg.RemoveInstalledConfig(home) {
		fmt.Fprintf(os.Stderr, "aptsy: %s\n", warning)
	}

	fmt.Println("Removing the aptsy command...")
	if err := removeBinaries(home); err != nil {
		fmt.Fprintf(os.Stderr, "aptsy: %v\n", err)
		return 1
	}

	fmt.Println("Removing ~/.aptsy ...")
	if err := os.RemoveAll(initpkg.AptsyHome()); err != nil {
		fmt.Fprintf(os.Stderr, "aptsy: %v\n", err)
		return 1
	}
	fmt.Println("Aptsy has been uninstalled.")
	return 0
}

func confirmUninstall() bool {
	fmt.Fprint(os.Stderr, "Uninstall Aptsy? This removes the boot service, hooks, ~/.aptsy, and the aptsy command. [y/N]: ")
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
	paths := []string{
		"/usr/local/bin/aptsy",
		filepath.Join(home, ".local", "bin", "aptsy"),
	}
	if runtime.GOOS == "windows" {
		paths = append(paths, filepath.Join(home, ".local", "bin", "aptsy.exe"))
	}
	if exe != "" {
		paths = append(paths, exe)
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
