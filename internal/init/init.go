package init

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/selfship-ai/selfship/internal/apphome"

	"github.com/selfship-ai/selfship/pkg/hermes"
	"gopkg.in/yaml.v3"
)

// Tool represents a discovered agentic coding tool.
type Tool struct {
	Name     string
	HomeDir  string
	HookType string // "http" or "bridge"
	Enabled  bool
}

// SupportedTools is the list of all tools Selfship can integrate with.
var SupportedTools = []string{"claude_code", "cursor", "codex", "hermes", "goose", "openhands"}

// Discover scans common paths and returns installed tools.
func Discover() []Tool {
	home, _ := os.UserHomeDir()
	var found []Tool

	for _, name := range SupportedTools {
		path := toolHome(name, home)
		if path == "" {
			continue
		}
		if _, err := os.Stat(path); err != nil {
			continue
		}
		hookType := "bridge"
		if name == "claude_code" {
			hookType = "http"
		}
		found = append(found, Tool{
			Name:     name,
			HomeDir:  path,
			HookType: hookType,
			Enabled:  true,
		})
	}
	return found
}

func toolHome(name, home string) string {
	switch name {
	case "claude_code":
		return filepath.Join(home, ".claude")
	case "cursor":
		switch runtime.GOOS {
		case "darwin":
			return filepath.Join(home, "Library", "Application Support", "Cursor", "User")
		case "linux":
			return filepath.Join(home, ".config", "Cursor", "User")
		case "windows":
			return filepath.Join(os.Getenv("APPDATA"), "Cursor", "User")
		}
	case "codex":
		return filepath.Join(home, ".codex")
	case "hermes":
		return filepath.Join(home, ".hermes")
	case "goose":
		return filepath.Join(home, ".config", "goose")
	case "openhands":
		return filepath.Join(home, ".openhands")
	}
	return ""
}

// SelfshipHome returns ~/.selfship/sship-oss, this product's folder.
func SelfshipHome() string {
	return apphome.Dir()
}

// ConfigYAML generates the config file content.
func ConfigYAML(tools []Tool, webserverAddr, mcpAddr, dataDir string) string {
	s := fmt.Sprintf(`# selfship configuration
version: 1

webserver:
  addr: %s
  data_dir: %s

mcp:
  addr: %s

tools:
`, webserverAddr, dataDir, mcpAddr)

	for _, t := range tools {
		s += fmt.Sprintf("  %s:\n    enabled: %v\n    home: %s\n    hook_type: %s\n",
			t.Name, t.Enabled, t.HomeDir, t.HookType)
	}
	return s
}

// WriteConfig writes the config.yml to ~/.selfship/sship-oss/config.yml
func WriteConfig(tools []Tool, webserverAddr, mcpAddr, dataDir string) error {
	dir := SelfshipHome()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	path := filepath.Join(dir, "config.yml")
	content := ConfigYAML(tools, webserverAddr, mcpAddr, dataDir)
	kept, err := keptSections(path)
	if err != nil {
		return err
	}
	return os.WriteFile(path, []byte(content+kept), 0o644)
}

// keptByInit are config.yml sections a person writes by hand. selfship init
// rewrites the file, so it carries these over from the file it replaces.
var keptByInit = []string{"people"}

// keptSections returns the keptByInit sections of the config at path as YAML,
// or "" when there is no file or none of them is set.
func keptSections(path string) (string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return "", nil
		}
		return "", err
	}
	var root yaml.Node
	if err := yaml.Unmarshal(data, &root); err != nil {
		// Running init is how a broken file gets replaced, so keep a copy
		// of it rather than refuse.
		return "", os.WriteFile(path+".bak", data, 0o644)
	}
	if len(root.Content) == 0 || root.Content[0].Kind != yaml.MappingNode {
		return "", nil
	}
	top := root.Content[0]
	out := &yaml.Node{Kind: yaml.MappingNode}
	for _, key := range keptByInit {
		for i := 0; i+1 < len(top.Content); i += 2 {
			if top.Content[i].Value == key {
				out.Content = append(out.Content, top.Content[i], top.Content[i+1])
			}
		}
	}
	if len(out.Content) == 0 {
		return "", nil
	}
	b, err := yaml.Marshal(out)
	if err != nil {
		return "", err
	}
	return "\n" + string(b), nil
}

