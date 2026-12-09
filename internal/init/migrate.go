package init

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/selfship-ai/selfship/internal/apphome"
	"github.com/selfship-ai/selfship/pkg/hermes"
)

// legacyName is what Selfship was called before the rename. Installs from that
// time keep their data in ~/.aptsy and name their hook bridge aptsy-bridge.
const legacyName = "aptsy"

// LegacyHome returns ~/.aptsy, the home directory used before the rename.
func LegacyHome() string {
	home, _ := os.UserHomeDir()
	return filepath.Join(home, "."+legacyName)
}

// BridgePath returns ~/.selfship/sship-oss/hooks/selfship-bridge, the command hooks run.
func BridgePath() string {
	return filepath.Join(SelfshipHome(), "hooks", "selfship-bridge")
}

// MigrateFromAptsy moves an install made before the rename onto Selfship names.
// It moves ~/.aptsy into ~/.selfship/sship-oss and points hook and MCP entries in tool
// configs at the new bridge and server name. Other settings in those files are
// left as they are. It does nothing when there is nothing to move, so every
// command can call it. Returned notes are things the user should know about.
func MigrateFromAptsy() ([]string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, err
	}
	var notes []string
	// Tool configs are only rewritten while ~/.aptsy exists, so commands run
	// after the move do not re-read every tool's config.
	if _, err := os.Stat(LegacyHome()); err == nil {
		notes, err = migrateHome(home, LegacyHome(), SelfshipHome())
		if err != nil {
			return notes, err
		}
		notes = append(notes, retargetLegacyToolConfig(home, BridgePath())...)
	} else if !os.IsNotExist(err) {
		return nil, err
	}
	return notes, shareCredentials(home)
}

// legacyObsolete are files in ~/.aptsy that the new install replaces.
var legacyObsolete = []string{
	filepath.Join("hooks", legacyName+"-bridge"),
	filepath.Join("hooks", legacyName+"-bridge.exe"),
	filepath.Join("hooks", legacyName+"-bridge.exe.old"),
}

func migrateHome(home, legacy, current string) ([]string, error) {
	info, err := os.Stat(legacy)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	if !info.IsDir() {
		return nil, nil
	}
	for _, rel := range legacyObsolete {
		if err := os.Remove(filepath.Join(legacy, rel)); err != nil && !os.IsNotExist(err) {
			return nil, err
		}
	}
	removeIfEmpty(filepath.Join(legacy, "hooks"))

	var notes []string
	if _, err := os.Stat(current); os.IsNotExist(err) {
		if err := os.MkdirAll(filepath.Dir(current), 0o755); err != nil {
			return nil, err
		}
		if err := os.Rename(legacy, current); err != nil {
			return nil, fmt.Errorf("move %s to %s: %w", legacy, current, err)
		}
	} else if err != nil {
		return nil, err
	} else {
		entries, err := os.ReadDir(legacy)
		if err != nil {
			return nil, err
		}
		var kept []string
		for _, entry := range entries {
			from := filepath.Join(legacy, entry.Name())
			to := filepath.Join(current, entry.Name())
			if _, err := os.Lstat(to); os.IsNotExist(err) {
				if err := os.Rename(from, to); err != nil {
					return nil, fmt.Errorf("move %s to %s: %w", from, to, err)
				}
				continue
			} else if err != nil {
				return nil, err
			}
			if entry.Name() == "install.log" {
				_ = os.Remove(from)
				continue
			}
			kept = append(kept, entry.Name())
		}
		if len(kept) > 0 {
			notes = append(notes, fmt.Sprintf("%s also has %s, so %s still holds them. Remove that folder once you have checked it.", current, strings.Join(kept, ", "), legacy))
		} else {
			removeIfEmpty(legacy)
		}
	}
	if err := retargetConfigFile(filepath.Join(current, "config.yml"), legacy, current); err != nil {
		return notes, err
	}
	return notes, nil
}

// retargetConfigFile rewrites paths under the old home, such as data_dir, in config.yml.
func retargetConfigFile(path, legacy, current string) error {
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	next := strings.ReplaceAll(string(data), legacy, current)
	next = strings.Replace(next, "# "+legacyName+" configuration", "# selfship configuration", 1)
	if next == string(data) {
		return nil
	}
	return writeAtomic(path, []byte(next), 0o644)
}

