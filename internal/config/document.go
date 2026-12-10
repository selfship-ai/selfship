package config

import (
	"bytes"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"
)

// ToolConfig is one agent entry under tools: in config.yml.
type ToolConfig struct {
	Name     string
	Enabled  bool
	Home     string
	HookType string
}

// Document is the editable contents of ~/.selfship/sship-oss/config.yml.
// Secrets (API keys, SELFSHIP_TOKEN) are not part of it.
type Document struct {
	Version       int
	WebServerAddr string
	DataDir       string
	MCPAddr       string
	LogJSON       bool
	Tools         []ToolConfig
	// UpdateMode is auto or off. Off still checks for releases and reports
	// them; selfship update installs one.
	UpdateMode string
	// UpdateInterval is how often the daemon checks: 1h or 24h.
	UpdateInterval string
}

// Update modes and intervals config.yml accepts under update:.
const (
	UpdateAuto = "auto"
	UpdateOff  = "off"

	UpdateHourly = "1h"
	UpdateDaily  = "24h"
)

// ValidUpdateMode reports whether mode can be stored as update.mode.
func ValidUpdateMode(mode string) bool { return mode == UpdateAuto || mode == UpdateOff }

// ValidUpdateInterval reports whether s can be stored as update.interval.
func ValidUpdateInterval(s string) bool { return s == UpdateHourly || s == UpdateDaily }

// DefaultDocument is the file the settings page shows when config.yml is missing.
func DefaultDocument() Document {
	cfg := Default()
	return Document{
		Version:        1,
		WebServerAddr:  cfg.WebServerAddr,
		DataDir:        cfg.DataDir,
		MCPAddr:        cfg.MCPAddr,
		UpdateMode:     cfg.UpdateMode,
		UpdateInterval: cfg.UpdateInterval,
	}
}

// Config is the runtime view of this document.
func (d Document) Config() Config {
	cfg := Default()
	if d.WebServerAddr != "" {
		cfg.WebServerAddr = d.WebServerAddr
	}
	if d.MCPAddr != "" {
		cfg.MCPAddr = d.MCPAddr
	}
	if d.DataDir != "" {
		cfg.DataDir = d.DataDir
	}
	cfg.LogJSON = d.LogJSON
	if ValidUpdateMode(d.UpdateMode) {
		cfg.UpdateMode = d.UpdateMode
	}
	if ValidUpdateInterval(d.UpdateInterval) {
		cfg.UpdateInterval = d.UpdateInterval
	}
	return cfg
}

// Validate checks the values the settings page is allowed to store.
func (d Document) Validate() error {
	if _, _, err := net.SplitHostPort(strings.TrimSpace(d.WebServerAddr)); err != nil {
		return fmt.Errorf("web server address must be host:port")
	}
	if _, _, err := net.SplitHostPort(strings.TrimSpace(d.MCPAddr)); err != nil {
		return fmt.Errorf("MCP address must be host:port")
	}
	if strings.TrimSpace(d.DataDir) == "" {
		return fmt.Errorf("data directory is required")
	}
	if !ValidUpdateMode(d.UpdateMode) {
		return fmt.Errorf("update mode must be %s or %s", UpdateAuto, UpdateOff)
	}
	if !ValidUpdateInterval(d.UpdateInterval) {
		return fmt.Errorf("update interval must be %s or %s", UpdateHourly, UpdateDaily)
	}
	for _, tool := range d.Tools {
		if !ValidToolName(tool.Name) {
			return fmt.Errorf("unknown tool %q", tool.Name)
		}
		if !ValidHookType(tool.HookType) {
			return fmt.Errorf("hook type for %s must be letters, digits, '_' or '-'", tool.Name)
		}
	}
	return nil
}

// ValidToolName reports whether name can be a tools: key.
func ValidToolName(name string) bool {
	if name == "" || len(name) > 64 {
		return false
	}
	for i, r := range name {
		switch {
		case r >= 'a' && r <= 'z':
		case i > 0 && r >= '0' && r <= '9':
		case i > 0 && r == '_':
		default:
			return false
		}
	}
	return true
}

// ValidHookType reports whether a hook_type value can be written back.
func ValidHookType(s string) bool {
	if s == "" || len(s) > 32 {
		return false
	}
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z':
		case r >= '0' && r <= '9':
		case r == '_' || r == '-':
		default:
			return false
		}
	}
	return true
}