// InstallHooks installs hook configurations for each enabled tool.
func InstallHooks(tools []Tool, webserverAddr, bridgePath string) error {
	hooksDir := filepath.Join(SelfshipHome(), "hooks")
	if err := os.MkdirAll(hooksDir, 0o755); err != nil {
		return err
	}

	for _, t := range tools {
		if !t.Enabled {
			continue
		}
		switch t.Name {
		case "claude_code":
			if err := installClaudeCodeHook(t, webserverAddr); err != nil {
				return fmt.Errorf("install claude_code hook: %w", err)
			}
		case "cursor":
			if err := installCursorHook(t, bridgePath); err != nil {
				return fmt.Errorf("install cursor hook: %w", err)
			}
		case "codex":
			if err := installCodexHook(t, bridgePath); err != nil {
				return fmt.Errorf("install codex hook: %w", err)
			}
		case "hermes":
			if err := installHermesHook(t, bridgePath); err != nil {
				return fmt.Errorf("install hermes hook: %w", err)
			}
		case "goose":
			if err := installGooseHook(t, bridgePath); err != nil {
				return fmt.Errorf("install goose hook: %w", err)
			}
		case "openhands":
			if err := installOpenHandsHook(t, bridgePath); err != nil {
				return fmt.Errorf("install openhands hook: %w", err)
			}
		}
	}
	return nil
}

// mergeJSONHookConfig reads a JSON file, merges a new hook entry into the given key, and writes it back.
func mergeJSONHookConfig(path string, hookKey string, newHooks []map[string]any) error {
	existing := map[string]any{}

	if data, err := os.ReadFile(path); err == nil {
		_ = json.Unmarshal(data, &existing)
	}

	hooks, _ := existing["hooks"].(map[string]any)
	if hooks == nil {
		hooks = map[string]any{}
	}

	// Append to existing array, skipping duplicate command entries.
	arr, _ := hooks[hookKey].([]any)
	for _, h := range newHooks {
		if containsHookEntry(arr, h) {
			continue
		}
		arr = append(arr, h)
	}
	hooks[hookKey] = dedupeHookEntries(arr)
	existing["hooks"] = hooks

	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	data, err := json.MarshalIndent(existing, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, data, 0o644)
}

func installClaudeCodeHook(t Tool, webserverAddr string) error {
	settingsPath := filepath.Join(t.HomeDir, "settings.json")
	return mergeJSONHookConfig(settingsPath, "Stop", []map[string]any{
		{
			"hooks": []map[string]any{
				{
					"type": "http",
					"url":  fmt.Sprintf("http://%s/webhook/claude_code", webserverAddr),
				},
			},
		},
	})
}

func installCursorHook(t Tool, bridgePath string) error {
	home, _ := os.UserHomeDir()
	hooksPath := filepath.Join(home, ".cursor", "hooks.json")
	entry := map[string]any{
		"command": fmt.Sprintf("%s cursor", bridgePath),
	}
	for _, event := range []string{"stop", "sessionEnd"} {
		if err := mergeJSONHookConfig(hooksPath, event, []map[string]any{entry}); err != nil {
			return fmt.Errorf("install cursor %s hook: %w", event, err)
		}
	}
	return ensureCursorHooksVersion(hooksPath)
}

// ensureCursorHooksVersion sets "version": 1 on ~/.cursor/hooks.json per Cursor's schema.
func ensureCursorHooksVersion(path string) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	existing := map[string]any{}
	if err := json.Unmarshal(data, &existing); err != nil {
		return err
	}
	existing["version"] = 1
	out, err := json.MarshalIndent(existing, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, []byte(out), 0o644)
}

func installCodexHook(t Tool, bridgePath string) error {
	home, _ := os.UserHomeDir()
	hooksPath := filepath.Join(home, ".codex", "hooks.json")
	return mergeJSONHookConfig(hooksPath, "Stop", []map[string]any{
		{
			"hooks": []map[string]any{
				{
					"type":    "command",
					"command": fmt.Sprintf("%s codex", bridgePath),
				},
			},
		},
	})
}

