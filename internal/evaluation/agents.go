package evaluation

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"gopkg.in/yaml.v3"
	_ "modernc.org/sqlite"

	initpkg "github.com/selfship-ai/selfship/internal/init"
	"github.com/selfship-ai/selfship/pkg/inference"
)

// Agent is an installed agentic system and the models Selfship can see for it.
type Agent struct {
	ID       string
	Name     string
	Models   []string
	Callable bool
	Reason   string
	// Command and Args are the local command Selfship will run. Both are empty
	// when the runtime is an OpenAI-compatible endpoint.
	Command string
	Args    string
}

var agentNames = map[string]string{
	"claude_code": "Claude Code",
	"cursor":      "Cursor",
	"codex":       "Codex",
	"hermes":      "Hermes",
	"goose":       "Goose",
	"openhands":   "OpenHands",
	"opencode":    "OpenCode",
}

var providerKeyEnv = map[string]string{
	"openrouter":     "OPENROUTER_API_KEY",
	"zai":            "ZAI_API_KEY",
	"kimi-coding":    "KIMI_API_KEY",
	"kimi-coding-cn": "KIMI_CN_API_KEY",
	"minimax":        "MINIMAX_API_KEY",
	"minimax-cn":     "MINIMAX_CN_API_KEY",
}

// Agents lists installed tools and the models each one exposes.
// extraModels adds models already seen in Selfship sessions, keyed by tool id.
func Agents(extraModels map[string][]string) []Agent {
	found := initpkg.Discover()
	byID := map[string]Agent{}
	for _, tool := range found {
		agent := inspect(tool)
		agent.Models = mergeModels(agent.Models, extraModels[tool.Name])
		byID[agent.ID] = agent
	}
	out := make([]Agent, 0, len(runtimeOrder))
	for _, id := range runtimeOrder {
		agent, ok := byID[id]
		if !ok {
			agent = inspect(initpkg.Tool{Name: id, HomeDir: agentHome(id)})
			agent.Models = mergeModels(agent.Models, extraModels[id])
		}
		out = append(out, agent)
		delete(byID, id)
	}
	for _, agent := range byID {
		out = append(out, agent)
	}
	return out
}

var runtimeOrder = []string{"cursor", "claude_code", "codex", "hermes", "goose", "openhands", "opencode"}

// Find returns one installed agent by id.
func Find(id string, extraModels map[string][]string) (Agent, bool) {
	for _, agent := range Agents(extraModels) {
		if agent.ID == id {
			return agent, true
		}
	}
	return Agent{}, false
}

// Resolve turns the saved choice into an inference client config.
// It does not fall back to OPENAI_API_KEY or any built-in model.
func Resolve(s Settings) (inference.Config, error) {
	switch s.Mode {
	case ModeTool:
		if s.Tool == "custom" {
			return resolveCustom(s)
		}
		return resolveTool(s.Tool, s.Model)
	case ModeOpenAI:
		return resolveOpenAI(s.OpenAI)
	default:
		return inference.Config{}, fmt.Errorf("evaluation model is not configured")
	}
}

func resolveOpenAI(cfg OpenAIConfig) (inference.Config, error) {
	base, err := normalizeBaseURL(cfg.BaseURL)
	if err != nil {
		return inference.Config{}, err
	}
	model := strings.TrimSpace(cfg.Model)
	if model == "" {
		return inference.Config{}, fmt.Errorf("choose a model for the endpoint")
	}
	path := cfg.APIKeyFile
	if path == "" {
		path = DefaultKeyFile()
	}
	key, err := ReadAPIKey(path)
	if err != nil {
		return inference.Config{}, err
	}
	if key == "" {
		return inference.Config{}, fmt.Errorf("add an API key for the endpoint")
	}
	return inference.Config{BaseURL: base, APIKey: key, ChatModel: model}, nil
}