// LoadDocument reads config.yml. A missing file is DefaultDocument.
func LoadDocument(path string) (Document, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return DefaultDocument(), nil
		}
		return Document{}, err
	}
	return parseDocument(b)
}

// SaveDocument merges doc into path and leaves unknown keys in place.
// evaluation replaces the evaluation: section when non-nil.
func SaveDocument(path string, doc Document, evaluation *yaml.Node) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	var root yaml.Node
	b, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	if len(bytes.TrimSpace(b)) > 0 {
		if err := yaml.Unmarshal(b, &root); err != nil {
			return err
		}
	}
	mapping := mappingDoc(&root)
	if doc.Version <= 0 {
		doc.Version = 1
	}
	setInt(mapping, "version", doc.Version)

	web := ensureMap(mapping, "webserver")
	setScalar(web, "addr", doc.WebServerAddr)
	setScalar(web, "data_dir", doc.DataDir)
	mcp := ensureMap(mapping, "mcp")
	setScalar(mcp, "addr", doc.MCPAddr)
	deleteKey(mapping, "webserver_addr")
	deleteKey(mapping, "mcp_addr")
	deleteKey(mapping, "data_dir")

	if len(doc.Tools) > 0 {
		tools := ensureMap(mapping, "tools")
		for _, tool := range doc.Tools {
			if !ValidToolName(tool.Name) {
				continue
			}
			entry := ensureMap(tools, tool.Name)
			setBool(entry, "enabled", tool.Enabled)
			setScalar(entry, "home", tool.Home)
			setScalar(entry, "hook_type", tool.HookType)
		}
	}

	setBool(mapping, "log_json", doc.LogJSON)
	if ValidUpdateMode(doc.UpdateMode) || ValidUpdateInterval(doc.UpdateInterval) {
		update := ensureMap(mapping, "update")
		if ValidUpdateMode(doc.UpdateMode) {
			setScalar(update, "mode", doc.UpdateMode)
		}
		if ValidUpdateInterval(doc.UpdateInterval) {
			setScalar(update, "interval", doc.UpdateInterval)
		}
	}
	deleteKey(mapping, "learn_enabled")
	deleteKey(mapping, "retrieval_enabled")
	deleteKey(mapping, "promotion_enabled")
	deleteKey(mapping, "export_enabled")
	deleteKey(mapping, "evidence_enabled")
	deleteKey(mapping, "github")
	deleteKey(mapping, "obsidian_vault")

	if evaluation != nil {
		setNode(mapping, "evaluation", unwrapEncoded(evaluation))
	}
	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(&root); err != nil {
		return err
	}
	if err := enc.Close(); err != nil {
		return err
	}
	return writeAtomic(path, buf.Bytes(), 0o644)
}

func parseDocument(b []byte) (Document, error) {
	doc := DefaultDocument()
	if len(bytes.TrimSpace(b)) == 0 {
		return doc, nil
	}
	var fc fileConfig
	if err := yaml.Unmarshal(b, &fc); err != nil {
		return Document{}, err
	}
	var root yaml.Node
	if err := yaml.Unmarshal(b, &root); err != nil {
		return Document{}, err
	}
	if fc.Version > 0 {
		doc.Version = fc.Version
	}
	if fc.WebServer.Addr != "" {
		doc.WebServerAddr = fc.WebServer.Addr
	} else if fc.WebServerAddr != "" {
		doc.WebServerAddr = fc.WebServerAddr
	}
	if fc.WebServer.DataDir != "" {
		doc.DataDir = fc.WebServer.DataDir
	} else if fc.DataDir != "" {
		doc.DataDir = fc.DataDir
	}
	if fc.MCP.Addr != "" {
		doc.MCPAddr = fc.MCP.Addr
	} else if fc.MCPAddr != "" {
		doc.MCPAddr = fc.MCPAddr
	}
	// 8787/8788 are the retired defaults. selfship start rewrites them in the file;
	// reading them as the current ports keeps a not-yet-rewritten file from
	// binding the old listeners.
	doc.WebServerAddr = canonicalListener(doc.WebServerAddr, "127.0.0.1:8787", "127.0.0.1:45117")
	doc.MCPAddr = canonicalListener(doc.MCPAddr, "127.0.0.1:8788", "127.0.0.1:45118")
	doc.LogJSON = fc.LogJSON
	// An unknown value is kept so the settings page shows what the file says
	// and refuses to save it; Config() reads it as the default.
	if v := strings.ToLower(strings.TrimSpace(fc.Update.Mode)); v != "" {
		doc.UpdateMode = v
	}
	if v := strings.ToLower(strings.TrimSpace(fc.Update.Interval)); v != "" {
		doc.UpdateInterval = v
	}
	doc.Tools = toolsFromNode(&root)
	return doc, nil
}