func installHermesHook(t Tool, bridgePath string) error {
	return hermes.InstallAll(t.HomeDir, bridgePath)
}

func installGooseHook(t Tool, bridgePath string) error {
	home, _ := os.UserHomeDir()
	pluginDir := filepath.Join(home, ".agents", "plugins", "selfship")
	hooksPath := filepath.Join(pluginDir, "hooks", "hooks.json")
	hookJSON := map[string]any{
		"hooks": map[string]any{
			"SessionEnd": []map[string]any{
				{
					"hooks": []map[string]any{
						{
							"type":    "command",
							"command": fmt.Sprintf("%s goose", bridgePath),
						},
					},
				},
			},
		},
	}
	if err := os.MkdirAll(filepath.Dir(hooksPath), 0o755); err != nil {
		return err
	}
	data, _ := json.MarshalIndent(hookJSON, "", "  ")
	return os.WriteFile(hooksPath, data, 0o644)
}

func installOpenHandsHook(t Tool, bridgePath string) error {
	home, _ := os.UserHomeDir()
	hooksPath := filepath.Join(home, ".openhands", "hooks.json")
	return mergeJSONHookConfig(hooksPath, "stop", []map[string]any{
		{
			"hooks": []map[string]any{
				{
					"command": fmt.Sprintf("%s openhands", bridgePath),
				},
			},
		},
	})
}

// ConfiguredTools reads the tools selfship init wrote to ~/.selfship/sship-oss/config.yml.
// A missing file returns an empty list. mcpAddr defaults to 127.0.0.1:45118.
func ConfiguredTools() (mcpAddr string, tools []Tool, err error) {
	data, err := os.ReadFile(filepath.Join(SelfshipHome(), "config.yml"))
	if err != nil {
		if os.IsNotExist(err) {
			return "", nil, nil
		}
		return "", nil, err
	}
	var doc struct {
		MCP struct {
			Addr string `yaml:"addr"`
		} `yaml:"mcp"`
		Tools map[string]struct {
			Enabled  bool   `yaml:"enabled"`
			Home     string `yaml:"home"`
			HookType string `yaml:"hook_type"`
		} `yaml:"tools"`
	}
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return "", nil, err
	}
	mcpAddr = doc.MCP.Addr
	if mcpAddr == "" || mcpAddr == "127.0.0.1:8788" {
		mcpAddr = "127.0.0.1:45118"
	}
	for name, t := range doc.Tools {
		tools = append(tools, Tool{
			Name:     name,
			HomeDir:  t.Home,
			HookType: t.HookType,
			Enabled:  t.Enabled,
		})
	}
	return mcpAddr, tools, nil
}

// RetargetLegacyListeners rewrites Selfship hook and MCP URLs from the old
// 8787/8788 defaults onto the current ports. The server is already listening
// when this runs, so clients reconnect to a live port.
func RetargetLegacyListeners() error {
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	paths := []string{
		filepath.Join(SelfshipHome(), "config.yml"),
		filepath.Join(home, ".claude", "settings.json"),
		filepath.Join(home, ".claude.json"),
		filepath.Join(home, ".cursor", "mcp.json"),
		filepath.Join(home, ".codex", "config.toml"),
		filepath.Join(home, ".hermes", "config.yaml"),
		filepath.Join(home, ".config", "goose", "config.yaml"),
	}
	for _, path := range paths {
		if err := retargetLegacyFile(path); err != nil {
			return err
		}
	}
	return nil
}

func retargetLegacyFile(path string) error {
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	next := string(data)
	next = strings.ReplaceAll(next, "http://127.0.0.1:8787/webhook/claude_code", "http://127.0.0.1:45117/webhook/claude_code")
	next = strings.ReplaceAll(next, "http://127.0.0.1:8788/mcp", "http://127.0.0.1:45118/mcp")
	next = strings.ReplaceAll(next, "addr: 127.0.0.1:8787", "addr: 127.0.0.1:45117")
	next = strings.ReplaceAll(next, "addr: 127.0.0.1:8788", "addr: 127.0.0.1:45118")
	if next == string(data) {
		return nil
	}
	return writeAtomic(path, []byte(next), 0o644)
}