func resolveTool(id, model string) (inference.Config, error) {
	model = strings.TrimSpace(model)
	if id == "" || model == "" {
		return inference.Config{}, fmt.Errorf("choose an installed agent and a model")
	}
	agent, ok := Find(id, nil)
	if !ok {
		return inference.Config{}, fmt.Errorf("%s is not installed", display(id))
	}
	if !agent.Callable {
		if agent.Reason != "" {
			return inference.Config{}, fmt.Errorf("%s", agent.Reason)
		}
		return inference.Config{}, fmt.Errorf("%s is not available as a runtime", display(id))
	}
	switch id {
	case "cursor":
		bin, args, env, ok := acpCommand(id)
		if !ok {
			return inference.Config{}, fmt.Errorf("%s", agent.Reason)
		}
		env, err := withAgentAuth(id, env)
		if err != nil {
			return inference.Config{}, err
		}
		return resolveACP(bin, args, model, env)
	case "claude_code":
		if bin, args, env, ok := acpCommand(id); ok {
			env, err := withAgentAuth(id, env)
			if err != nil {
				return inference.Config{}, err
			}
			return resolveACP(bin, args, model, env)
		}
		return resolveCLI(id, model)
	case "hermes":
		if bin, args, env, ok := acpCommand(id); ok {
			return resolveACP(bin, args, model, env)
		}
		return resolveHermes(agentHome(id), model)
	case "codex":
		if _, _, key := codexView(agentHome(id)); key != "" {
			return resolveCodex(agentHome(id), model)
		}
		if bin, args, env, ok := acpCommand(id); ok {
			return resolveACP(bin, args, model, env)
		}
		return resolveCLI(id, model)
	case "opencode":
		bin, args, env, ok := acpCommand(id)
		if !ok {
			return inference.Config{}, fmt.Errorf("%s", agent.Reason)
		}
		return resolveACP(bin, args, model, env)
	case "goose":
		if bin, args, env, ok := acpCommand(id); ok {
			return resolveACP(bin, args, model, env)
		}
		fallthrough
	case "openhands":
		base, _, key := scanEndpoint(configFile(id, agentHome(id)))
		if base == "" || key == "" {
			return inference.Config{}, fmt.Errorf("%s", agent.Reason)
		}
		base, err := normalizeBaseURL(base)
		if err != nil {
			return inference.Config{}, err
		}
		return inference.Config{BaseURL: base, APIKey: key, ChatModel: model}, nil
	default:
		if agent.Reason != "" {
			return inference.Config{}, fmt.Errorf("%s", agent.Reason)
		}
		return inference.Config{}, fmt.Errorf("%s does not expose a completions API Selfship can call", display(id))
	}
}

