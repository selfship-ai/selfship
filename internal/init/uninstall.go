package init

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"

	"github.com/selfship-ai/selfship/pkg/hermes"
)

// RemoveInstalledConfig deletes Aptsy hook and MCP entries from tool configs.
// Other settings in those files are left in place. Missing files are skipped.
// Returned warnings are files that could not be edited.
func RemoveInstalledConfig(home string) []string {
	var warnings []string
	note := func(path string, err error) {
		if err != nil {
			warnings = append(warnings, path+": "+err.Error())
		}
	}

	note(filepath.Join(home, ".claude", "settings.json"), stripHooksFile(filepath.Join(home, ".claude", "settings.json")))
	note(filepath.Join(home, ".claude.json"), stripMCPFile(filepath.Join(home, ".claude.json")))
	note(filepath.Join(home, ".cursor", "hooks.json"), stripHooksFile(filepath.Join(home, ".cursor", "hooks.json")))
	note(filepath.Join(home, ".cursor", "mcp.json"), stripMCPFile(filepath.Join(home, ".cursor", "mcp.json")))
	note(filepath.Join(home, ".codex", "hooks.json"), stripHooksFile(filepath.Join(home, ".codex", "hooks.json")))
	note(filepath.Join(home, ".codex", "config.toml"), stripMarkedFile(filepath.Join(home, ".codex", "config.toml")))
	hermesRoot := filepath.Join(home, ".hermes")
	note(filepath.Join(hermesRoot, "config.yaml"), stripHermesConfig(filepath.Join(hermesRoot, "config.yaml")))
	note(filepath.Join(hermesRoot, "shell-hooks-allowlist.json"), stripHermesAllowlist(filepath.Join(hermesRoot, "shell-hooks-allowlist.json")))
	for _, h := range hermes.ConfigHomes(hermesRoot) {
		note(h.Config, stripHermesConfig(h.Config))
		note(filepath.Join(h.Path, "shell-hooks-allowlist.json"), stripHermesAllowlist(filepath.Join(h.Path, "shell-hooks-allowlist.json")))
	}
	note(filepath.Join(home, ".config", "goose", "config.yaml"), stripMarkedFile(filepath.Join(home, ".config", "goose", "config.yaml")))
	note(filepath.Join(home, ".openhands", "hooks.json"), stripHooksFile(filepath.Join(home, ".openhands", "hooks.json")))

	plugin := filepath.Join(home, ".agents", "plugins", "aptsy")
	if err := os.RemoveAll(plugin); err != nil {
		note(plugin, err)
	}

	for _, rc := range shellRCFiles(home) {
		note(rc, stripShellPathFile(rc))
	}
	return warnings
}

func shellRCFiles(home string) []string {
	return []string{
		filepath.Join(home, ".zshrc"),
		filepath.Join(home, ".zprofile"),
		filepath.Join(home, ".bashrc"),
		filepath.Join(home, ".profile"),
		filepath.Join(home, ".bash_profile"),
		filepath.Join(home, ".config", "fish", "config.fish"),
	}
}

func stripHooksFile(path string) error {
	return editJSON(path, func(doc map[string]any) bool {
		return stripHooksDocument(doc)
	})
}

func stripMCPFile(path string) error {
	return editJSON(path, func(doc map[string]any) bool {
		return stripMCPDocument(doc)
	})
}

func editJSON(path string, edit func(map[string]any) bool) error {
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	doc := map[string]any{}
	if err := json.Unmarshal(data, &doc); err != nil {
		return err
	}
	if !edit(doc) {
		return nil
	}
	return writeOrRemoveJSON(path, doc)
}

func writeOrRemoveJSON(path string, doc map[string]any) error {
	if jsonDocIsEmpty(doc) {
		return os.Remove(path)
	}
	out, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, append(out, '\n'), 0o644)
}

func jsonDocIsEmpty(doc map[string]any) bool {
	if len(doc) == 0 {
		return true
	}
	if len(doc) == 1 {
		v, ok := doc["version"]
		if !ok {
			return false
		}
		n, ok := v.(float64)
		return ok && n == 1
	}
	return false
}

func stripHooksDocument(doc map[string]any) bool {
	hooks, ok := doc["hooks"].(map[string]any)
	if !ok {
		return false
	}
	changed := false
	for key, raw := range hooks {
		arr, ok := raw.([]any)
		if !ok {
			continue
		}
		kept := make([]any, 0, len(arr))
		for _, item := range arr {
			if isAptsyValue(item) {
				changed = true
				continue
			}
			kept = append(kept, item)
		}
		if len(kept) == 0 {
			delete(hooks, key)
			changed = true
		} else {
			hooks[key] = kept
		}
	}
	if len(hooks) == 0 {
		delete(doc, "hooks")
		changed = true
	} else {
		doc["hooks"] = hooks
	}
	return changed
}