// MCPListening reports whether the MCP HTTP server answers /health before timeout.
func MCPListening(addr string, timeout time.Duration) bool {
	if addr == "" {
		return false
	}
	if timeout <= 0 {
		timeout = time.Second
	}
	url := "http://" + addr + "/health"
	client := &http.Client{Timeout: time.Second}
	deadline := time.Now().Add(timeout)
	for {
		resp, err := client.Get(url)
		if err == nil {
			resp.Body.Close()
			if resp.StatusCode < 500 {
				return true
			}
		}
		if !time.Now().Before(deadline) {
			return false
		}
		time.Sleep(200 * time.Millisecond)
	}
}

// InstallMCPWhenListening writes MCP entries only after the server answers /health.
// It returns false when no enabled tool is configured or the server stays down.
func InstallMCPWhenListening(addr string, tools []Tool, timeout time.Duration) (bool, error) {
	if !anyEnabled(tools) {
		return false, nil
	}
	if !MCPListening(addr, timeout) {
		return false, nil
	}
	if err := InstallMCPConfig(tools, addr); err != nil {
		return false, err
	}
	return true, nil
}

func anyEnabled(tools []Tool) bool {
	for _, t := range tools {
		if t.Enabled {
			return true
		}
	}
	return false
}

// InstallMCPConfig writes MCP server entries into each tool's config.
func InstallMCPConfig(tools []Tool, mcpAddr string) error {
	for _, t := range tools {
		if !t.Enabled {
			continue
		}
		switch t.Name {
		case "claude_code":
			// ~/.claude.json — mcpServers
			home, _ := os.UserHomeDir()
			path := filepath.Join(home, ".claude.json")
			if err := mergeMCPServer(path, "selfship", map[string]any{
				"url": fmt.Sprintf("http://%s/mcp", mcpAddr),
			}); err != nil {
				return fmt.Errorf("install claude_code mcp: %w", err)
			}
		case "cursor":
			home, _ := os.UserHomeDir()
			path := filepath.Join(home, ".cursor", "mcp.json")
			if err := mergeMCPServer(path, "selfship", map[string]any{
				"url": fmt.Sprintf("http://%s/mcp", mcpAddr),
			}); err != nil {
				return fmt.Errorf("install cursor mcp: %w", err)
			}
		case "codex":
			// Codex uses TOML — append to config.toml
			home, _ := os.UserHomeDir()
			path := filepath.Join(home, ".codex", "config.toml")
			entry := fmt.Sprintf("\n# selfship mcp\n[mcp_servers.selfship]\nurl = \"http://%s/mcp\"\n", mcpAddr)
			data, _ := os.ReadFile(path)
			content := string(data)
			if !contains(content, "selfship mcp") {
				if err := writeAtomic(path, []byte(content+entry), 0o644); err != nil {
					return fmt.Errorf("install codex mcp: %w", err)
				}
			}
		case "hermes":
			home, _ := os.UserHomeDir()
			path := filepath.Join(home, ".hermes", "config.yaml")
			entry := fmt.Sprintf("\n# selfship mcp\nmcp_servers:\n  selfship:\n    url: \"http://%s/mcp\"\n", mcpAddr)
			data, _ := os.ReadFile(path)
			content := string(data)
			if !contains(content, "selfship mcp") {
				if err := writeAtomic(path, []byte(content+entry), 0o644); err != nil {
					return fmt.Errorf("install hermes mcp: %w", err)
				}
			}
		case "goose":
			home, _ := os.UserHomeDir()
			path := filepath.Join(home, ".config", "goose", "config.yaml")
			entry := fmt.Sprintf("\n# selfship mcp\nextensions:\n  selfship:\n    url: \"http://%s/mcp\"\n", mcpAddr)
			data, _ := os.ReadFile(path)
			content := string(data)
			if !contains(content, "selfship mcp") {
				if err := writeAtomic(path, []byte(content+entry), 0o644); err != nil {
					return fmt.Errorf("install goose mcp: %w", err)
				}
			}
			// OpenHands: no MCP config
		}
	}
	return nil
}