func inspect(tool initpkg.Tool) Agent {
	agent := Agent{ID: tool.Name, Name: display(tool.Name)}
	switch tool.Name {
	case "hermes":
		def, models, base, provider, key := hermesView(tool.HomeDir)
		agent.Models = mergeModels(nil, models)
		if def != "" {
			agent.Models = mergeModels([]string{def}, agent.Models)
		}
		if bin, args, _, ok := acpCommand("hermes"); ok {
			agent.Callable = true
			noteCommand(&agent, bin, args)
			agent.Reason = "Uses Hermes over ACP (hermes-acp). Configured MCP servers are not started for this call."
		} else if base != "" && key != "" {
			agent.Callable = true
			agent.Reason = fmt.Sprintf("Uses the %s endpoint configured for Hermes.", provider)
		} else if provider != "" {
			agent.Reason = fmt.Sprintf("Hermes provider %s has no API key in ~/.hermes/.env.", provider)
		} else {
			agent.Reason = "Hermes has no ACP command and no OpenAI-compatible endpoint configured."
			noteCommand(&agent, "hermes-acp", nil)
		}
	case "codex":
		model, extra, key := codexView(tool.HomeDir)
		agent.Models = mergeModels(nil, extra)
		if model != "" {
			agent.Models = mergeModels([]string{model}, agent.Models)
		}
		if key != "" {
			agent.Callable = true
			agent.Reason = "Uses the OpenAI API key in the Codex auth file."
		} else if bin, args, _, ok := acpCommand("codex"); ok {
			agent.Callable = true
			noteCommand(&agent, bin, args)
			agent.Reason = "Uses the Codex ACP adapter (codex-acp)."
		} else if bin, err := cliBinary("codex"); err == nil {
			agent.Callable = true
			noteCommand(&agent, bin, []string{"exec", "--sandbox", "read-only", "--ephemeral"})
			agent.Reason = "Uses the Codex CLI with your ChatGPT login, in a read-only sandbox."
		} else {
			agent.Reason = "Codex is signed in with ChatGPT. Install the codex command, or add an OpenAI API key to ~/.codex/auth.json."
			noteCommand(&agent, "codex-acp", nil)
		}
	case "claude_code":
		if model := claudeModel(filepath.Join(tool.HomeDir, "settings.json")); model != "" {
			agent.Models = []string{model}
		}
		if bin, args, _, ok := acpCommand("claude_code"); ok {
			agent.Callable = true
			noteCommand(&agent, bin, args)
			agent.Reason = "Uses the Claude Code ACP adapter. Selfship signs in with the setup token stored in ~/.selfship/sship-oss/evaluation_claude_key."
		} else if bin, err := cliBinary("claude_code"); err == nil {
			agent.Callable = true
			noteCommand(&agent, bin, []string{"-p", "--tools", `""`})
			agent.Reason = "Uses the Claude Code CLI with tools and hooks turned off. Selfship signs in with the setup token stored in ~/.selfship/sship-oss/evaluation_claude_key."
		} else {
			agent.Reason = "Claude Code is installed, and the claude command is not on PATH."
			noteCommand(&agent, "claude", []string{"-p", "--tools", `""`})
		}
	case "cursor":
		if bin, args, _, ok := acpCommand("cursor"); ok {
			agent.Callable = true
			noteCommand(&agent, bin, args)
			agent.Reason = "Uses the Cursor agent over ACP (cursor-agent acp). Selfship signs in with the API key stored in ~/.selfship/sship-oss/evaluation_cursor_key. Selfship does not give it files or a terminal."
		} else {
			agent.Reason = "Cursor is installed, and the agent command is not on PATH."
			noteCommand(&agent, "cursor-agent", []string{"acp"})
		}
	case "opencode":
		if bin, args, _, ok := acpCommand("opencode"); ok {
			agent.Callable = true
			noteCommand(&agent, bin, args)
			agent.Reason = "Uses OpenCode over ACP (opencode acp)."
		} else {
			agent.Reason = "OpenCode is not on PATH. The command is opencode acp."
			noteCommand(&agent, "opencode", []string{"acp"})
		}
	case "goose":
		base, model, key := scanEndpoint(configFile(tool.Name, tool.HomeDir))
		if model != "" {
			agent.Models = []string{model}
		}
		if bin, args, _, ok := acpCommand("goose"); ok {
			agent.Callable = true
			noteCommand(&agent, bin, args)
			agent.Reason = "Uses Goose over ACP (goose acp)."
		} else if base != "" && key != "" {
			agent.Callable = true
			agent.Reason = "Uses the OpenAI-compatible endpoint in the Goose config."
		} else {
			agent.Reason = "Goose is not on PATH and has no OpenAI-compatible endpoint in its config."
			noteCommand(&agent, "goose", []string{"acp"})
		}
	default:
		base, model, key := scanEndpoint(configFile(tool.Name, tool.HomeDir))
		if model != "" {
			agent.Models = []string{model}
		}
		agent.Callable = base != "" && key != ""
		if agent.Callable {
			agent.Reason = fmt.Sprintf("Uses the OpenAI-compatible endpoint in the %s config.", agent.Name)
		} else if _, err := lookPath(tool.Name); err == nil {
			agent.Reason = fmt.Sprintf("%s can run from the command line, and that mode executes tools with approvals turned off. Add an OpenAI-compatible endpoint and API key in its config, or choose the endpoint option.", agent.Name)
		} else {
			agent.Reason = fmt.Sprintf("%s has no OpenAI-compatible endpoint and API key in its config.", agent.Name)
		}
	}
	return agent
}

func noteCommand(agent *Agent, bin string, args []string) {
	agent.Command = filepath.Base(bin)
	agent.Args = strings.Join(args, " ")
}

func hermesView(home string) (def string, models []string, base, provider, key string) {
	var doc struct {
		Model struct {
			Default  string `yaml:"default"`
			Provider string `yaml:"provider"`
			BaseURL  string `yaml:"base_url"`
		} `yaml:"model"`
	}
	b, err := os.ReadFile(filepath.Join(home, "config.yaml"))
	if err == nil {
		_ = yaml.Unmarshal(b, &doc)
	}
	def = strings.TrimSpace(doc.Model.Default)
	provider = strings.TrimSpace(doc.Model.Provider)
	base = strings.TrimSpace(doc.Model.BaseURL)
	if base == "" && provider == "openrouter" {
		base = "https://openrouter.ai/api/v1"
	}
	envName := providerKeyEnv[provider]
	if envName == "" && provider != "" {
		envName = strings.ToUpper(strings.ReplaceAll(provider, "-", "_")) + "_API_KEY"
	}
	if envName != "" {
		key = envValue(filepath.Join(home, ".env"), envName)
	}
	models = distinctColumn(filepath.Join(home, "state.db"), `SELECT model FROM sessions WHERE model IS NOT NULL AND trim(model) != '' GROUP BY model ORDER BY COUNT(*) DESC LIMIT 50`)
	return def, models, base, provider, key
}