func stripMCPDocument(doc map[string]any) bool {
	servers, ok := doc["mcpServers"].(map[string]any)
	if !ok {
		return false
	}
	changed := false
	for name := range servers {
		if name == "aptsy" {
			delete(servers, name)
			changed = true
		}
	}
	if len(servers) == 0 {
		delete(doc, "mcpServers")
	} else {
		doc["mcpServers"] = servers
	}
	return changed
}

func isAptsyValue(v any) bool {
	b, err := json.Marshal(v)
	if err != nil {
		return false
	}
	s := string(b)
	return strings.Contains(s, "aptsy-bridge") ||
		strings.Contains(s, "/webhook/claude_code") ||
		strings.Contains(s, ":45118") ||
		strings.Contains(s, ":8788")
}

func stripMarkedFile(path string) error {
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	next := stripAptsyBlocks(string(data))
	if next == string(data) {
		return nil
	}
	if strings.TrimSpace(next) == "" {
		return os.Remove(path)
	}
	return os.WriteFile(path, []byte(next), 0o644)
}

// stripAptsyBlocks removes blocks introduced by the "# aptsy …" markers.
func stripAptsyBlocks(content string) string {
	lines := strings.Split(content, "\n")
	out := make([]string, 0, len(lines))
	skipping := false
	for _, line := range lines {
		trim := strings.TrimSpace(line)
		if strings.Contains(trim, "aptsy hooks") || strings.Contains(trim, "aptsy mcp") {
			skipping = true
			if len(out) > 0 && strings.TrimSpace(out[len(out)-1]) == "" {
				out = out[:len(out)-1]
			}
			continue
		}
		if skipping {
			if aptsyBlockLine(line) {
				continue
			}
			skipping = false
		}
		out = append(out, line)
	}
	result := strings.Join(out, "\n")
	if strings.TrimSpace(result) == "" {
		return ""
	}
	if strings.HasSuffix(content, "\n") && !strings.HasSuffix(result, "\n") {
		result += "\n"
	}
	return result
}

func aptsyBlockLine(line string) bool {
	trim := strings.TrimSpace(line)
	if trim == "" || strings.HasPrefix(line, " ") || strings.HasPrefix(line, "\t") {
		return true
	}
	switch {
	case trim == "hooks:" || trim == "mcp_servers:" || trim == "extensions:":
		return true
	case strings.HasPrefix(trim, "[mcp_servers.aptsy]"):
		return true
	case strings.HasPrefix(trim, "url"):
		return true
	case strings.HasPrefix(trim, "-"):
		return true
	default:
		return false
	}
}

func stripHermesConfig(path string) error {
	if err := stripMarkedFile(path); err != nil {
		return err
	}
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	lines := strings.Split(string(data), "\n")
	out := make([]string, 0, len(lines))
	changed := false
	for _, line := range lines {
		if strings.Contains(line, "aptsy-bridge") {
			changed = true
			continue
		}
		out = append(out, line)
	}
	if !changed {
		return nil
	}
	next := strings.Join(out, "\n")
	if strings.TrimSpace(next) == "" {
		return os.Remove(path)
	}
	return os.WriteFile(path, []byte(next), 0o644)
}

func stripHermesAllowlist(path string) error {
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
		if strings.Contains(entry.Command, "aptsy-bridge") {
			continue
		}
		kept = append(kept, entry)
	}
	if len(kept) == len(list.Approvals) {
		return nil
	}
	if len(kept) == 0 {
		return os.Remove(path)
	}
	list.Approvals = kept
	out, err := json.MarshalIndent(list, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, append(out, '\n'), 0o644)
}

func stripShellPathFile(path string) error {
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	next := stripShellPathBlock(string(data))
	if next == string(data) {
		return nil
	}
	if strings.TrimSpace(next) == "" {
		return os.Remove(path)
	}
	return os.WriteFile(path, []byte(next), 0o644)
}

// stripShellPathBlock removes the PATH snippet the installer marks with "# aptsy command".
func stripShellPathBlock(content string) string {
	lines := strings.Split(content, "\n")
	out := make([]string, 0, len(lines))
	for i := 0; i < len(lines); i++ {
		if strings.TrimSpace(lines[i]) == "# aptsy command" {
			if len(out) > 0 && strings.TrimSpace(out[len(out)-1]) == "" {
				out = out[:len(out)-1]
			}
			if i+1 < len(lines) {
				i++
			}
			continue
		}
		out = append(out, lines[i])
	}
	result := strings.Join(out, "\n")
	if strings.TrimSpace(result) == "" {
		return ""
	}
	if strings.HasSuffix(content, "\n") && !strings.HasSuffix(result, "\n") {
		result += "\n"
	}
	return result
}