// retargetLegacyToolConfig points Aptsy hook and MCP entries at their Selfship
// names. Returned warnings are files that could not be edited.
func retargetLegacyToolConfig(home, bridge string) []string {
	var warnings []string
	note := func(path string, err error) {
		if err != nil {
			warnings = append(warnings, path+": "+err.Error())
		}
	}
	for _, path := range []string{
		filepath.Join(home, ".claude", "settings.json"),
		filepath.Join(home, ".cursor", "hooks.json"),
		filepath.Join(home, ".codex", "hooks.json"),
		filepath.Join(home, ".openhands", "hooks.json"),
	} {
		note(path, editJSON(path, func(doc map[string]any) bool { return retargetHooksDocument(doc, bridge) }))
	}
	for _, path := range []string{
		filepath.Join(home, ".claude.json"),
		filepath.Join(home, ".cursor", "mcp.json"),
	} {
		note(path, editJSON(path, renameLegacyMCPServer))
	}
	for _, path := range []string{
		filepath.Join(home, ".codex", "config.toml"),
		filepath.Join(home, ".config", "goose", "config.yaml"),
	} {
		note(path, retargetMarkedFile(path))
	}

	hermesRoot := filepath.Join(home, ".hermes")
	hermesConfigs := []string{filepath.Join(hermesRoot, "config.yaml")}
	hermesHomes := []string{hermesRoot}
	for _, h := range hermes.ConfigHomes(hermesRoot) {
		hermesConfigs = append(hermesConfigs, h.Config)
		hermesHomes = append(hermesHomes, h.Path)
	}
	hadHermesHook := false
	for _, path := range hermesConfigs {
		if data, err := os.ReadFile(path); err == nil && strings.Contains(string(data), legacyName+"-bridge") {
			hadHermesHook = true
		}
		note(path, retargetMarkedFile(path))
	}
	if hadHermesHook {
		// InstallAll repoints the hook lines and approves the new command.
		note(hermesRoot, hermes.InstallAll(hermesRoot, bridge))
		for _, dir := range hermesHomes {
			path := filepath.Join(dir, "shell-hooks-allowlist.json")
			note(path, dropLegacyAllowlist(path))
		}
	}

	note(filepath.Join(home, ".agents", "plugins"), moveGoosePlugin(home, bridge))

	for _, rc := range shellRCFiles(home) {
		note(rc, renameShellMarker(rc))
	}
	return warnings
}

// retargetHooksDocument rewrites hook commands that run aptsy-bridge.
func retargetHooksDocument(doc map[string]any, bridge string) bool {
	hooks, ok := doc["hooks"].(map[string]any)
	if !ok {
		return false
	}
	changed := false
	for key, raw := range hooks {
		next, ok := retargetValue(raw, bridge)
		if !ok {
			continue
		}
		if arr, isArr := next.([]any); isArr {
			next = dedupeHookEntries(arr)
		}
		hooks[key] = next
		changed = true
	}
	return changed
}

// retargetValue walks a decoded JSON value and repoints every "command" that
// runs aptsy-bridge at bridge, keeping its arguments.
func retargetValue(v any, bridge string) (any, bool) {
	switch t := v.(type) {
	case map[string]any:
		changed := false
		for key, child := range t {
			if key == "command" {
				if s, ok := child.(string); ok {
					if next, ok := retargetCommand(s, bridge); ok {
						t[key] = next
						changed = true
					}
				}
				continue
			}
			if next, ok := retargetValue(child, bridge); ok {
				t[key] = next
				changed = true
			}
		}
		return t, changed
	case []any:
		changed := false
		for i, child := range t {
			if next, ok := retargetValue(child, bridge); ok {
				t[i] = next
				changed = true
			}
		}
		return t, changed
	}
	return v, false
}

// retargetCommand replaces the aptsy-bridge path at the start of a hook
// command with bridge. The tool argument after it is kept.
func retargetCommand(command, bridge string) (string, bool) {
	trimmed := strings.TrimSpace(command)
	name := legacyName + "-bridge"
	i := strings.Index(trimmed, name)
	if i < 0 {
		return command, false
	}
	end := i + len(name)
	if strings.HasPrefix(trimmed[end:], ".exe") {
		end += len(".exe")
	}
	prefix := bridge
	if strings.HasPrefix(trimmed, `"`) {
		prefix = `"` + bridge
	}
	return prefix + trimmed[end:], true
}

// renameLegacyMCPServer renames the "aptsy" mcpServers entry to "selfship".
// An existing "selfship" entry wins and the old one is dropped.
func renameLegacyMCPServer(doc map[string]any) bool {
	servers, ok := doc["mcpServers"].(map[string]any)
	if !ok {
		return false
	}
	old, ok := servers[legacyName]
	if !ok {
		return false
	}
	if _, exists := servers["selfship"]; !exists {
		servers["selfship"] = old
	}
	delete(servers, legacyName)
	doc["mcpServers"] = servers
	return true
}