func resolveHermes(home, model string) (inference.Config, error) {
	_, _, base, provider, key := hermesView(home)
	if base == "" || key == "" {
		if provider == "" {
			return inference.Config{}, fmt.Errorf("Hermes has no OpenAI-compatible endpoint configured")
		}
		return inference.Config{}, fmt.Errorf("Hermes provider %s has no API key in ~/.hermes/.env", provider)
	}
	base, err := normalizeBaseURL(base)
	if err != nil {
		return inference.Config{}, err
	}
	return inference.Config{BaseURL: base, APIKey: key, ChatModel: model}, nil
}

func codexView(home string) (model string, extra []string, key string) {
	b, err := os.ReadFile(filepath.Join(home, "config.toml"))
	if err == nil {
		model, extra = parseCodexModels(string(b))
	}
	key = codexAPIKey(filepath.Join(home, "auth.json"))
	return model, extra, key
}

func resolveCodex(home, model string) (inference.Config, error) {
	_, _, key := codexView(home)
	if key == "" {
		return inference.Config{}, fmt.Errorf("Codex is signed in with ChatGPT. Selfship can use it when ~/.codex/auth.json contains an OpenAI API key")
	}
	return inference.Config{BaseURL: "https://api.openai.com/v1", APIKey: key, ChatModel: model}, nil
}

func parseCodexModels(text string) (primary string, extra []string) {
	section := ""
	for _, line := range strings.Split(text, "\n") {
		trim := strings.TrimSpace(line)
		if trim == "" || strings.HasPrefix(trim, "#") {
			continue
		}
		if strings.HasPrefix(trim, "[") && strings.HasSuffix(trim, "]") {
			section = trim
			continue
		}
		if section == "" && strings.HasPrefix(trim, "model") {
			if v, ok := tomlString(trim); ok && primary == "" {
				primary = v
			}
			continue
		}
		if section == `[tui.model_availability_nux]` {
			name := strings.Trim(strings.SplitN(trim, "=", 2)[0], ` "'`)
			if name != "" {
				extra = append(extra, name)
			}
		}
	}
	return primary, extra
}

func tomlString(line string) (string, bool) {
	parts := strings.SplitN(line, "=", 2)
	if len(parts) != 2 || strings.TrimSpace(parts[0]) != "model" {
		return "", false
	}
	v := strings.TrimSpace(parts[1])
	v = strings.Trim(v, `"'`)
	return v, v != ""
}

func codexAPIKey(path string) string {
	b, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	var doc struct {
		Key *string `json:"OPENAI_API_KEY"`
	}
	if err := json.Unmarshal(b, &doc); err != nil || doc.Key == nil {
		return ""
	}
	return strings.TrimSpace(*doc.Key)
}

func claudeModel(path string) string {
	b, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	var doc struct {
		Model string `json:"model"`
	}
	if err := json.Unmarshal(b, &doc); err != nil {
		return ""
	}
	return strings.TrimSpace(doc.Model)
}

func configFile(tool, home string) string {
	switch tool {
	case "goose":
		return filepath.Join(home, "config.yaml")
	case "openhands":
		return filepath.Join(home, "config.toml")
	default:
		return ""
	}
}