func toolsFromNode(root *yaml.Node) []ToolConfig {
	tools := mapValue(mappingDoc(root), "tools")
	if tools == nil || tools.Kind != yaml.MappingNode {
		return nil
	}
	var out []ToolConfig
	for i := 0; i+1 < len(tools.Content); i += 2 {
		name := tools.Content[i].Value
		body := tools.Content[i+1]
		if !ValidToolName(name) || body.Kind != yaml.MappingNode {
			continue
		}
		out = append(out, ToolConfig{
			Name:     name,
			Enabled:  yamlBool(scalarValue(body, "enabled")),
			Home:     scalarValue(body, "home"),
			HookType: scalarValue(body, "hook_type"),
		})
	}
	return out
}

func mappingDoc(root *yaml.Node) *yaml.Node {
	if root.Kind != yaml.DocumentNode || len(root.Content) == 0 {
		root.Kind = yaml.DocumentNode
		root.Content = []*yaml.Node{{Kind: yaml.MappingNode, Tag: "!!map"}}
	}
	doc := root.Content[0]
	if doc.Kind != yaml.MappingNode {
		*doc = yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
	}
	return doc
}

func mapValue(mapNode *yaml.Node, key string) *yaml.Node {
	if mapNode == nil || mapNode.Kind != yaml.MappingNode {
		return nil
	}
	for i := 0; i+1 < len(mapNode.Content); i += 2 {
		if mapNode.Content[i].Value == key {
			return mapNode.Content[i+1]
		}
	}
	return nil
}

func canonicalListener(addr, legacy, current string) string {
	if strings.TrimSpace(addr) == legacy {
		return current
	}
	return addr
}

func yamlBool(v string) bool {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "1", "t", "true", "y", "yes", "on":
		return true
	default:
		return false
	}
}

func scalarValue(mapNode *yaml.Node, key string) string {
	n := mapValue(mapNode, key)
	if n == nil || n.Kind != yaml.ScalarNode {
		return ""
	}
	return n.Value
}

func ensureMap(parent *yaml.Node, key string) *yaml.Node {
	if n := mapValue(parent, key); n != nil && n.Kind == yaml.MappingNode {
		return n
	}
	n := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
	setNode(parent, key, n)
	return n
}

func setNode(mapNode *yaml.Node, key string, val *yaml.Node) {
	for i := 0; i+1 < len(mapNode.Content); i += 2 {
		if mapNode.Content[i].Value == key {
			mapNode.Content[i+1] = val
			return
		}
	}
	mapNode.Content = append(mapNode.Content,
		&yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: key},
		val,
	)
}

func setScalar(mapNode *yaml.Node, key, value string) {
	if n := mapValue(mapNode, key); n != nil && n.Kind == yaml.ScalarNode {
		n.Tag = "!!str"
		n.Value = value
		return
	}
	setNode(mapNode, key, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: value})
}

func setInt(mapNode *yaml.Node, key string, value int) {
	text := strconv.Itoa(value)
	if n := mapValue(mapNode, key); n != nil && n.Kind == yaml.ScalarNode {
		n.Tag = "!!int"
		n.Value = text
		return
	}
	setNode(mapNode, key, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!int", Value: text})
}

func setBool(mapNode *yaml.Node, key string, value bool) {
	text := "false"
	if value {
		text = "true"
	}
	if n := mapValue(mapNode, key); n != nil && n.Kind == yaml.ScalarNode {
		n.Tag = "!!bool"
		n.Value = text
		return
	}
	setNode(mapNode, key, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!bool", Value: text})
}

func deleteKey(mapNode *yaml.Node, key string) {
	for i := 0; i+1 < len(mapNode.Content); i += 2 {
		if mapNode.Content[i].Value == key {
			mapNode.Content = append(mapNode.Content[:i], mapNode.Content[i+2:]...)
			return
		}
	}
}

func unwrapEncoded(n *yaml.Node) *yaml.Node {
	if n != nil && n.Kind == yaml.DocumentNode && len(n.Content) > 0 {
		return n.Content[0]
	}
	return n
}

func writeAtomic(path string, data []byte, mode os.FileMode) error {
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, mode); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}