// retargetMarkedFile renames the blocks Aptsy wrote into a YAML or TOML file
// and repoints hook lines that run aptsy-bridge. It edits only those lines.
func retargetMarkedFile(path string) error {
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	next := retargetMarkedContent(string(data))
	if next == string(data) {
		return nil
	}
	return writeAtomic(path, []byte(next), 0o644)
}

func retargetMarkedContent(content string) string {
	lines := strings.Split(content, "\n")
	inBlock := false
	for i, line := range lines {
		trim := strings.TrimSpace(line)
		switch {
		case trim == "# "+legacyName+" mcp" || trim == "# "+legacyName+" hooks":
			lines[i] = strings.Replace(line, legacyName, "selfship", 1)
			inBlock = true
			continue
		case inBlock && !selfshipBlockLine(line):
			inBlock = false
		}
		if inBlock {
			switch {
			case trim == "[mcp_servers."+legacyName+"]":
				lines[i] = strings.Replace(line, legacyName, "selfship", 1)
			case trim == legacyName+":":
				lines[i] = strings.Replace(line, legacyName, "selfship", 1)
			}
		}
		if strings.Contains(line, "command:") && strings.Contains(line, legacyName+"-bridge") {
			lines[i] = legacyCommandReplacer.Replace(lines[i])
		}
	}
	return strings.Join(lines, "\n")
}

func dropLegacyAllowlist(path string) error {
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	var list hermesAllowlist
	if err := json.Unmarshal(data, &list); err != nil {
		return err
	}
	kept := make([]hermesAllowlistEntry, 0, len(list.Approvals))
	for _, entry := range list.Approvals {
		if strings.Contains(entry.Command, legacyName+"-bridge") {
			continue
		}
		kept = append(kept, entry)
	}
	if len(kept) == len(list.Approvals) {
		return nil
	}
	list.Approvals = kept
	out, err := json.MarshalIndent(list, "", "  ")
	if err != nil {
		return err
	}
	return writeAtomic(path, append(out, '\n'), 0o644)
}

// moveGoosePlugin replaces ~/.agents/plugins/aptsy with the Selfship plugin.
func moveGoosePlugin(home, bridge string) error {
	legacy := filepath.Join(home, ".agents", "plugins", legacyName)
	if _, err := os.Stat(legacy); err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	current := filepath.Join(home, ".agents", "plugins", "selfship")
	if _, err := os.Stat(current); os.IsNotExist(err) {
		if err := installGooseHook(Tool{Name: "goose"}, bridge); err != nil {
			return err
		}
	}
	return os.RemoveAll(legacy)
}

// renameShellMarker renames the installer's "# aptsy command" PATH comment.
// The PATH line under it is the same for both names.
func renameShellMarker(path string) error {
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	lines := strings.Split(string(data), "\n")
	changed := false
	for i, line := range lines {
		if strings.TrimSpace(line) == "# "+legacyName+" command" {
			lines[i] = strings.Replace(line, legacyName, "selfship", 1)
			changed = true
		}
	}
	if !changed {
		return nil
	}
	return os.WriteFile(path, []byte(strings.Join(lines, "\n")), 0o644)
}

func removeIfEmpty(dir string) {
	entries, err := os.ReadDir(dir)
	if err == nil && len(entries) == 0 {
		_ = os.Remove(dir)
	}
}

// legacyCommandReplacer rewrites an Aptsy bridge command line to the Selfship
// bridge under ~/.selfship/sship-oss.
var legacyCommandReplacer = strings.NewReplacer(
	"."+legacyName+"/", apphome.Root+"/"+apphome.Product+"/",
	"."+legacyName+`\`, apphome.Root+`\`+apphome.Product+`\`,
	legacyName+"-bridge", "selfship-bridge",
)

// shareCredentials moves a login kept in this product's folder, by an Aptsy
// install or an early build, to ~/.selfship/credentials.json, which every
// Selfship product reads. A login already there is kept.
func shareCredentials(home string) error {
	from := apphome.In(home, "credentials.json")
	to := apphome.InRoot(home, "credentials.json")
	if _, err := os.Stat(from); err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	if _, err := os.Lstat(to); err == nil {
		return nil
	} else if !os.IsNotExist(err) {
		return err
	}
	if err := os.Rename(from, to); err != nil {
		return fmt.Errorf("move %s to %s: %w", from, to, err)
	}
	return nil
}