func scanEndpoint(path string) (baseURL, model, apiKey string) {
	if path == "" {
		return "", "", ""
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return "", "", ""
	}
	var root yaml.Node
	if err := yaml.Unmarshal(b, &root); err != nil || len(root.Content) == 0 {
		return lineScanEndpoint(string(b))
	}
	var foundBase, foundModel, foundKey string
	var walk func(*yaml.Node)
	walk = func(n *yaml.Node) {
		if n == nil || foundBase != "" && foundKey != "" && foundModel != "" {
			return
		}
		if n.Kind == yaml.DocumentNode {
			for _, c := range n.Content {
				walk(c)
			}
			return
		}
		if n.Kind != yaml.MappingNode {
			return
		}
		vals := map[string]string{}
		for i := 0; i+1 < len(n.Content); i += 2 {
			k := n.Content[i].Value
			v := n.Content[i+1]
			if v.Kind == yaml.ScalarNode {
				vals[k] = strings.TrimSpace(v.Value)
			} else {
				walk(v)
			}
		}
		base := firstNonEmpty(vals["base_url"], vals["baseURL"])
		model := firstNonEmpty(vals["model"], vals["default"])
		key := vals["api_key"]
		if base != "" && key != "" && foundBase == "" {
			foundBase, foundModel, foundKey = base, model, key
		}
	}
	walk(&root)
	if foundBase != "" && foundKey != "" {
		return foundBase, foundModel, foundKey
	}
	// TOML configs (OpenHands) and flat yaml still carry the same three keys.
	return lineScanEndpoint(string(b))
}

func lineScanEndpoint(text string) (baseURL, model, apiKey string) {
	for _, line := range strings.Split(text, "\n") {
		trim := strings.TrimSpace(line)
		if trim == "" || strings.HasPrefix(trim, "#") {
			continue
		}
		key, val, ok := splitAssign(trim)
		if !ok || val == "" {
			continue
		}
		switch key {
		case "base_url", "baseURL":
			if baseURL == "" {
				baseURL = val
			}
		case "model":
			if model == "" {
				model = val
			}
		case "api_key":
			if apiKey == "" {
				apiKey = val
			}
		}
	}
	return baseURL, model, apiKey
}

func splitAssign(line string) (key, val string, ok bool) {
	eq := strings.Index(line, "=")
	colon := strings.Index(line, ":")
	sep := -1
	switch {
	case eq >= 0 && (colon < 0 || eq < colon):
		sep = eq
	case colon >= 0:
		sep = colon
	default:
		return "", "", false
	}
	key = strings.Trim(strings.TrimSpace(line[:sep]), `"'`)
	val = strings.TrimSpace(line[sep+1:])
	if len(val) >= 2 && (val[0] == '"' || val[0] == '\'') {
		if end := strings.IndexByte(val[1:], val[0]); end >= 0 {
			val = val[1 : 1+end]
		}
	} else {
		val = strings.Trim(val, `"'`)
	}
	return key, val, key != ""
}

func distinctColumn(dbPath, query string) []string {
	if _, err := os.Stat(dbPath); err != nil {
		return nil
	}
	db, err := sql.Open("sqlite", fmt.Sprintf("file:%s?mode=ro", dbPath))
	if err != nil {
		return nil
	}
	defer db.Close()
	rows, err := db.Query(query)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var v string
		if err := rows.Scan(&v); err != nil {
			continue
		}
		v = strings.TrimSpace(v)
		if v != "" {
			out = append(out, v)
		}
	}
	return out
}

func envValue(path, key string) string {
	b, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	prefix := key + "="
	for _, line := range strings.Split(string(b), "\n") {
		trim := strings.TrimSpace(line)
		if trim == "" || strings.HasPrefix(trim, "#") {
			continue
		}
		trim = strings.TrimPrefix(trim, "export ")
		if !strings.HasPrefix(trim, prefix) {
			continue
		}
		val := strings.TrimSpace(strings.TrimPrefix(trim, prefix))
		return strings.Trim(val, `"'`)
	}
	return ""
}

func agentHome(id string) string {
	for _, tool := range initpkg.Discover() {
		if tool.Name == id {
			return tool.HomeDir
		}
	}
	return ""
}

func display(id string) string {
	if name := agentNames[id]; name != "" {
		return name
	}
	return id
}

func mergeModels(base, extra []string) []string {
	seen := map[string]bool{}
	var out []string
	add := func(list []string) {
		for _, m := range list {
			m = strings.TrimSpace(m)
			if m == "" || seen[m] {
				continue
			}
			seen[m] = true
			out = append(out, m)
		}
	}
	add(base)
	add(extra)
	return out
}

// NormalizeBaseURL accepts an http(s) endpoint and drops a trailing slash.
func NormalizeBaseURL(raw string) (string, error) {
	return normalizeBaseURL(raw)
}

func normalizeBaseURL(raw string) (string, error) {
	raw = strings.TrimRight(strings.TrimSpace(raw), "/")
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return "", fmt.Errorf("enter an http(s) endpoint URL")
	}
	return raw, nil
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}