// mergeMCPServer reads a JSON config, merges an mcpServers entry, writes it back.
func mergeMCPServer(path, name string, server map[string]any) error {
	existing := map[string]any{}
	if data, err := os.ReadFile(path); err == nil {
		_ = json.Unmarshal(data, &existing)
	}
	servers, _ := existing["mcpServers"].(map[string]any)
	if servers == nil {
		servers = map[string]any{}
	}
	if cur, ok := servers[name].(map[string]any); ok && mcpEntriesEqual(cur, server) {
		return nil
	}
	servers[name] = server
	existing["mcpServers"] = servers

	data, err := json.MarshalIndent(existing, "", "  ")
	if err != nil {
		return err
	}
	// Rename into place so a client never reads a half-written config. Keep the
	// file's mode: ~/.claude.json is usually private to the user.
	mode := os.FileMode(0o644)
	if info, err := os.Stat(path); err == nil {
		mode = info.Mode().Perm()
	}
	return writeAtomic(path, data, mode)
}

func writeAtomic(path string, data []byte, mode os.FileMode) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".selfship-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmp)
		}
	}()
	if _, err := f.Write(data); err != nil {
		f.Close()
		return err
	}
	if err := f.Chmod(mode); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		return err
	}
	cleanup = false
	return nil
}

func mcpEntriesEqual(current, next map[string]any) bool {
	if len(current) != len(next) {
		return false
	}
	for key, value := range next {
		if fmt.Sprint(current[key]) != fmt.Sprint(value) {
			return false
		}
	}
	return true
}

func contains(s, substr string) bool {
	return len(s) >= len(substr) && (s == substr || (len(s) > 0 && containsStr(s, substr)))
}

func containsStr(s, substr string) bool {
	for i := 0; i <= len(s)-len(substr); i++ {
		if s[i:i+len(substr)] == substr {
			return true
		}
	}
	return false
}

// hookCommand identifies a hook entry by what it runs. A flat entry (Cursor,
// Goose) carries "command" itself; a matcher group (Claude Code, Codex) nests
// {"type", "command"|"url"} objects under "hooks". It returns "" only when the
// entry names nothing it runs.
func hookCommand(entry map[string]any) string {
	if c, ok := entry["command"].(string); ok {
		return c
	}
	nested, ok := entry["hooks"]
	if !ok {
		return ""
	}
	// Entries built in Go hold []map[string]any; decoded ones hold []any.
	var items []any
	if data, err := json.Marshal(nested); err != nil || json.Unmarshal(data, &items) != nil {
		return ""
	}
	parts := make([]string, 0, len(items))
	for _, item := range items {
		m, ok := item.(map[string]any)
		if !ok {
			continue
		}
		if c, ok := m["command"].(string); ok && c != "" {
			parts = append(parts, "command:"+c)
		} else if u, ok := m["url"].(string); ok && u != "" {
			parts = append(parts, "url:"+u)
		}
	}
	if len(parts) == 0 {
		return ""
	}
	matcher, _ := entry["matcher"].(string)
	return "matcher:" + matcher + "\n" + strings.Join(parts, "\n")
}

func containsHookEntry(arr []any, entry map[string]any) bool {
	cmd := hookCommand(entry)
	if cmd == "" {
		return false
	}
	for _, existing := range arr {
		m, ok := existing.(map[string]any)
		if !ok {
			continue
		}
		if hookCommand(m) == cmd {
			return true
		}
	}
	return false
}

func dedupeHookEntries(arr []any) []any {
	if len(arr) < 2 {
		return arr
	}
	seen := make(map[string]bool, len(arr))
	out := make([]any, 0, len(arr))
	for _, existing := range arr {
		m, ok := existing.(map[string]any)
		if !ok {
			out = append(out, existing)
			continue
		}
		cmd := hookCommand(m)
		if cmd == "" {
			// Not ours to judge: keep entries we cannot identify.
			out = append(out, existing)
			continue
		}
		if seen[cmd] {
			continue
		}
		seen[cmd] = true
		out = append(out, existing)
	}
	return out
}

type hermesAllowlist struct {
	Approvals []hermesAllowlistEntry `json:"approvals"`
}

type hermesAllowlistEntry struct {
	Event                 string `json:"event"`
	Command               string `json:"command"`
	ApprovedAt            string `json:"approved_at"`
	ScriptMtimeAtApproval string `json:"script_mtime_at_approval,omitempty"`
}
