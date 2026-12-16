package main

import (
	"bufio"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/selfship-ai/selfship/internal/apphome"

	"github.com/selfship-ai/selfship/internal/config"
	"github.com/selfship-ai/selfship/internal/evaluation"
	"github.com/selfship-ai/selfship/internal/ingestkey"
	initpkg "github.com/selfship-ai/selfship/internal/init"
	"github.com/selfship-ai/selfship/internal/version"
	"github.com/selfship-ai/selfship/pkg/extract"
	"github.com/selfship-ai/selfship/pkg/hermes"
	"github.com/selfship-ai/selfship/pkg/storage"
	"github.com/selfship-ai/selfship/pkg/sync/cursor"
)

func main() {
	if len(os.Args) < 2 {
		usage()
		os.Exit(2)
	}

	switch os.Args[1] {
	case "version", "help", "-h", "--help", "uninstall":
	default:
		// Before anything reads ~/.selfship/sship-oss, move an install from before the rename.
		migrateLegacyInstall()
	}

	switch os.Args[1] {
	case "init":
		os.Exit(runInit())
	case "start":
		os.Exit(runStart())
	case "run":
		os.Exit(runService())
	case "dev":
		os.Exit(runDev())
	case "stop":
		os.Exit(runStop())
	case "uninstall":
		os.Exit(runUninstall())
	case "status":
		os.Exit(runStatus())
	case "sync":
		os.Exit(runSync())
	case "analyse", "analyze":
		os.Exit(runAnalyse())
	case "ingest-key":
		os.Exit(runIngestKey())
	case "update":
		os.Exit(runUpdate())
	case "version":
		fmt.Printf("selfship %s (commit %s, built %s)\n", version.Version, version.Commit, version.Date)
	case "help", "-h", "--help":
		usage()
	default:
		fmt.Fprintf(os.Stderr, "unknown command %q\n\n", os.Args[1])
		usage()
		os.Exit(2)
	}
}

func usage() {
	fmt.Fprintf(os.Stderr, `selfship — local agent chat capture daemon

Usage:
  selfship init     Discover tools, install hooks, write config, and import previous chats
  selfship start    Start the daemon in the background, and start it on boot
  selfship dev      Run in this terminal against ~/.selfship/sship-oss, without the boot service
  selfship stop      Stop the daemon until the next boot or selfship start
  selfship uninstall Remove the boot service, hooks, data, and the selfship command
  selfship status    Check daemon health
  selfship sync     Backfill sessions from tool stores
                 --rebuild   delete stored messages and re-read each tool's local store
                 --tool NAME limit sync or rebuild to one tool
  selfship analyse  Look at your chats now and propose skills
  selfship ingest-key Print the key cloud sessions use to post to this daemon
                 --rotate    replace the key; bridges using the old one stop working
  selfship update   Install the latest release now and restart the daemon
                 --check     only say whether a newer release exists
  selfship version  Print version info

Flags (for start):
  -webserver-addr ADDR   Webserver listen address (default 127.0.0.1:45117)
  -mcp-addr ADDR         MCP listen address (default 127.0.0.1:45118)
  -data-dir DIR          Data directory (default ~/.selfship/sship-oss/ingest_data)
  -log-json              Emit structured JSON logs
  -insecure-allow-remote Allow non-loopback binds
`)
}

func runInit() int {
	fmt.Println("selfship init — discovering installed tools...")

	tools := initpkg.Discover()
	if len(tools) == 0 {
		fmt.Println("No supported tools found. Install at least one of: Claude Code, Cursor, Codex, Hermes, Goose, OpenHands")
		return 1
	}

	fmt.Println("\nDiscovered tools:")
	for i, t := range tools {
		fmt.Printf("  [%d] %-15s %s  (hook: %s)\n", i+1, t.Name, t.HomeDir, t.HookType)
	}

	reader := bufio.NewReader(os.Stdin)
	fmt.Print("\nConfigure all discovered tools? (Y/n): ")
	input, _ := reader.ReadString('\n')
	input = trim(input)
	if input == "n" || input == "N" {
		fmt.Print("Enter tool numbers to skip (comma-separated, e.g. 3,5): ")
		skipInput, _ := reader.ReadString('\n')
		skipSet := parseNums(skipInput)
		for i := range tools {
			if skipSet[i+1] {
				tools[i].Enabled = false
				fmt.Printf("  Skipping: %s\n", tools[i].Name)
			}
		}
	}

	enabledTools := []initpkg.Tool{}
	for _, t := range tools {
		if t.Enabled {
			enabledTools = append(enabledTools, t)
		}
	}
	if len(enabledTools) == 0 {
		fmt.Println("No tools selected. Nothing to do.")
		return 0
	}

	home, _ := os.UserHomeDir()
	webserverAddr := "127.0.0.1:45117"
	mcpAddr := "127.0.0.1:45118"
	dataDir := apphome.In(home, "ingest_data")
	bridgePath := apphome.In(home, "hooks", "selfship-bridge")

	fmt.Println("\nInstalling hooks...")
	if err := initpkg.InstallHooks(enabledTools, webserverAddr, bridgePath); err != nil {
		fmt.Fprintf(os.Stderr, "Error installing hooks: %v\n", err)
		return 1
	}
	fmt.Println("  Hooks installed.")
	promptClaudeTelemetry(reader, enabledTools, webserverAddr)

	fmt.Println("Writing config...")
	prevEval, _ := evaluation.Load()
	if err := initpkg.WriteConfig(enabledTools, webserverAddr, mcpAddr, dataDir); err != nil {
		fmt.Fprintf(os.Stderr, "Error writing config: %v\n", err)
		return 1
	}
	if err := promptEvaluation(reader, dataDir, prevEval); err != nil {
		fmt.Fprintf(os.Stderr, "Error saving evaluation model: %v\n", err)
		return 1
	}
	fmt.Printf("  Config written to ~/.selfship/sship-oss/config.yml\n")

	// Tool clients connect as soon as their MCP config changes. Write those
	// entries only after the server is answering, so the first connection works.
	installed, err := initpkg.InstallMCPWhenListening(mcpAddr, enabledTools, 2*time.Second)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error installing MCP config: %v\n", err)
		return 1
	}
	if !installed {
		fmt.Println("\nHooks and config are in place.")
		fmt.Println("MCP entries are written after selfship is running, so clients do not connect early.")
		fmt.Println("Run 'selfship start'. It adds those entries once the server is up.")
	} else {
		fmt.Println("  MCP entries installed.")
	}
	if promptImportPrevious(reader) {
		importPreviousChats(dataDir, enabledTools)
	} else {
		fmt.Println("Previous chats were not imported.")
	}
	if installed {
		fmt.Println("\nInit complete.")
	}
	return 0
}

// promptClaudeTelemetry offers to send Claude Code's OpenTelemetry events to
// the daemon, which adds who ran each session, its cost and its tokens. It
// asks only at a terminal; a no is remembered so selfship start does not ask
// again. A failure is reported and the command carries on: hooks already
// capture chats.
func promptClaudeTelemetry(reader *bufio.Reader, tools []initpkg.Tool, webserverAddr string) {
	var claude *initpkg.Tool
	for i := range tools {
		if tools[i].Name == "claude_code" && tools[i].Enabled {
			claude = &tools[i]
		}
	}
	if claude == nil || !stdinIsTerminal() {
		return
	}
	fmt.Print("\nRecord who ran each Claude Code session, its cost and its tokens (CLI and desktop app)? Prompts are not sent. (Y/n): ")
	if !answeredYes(trim(readLine(reader))) {
		if err := initpkg.RecordClaudeTelemetryDeclined(); err != nil {
			fmt.Fprintf(os.Stderr, "  Could not save that answer: %v\n", err)
		}
		fmt.Println("  Claude Code telemetry left off. Run selfship init to turn it on later.")
		return
	}
	key, err := ingestkey.Ensure()
	if err != nil {
		fmt.Fprintf(os.Stderr, "  Claude Code telemetry not set up: %v\n", err)
		return
	}
	res, err := initpkg.InstallClaudeTelemetry(claude.HomeDir, webserverAddr, key)
	switch {
	case err != nil:
		fmt.Fprintf(os.Stderr, "  Claude Code telemetry not set up: %v\n", err)
	case res.Skipped != "":
		fmt.Printf("  Claude Code telemetry not set up: %s, and Claude Code sends to one place.\n", res.Skipped)
	default:
		fmt.Println("  Claude Code telemetry on. New Claude Code sessions send it; open ones need a restart.")
	}
}

// offerClaudeTelemetryAfterStart asks users who ran init before telemetry
// existed. It asks once: a yes sets it up, a no is remembered.
func offerClaudeTelemetryAfterStart() {
	if !stdinIsTerminal() {
		return
	}
	_, tools, err := initpkg.ConfiguredTools()
	if err != nil {
		return
	}
	for _, t := range tools {
		if t.Name == "claude_code" && t.Enabled && initpkg.OfferClaudeTelemetry(t.HomeDir) {
			promptClaudeTelemetry(bufio.NewReader(os.Stdin), []initpkg.Tool{t}, initpkg.ConfiguredWebserverAddr())
			return
		}
	}
}

func promptImportPrevious(reader *bufio.Reader) bool {
	fmt.Print("\nImport all previous chats? (Y/n): ")
	return answeredYes(trim(readLine(reader)))
}

func answeredYes(input string) bool {
	switch strings.ToLower(input) {
	case "n", "no":
		return false
	default:
		return true
	}
}

func importPreviousChats(dataDir string, tools []initpkg.Tool) {
	store, err := storage.Open(dataDir)
	if err != nil {
		fmt.Fprintf(os.Stderr, "import: %v\n", err)
		return
	}
	defer store.Close()

	fmt.Println("\nImporting previous chats...")
	seen := map[string]bool{}
	for _, tool := range tools {
		if seen[tool.Name] {
			continue
		}
		seen[tool.Name] = true
		fmt.Printf("  reading %s\n", tool.Name)
		stats := extract.ImportTool(store, tool.Name, extract.HistorySource{})
		if stats.Failed == 0 && stats.Err != nil {
			fmt.Fprintf(os.Stderr, "  %s: %v\n", tool.Name, stats.Err)
			continue
		}
		line := fmt.Sprintf("  %s: %d chats, %d messages", tool.Name, stats.Chats, stats.Messages)
		if stats.Failed > 0 {
			line += fmt.Sprintf(", %d failed", stats.Failed)
			if stats.Err != nil {
				line += fmt.Sprintf(" (%v)", stats.Err)
			}
		}
		fmt.Println(line)
	}
	if err := store.RequestSkillDiscovery(); err != nil {
		fmt.Fprintf(os.Stderr, "skill discovery: %v\n", err)
		return
	}
	fmt.Println("Skill discovery will run when Selfship is running.")
}

func promptEvaluation(reader *bufio.Reader, dataDir string, prev evaluation.Settings) error {
	extra := sessionModels(dataDir)
	if fi, err := os.Stdin.Stat(); err != nil || fi.Mode()&os.ModeCharDevice == 0 {
		return keepEvaluation(prev, "  Evaluation model skipped. Set it in the Selfship UI at http://127.0.0.1:45117/settings")
	}
	fmt.Println("\nEvaluation model")
	fmt.Println("  Selfship runs its own model calls through the runtime you choose here.")
	fmt.Println("  [1] An installed agent")
	fmt.Println("  [2] An OpenAI-compatible endpoint")
	fmt.Println("  [3] Skip for now")
	fmt.Print("Choice [1]: ")
	choice := trim(readLine(reader))
	if choice == "" {
		choice = "1"
	}
	switch choice {
	case "3", "s", "skip":
		return keepEvaluation(prev, "  Evaluation model skipped. Set it later in the Selfship UI.")
	case "2":
		return promptOpenAI(reader, prev)
	default:
		return promptAgent(reader, extra, prev)
	}
}

func keepEvaluation(prev evaluation.Settings, skipMsg string) error {
	if !prev.Configured() {
		fmt.Println(skipMsg)
		return nil
	}
	fmt.Println("  Keeping the evaluation model already in config.yml.")
	return evaluation.Save(prev)
}

func sessionModels(dataDir string) map[string][]string {
	store, err := storage.Open(dataDir)
	if err != nil {
		return nil
	}
	defer store.Close()
	rows, err := store.SessionModelCaptures()
	if err != nil {
		return nil
	}
	captures := make([]evaluation.Capture, len(rows))
	for i, row := range rows {
		captures[i] = evaluation.Capture{Tool: row.Tool, Model: row.Model, ModelID: row.ModelID, Params: row.Params}
	}
	models, _ := evaluation.ModelsFromCaptures(captures)
	return models
}

func promptAgent(reader *bufio.Reader, extra map[string][]string, prev evaluation.Settings) error {
	agents := evaluation.Agents(extra)
	if len(agents) == 0 {
		fmt.Println("  No installed agents. Use an OpenAI-compatible endpoint instead.")
		return promptOpenAI(reader, prev)
	}
	fmt.Println("\nInstalled agents:")
	for i, agent := range agents {
		state := "ready"
		if !agent.Callable {
			state = "unavailable"
		}
		fmt.Printf("  [%d] %-15s %s\n", i+1, agent.Name, state)
	}
	fmt.Print("Agent number: ")
	idx, err := strconv.Atoi(trim(readLine(reader)))
	if err != nil || idx < 1 || idx > len(agents) {
		return fmt.Errorf("pick an agent number from the list")
	}
	agent := agents[idx-1]
	if !agent.Callable {
		fmt.Printf("  %s\n", agent.Reason)
		return fmt.Errorf("choose a callable agent, or an OpenAI-compatible endpoint")
	}
	if len(agent.Models) == 0 {
		fmt.Printf("Model name for %s: ", agent.Name)
		model := trim(readLine(reader))
		if !evaluation.AcceptModel(agent, model) {
			return fmt.Errorf("enter a model name for %s", agent.Name)
		}
		settings := prev
		settings.Mode = evaluation.ModeTool
		settings.Tool = agent.ID
		settings.Model = model
		return saveAgentChoice(reader, settings)
	}
	fmt.Printf("\nModels for %s:\n", agent.Name)
	for i, model := range agent.Models {
		fmt.Printf("  [%d] %s\n", i+1, model)
	}
	fmt.Print("Model number: ")
	midx, err := strconv.Atoi(trim(readLine(reader)))
	if err != nil || midx < 1 || midx > len(agent.Models) {
		return fmt.Errorf("pick a model number from the list")
	}
	settings := prev
	settings.Mode = evaluation.ModeTool
	settings.Tool = agent.ID
	settings.Model = agent.Models[midx-1]
	return saveAgentChoice(reader, settings)
}

func saveAgentChoice(reader *bufio.Reader, settings evaluation.Settings) error {
	if err := promptAgentCredential(reader, settings.Tool); err != nil {
		return err
	}
	if _, err := evaluation.Resolve(settings); err != nil {
		return err
	}
	return evaluation.Save(settings)
}

func promptAgentCredential(reader *bufio.Reader, id string) error {
	if !evaluation.NeedsAgentKey(id) {
		return nil
	}
	saved := evaluation.KeySaved(evaluation.AgentKeyFile(id))
	switch id {
	case "cursor":
		if saved {
			fmt.Print("Cursor API key is saved. Press enter to keep it, or paste a new one: ")
		} else {
			fmt.Print("Cursor API key (Dashboard → API Keys, or an Enterprise service account). Stored in ~/.selfship/sship-oss/evaluation_cursor_key: ")
		}
	case "claude_code":
		if saved {
			fmt.Print("Claude setup token is saved. Press enter to keep it, or paste a new one: ")
		} else {
			fmt.Print("Claude setup token (run: claude setup-token). Stored in ~/.selfship/sship-oss/evaluation_claude_key: ")
		}
	}
	key := trim(readLine(reader))
	if key == "" {
		if saved {
			return nil
		}
		return fmt.Errorf("%s", evaluation.BlockedReason(evaluation.Settings{Mode: evaluation.ModeTool, Tool: id}))
	}
	_, err := evaluation.WriteAgentKey(id, key)
	return err
}

func promptOpenAI(reader *bufio.Reader, prev evaluation.Settings) error {
	fmt.Print("Endpoint URL (for example https://api.openai.com/v1): ")
	base, err := evaluation.NormalizeBaseURL(trim(readLine(reader)))
	if err != nil {
		return err
	}
	fmt.Print("Model name: ")
	model := trim(readLine(reader))
	if model == "" {
		return fmt.Errorf("choose a model for the endpoint")
	}
	fmt.Print("API key (stored in ~/.selfship/sship-oss/evaluation_api_key, not in config.yml): ")
	key := trim(readLine(reader))
	settings := prev
	settings.Mode = evaluation.ModeOpenAI
	settings.OpenAI.BaseURL = base
	settings.OpenAI.Model = model
	if settings.OpenAI.APIKeyFile == "" {
		settings.OpenAI.APIKeyFile = evaluation.DefaultKeyFile()
	}
	var restore func()
	if key != "" {
		path, undo, err := evaluation.SwapAPIKey(key)
		if err != nil {
			return err
		}
		restore = undo
		settings.OpenAI.APIKeyFile = path
	} else if !evaluation.KeySaved(settings.OpenAI.APIKeyFile) {
		return fmt.Errorf("an API key is required")
	}
	if _, err := evaluation.Resolve(settings); err != nil {
		if restore != nil {
			restore()
		}
		return err
	}
	if err := evaluation.Save(settings); err != nil {
		if restore != nil {
			restore()
		}
		return err
	}
	return nil
}

func readLine(reader *bufio.Reader) string {
	line, _ := reader.ReadString('\n')
	return line
}

func runStart() int {
	for _, arg := range os.Args[2:] {
		if arg == "--foreground" || arg == "-foreground" || arg == "--fg" {
			fmt.Fprintln(os.Stderr, "selfship start runs in the background and starts again when the machine boots.")
			return 2
		}
	}
	// The service reads config.yml as soon as it starts. Retire the old
	// listener ports before that read, so it binds the addresses start waits on.
	if err := initpkg.RetargetLegacyListeners(); err != nil {
		fmt.Fprintf(os.Stderr, "selfship: %v\n", err)
		return 1
	}
	// An Aptsy service from before the rename would hold the listen ports.
	if err := removeLegacyService(); err != nil {
		fmt.Fprintf(os.Stderr, "selfship: removing the Aptsy service: %v\n", err)
		return 1
	}
	stopLegacyProcess()
	if err := startBackground(os.Args[2:]); err != nil {
		fmt.Fprintf(os.Stderr, "selfship: %v\n", err)
		return 1
	}
	if err := installMCPAfterStart(); err != nil {
		fmt.Fprintf(os.Stderr, "selfship: %v\n", err)
		return 1
	}
	offerClaudeTelemetryAfterStart()
	return 0
}

// installMCPAfterStart writes tool MCP entries once the server from this start
// is listening. A first install has no config yet; init writes the entries then.
func installMCPAfterStart() error {
	if err := initpkg.RetargetLegacyListeners(); err != nil {
		return err
	}
	addr, tools, err := initpkg.ConfiguredTools()
	if err != nil {
		return err
	}
	if addr == "" {
		addr = "127.0.0.1:45118"
	}
	installed, err := initpkg.InstallMCPWhenListening(addr, tools, 15*time.Second)
	if err != nil {
		return err
	}
	if !installed {
		for _, t := range tools {
			if t.Enabled {
				return fmt.Errorf("MCP server at %s did not respond, so MCP entries were not written", addr)
			}
		}
		return nil
	}
	fmt.Println("MCP entries installed.")
	return nil
}

func runStatus() int {
	cfg, _ := config.Parse(nil)

	wsResp, err := http.Get(fmt.Sprintf("http://%s/health", cfg.WebServerAddr))
	if err != nil {
		fmt.Printf("webserver: NOT RUNNING (%v)\n", err)
	} else {
		defer wsResp.Body.Close()
		body, _ := io.ReadAll(wsResp.Body)
		fmt.Printf("webserver: RUNNING (%s)\n", string(body))
	}

	mcpResp, err := http.Get(fmt.Sprintf("http://%s/health", cfg.MCPAddr))
	if err != nil {
		fmt.Printf("mcp:       NOT RUNNING (%v)\n", err)
	} else {
		defer mcpResp.Body.Close()
		body, _ := io.ReadAll(mcpResp.Body)
		fmt.Printf("mcp:       RUNNING (%s)\n", string(body))
	}

	store, err := storage.Open(cfg.DataDir)
	if err == nil {
		defer store.Close()
		n, _ := store.SessionCount()
		fmt.Printf("storage:   %d sessions\n", n)
		if run, err := store.SkillRun(); err == nil && strings.TrimSpace(run.Error) != "" {
			fmt.Printf("skills:    %s\n", run.Error)
		}
	}
	printEvaluation()
	printUpdateStatus()

	if wsResp == nil && mcpResp == nil {
		return 1
	}
	return 0
}

func printEvaluation() {
	settings, err := evaluation.Load()
	if err != nil || !settings.Configured() {
		fmt.Println("evaluation: not configured")
		return
	}
	if reason := evaluation.BlockedReason(settings); reason != "" {
		fmt.Printf("evaluation: %s\n", reason)
		return
	}
	cfg, err := evaluation.Resolve(settings)
	if err != nil {
		fmt.Printf("evaluation: %s\n", err)
		return
	}
	fmt.Printf("evaluation: %s\n", cfg.ChatModel)
}

func runSync() int {
	rebuild := false
	toolFilter := ""
	rest := make([]string, 0, len(os.Args))
	args := os.Args[2:]
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--rebuild":
			rebuild = true
		case "--tool":
			if i+1 >= len(args) {
				fmt.Fprintln(os.Stderr, "sync: --tool needs a tool name")
				return 2
			}
			i++
			toolFilter = args[i]
		default:
			rest = append(rest, args[i])
		}
	}
	cfg, err := config.Parse(rest)
	if err != nil {
		fmt.Fprintf(os.Stderr, "config error: %v\n", err)
		return 2
	}
	store, err := storage.Open(cfg.DataDir)
	if err != nil {
		fmt.Fprintf(os.Stderr, "storage: %v\n", err)
		return 1
	}
	defer store.Close()

	if rebuild {
		if toolFilter == "" || toolFilter == "cursor" {
			if _, err := syncCursor(store); err != nil {
				fmt.Fprintf(os.Stderr, "cursor sync: %v\n", err)
			}
		}
		return rebuildSessions(store, toolFilter)
	}

	count := 0
	if toolFilter == "" || toolFilter == "hermes" {
		n, err := syncHermes(store)
		if err != nil {
			fmt.Fprintf(os.Stderr, "hermes sync: %v\n", err)
		} else {
			fmt.Printf("hermes: checked %d chats\n", n)
			count += n
		}
	}
	if toolFilter == "" || toolFilter == "cursor" {
		n, err := syncCursor(store)
		if err != nil {
			fmt.Fprintf(os.Stderr, "cursor sync: %v\n", err)
		} else {
			fmt.Printf("cursor: discovered %d composers\n", n)
			count += n
		}
	}

	fmt.Printf("sync complete: %d chats checked\n", count)
	requestSkillDiscovery(store)
	return 0
}

func runAnalyse() int {
	cfg, err := config.Parse(nil)
	if err != nil {
		fmt.Fprintf(os.Stderr, "config: %v\n", err)
		return 1
	}
	store, err := storage.Open(cfg.DataDir)
	if err != nil {
		fmt.Fprintf(os.Stderr, "storage: %v\n", err)
		return 1
	}
	defer store.Close()
	if err := store.RequestSkillDiscovery(); err != nil {
		fmt.Fprintf(os.Stderr, "skill discovery: %v\n", err)
		return 1
	}
	_ = store.RequestBehaviourAnalysis()
	client := &http.Client{
		Timeout: 3 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	resp, err := client.Post(fmt.Sprintf("http://%s/skills/analyse", cfg.WebServerAddr), "", nil)
	if err != nil {
		fmt.Println("Skill discovery will run when Selfship is running.")
		return 0
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusSeeOther && resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 200))
		fmt.Fprintf(os.Stderr, "analyse: %s %s\n", resp.Status, strings.TrimSpace(string(body)))
		return 1
	}
	fmt.Println("Analysis started.")
	return 0
}

func requestSkillDiscovery(store *storage.Store) {
	if err := store.RequestSkillDiscovery(); err != nil {
		fmt.Fprintf(os.Stderr, "skill discovery: %v\n", err)
		return
	}
	_ = store.RequestBehaviourAnalysis()
	fmt.Println("Skill discovery and behaviour analysis will run when Selfship is running.")
}

func syncHermes(store *storage.Store) (int, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return 0, err
	}
	res, err := hermes.Reconcile(hermes.Config{
		Root:         hermes.DefaultRoot(),
		BridgePath:   apphome.In(home, "hooks", "selfship-bridge"),
		RegistryPath: filepath.Join(store.DataDir(), "hermes_profiles.json"),
		Ingest: func(src hermes.SourceSession, h hermes.Home) error {
			_, err := extract.Commit(store, src.ToStorage(h))
			return err
		},
	})
	if len(res.Added) > 0 || len(res.Removed) > 0 {
		fmt.Printf("hermes profiles: added %v, removed %v\n", res.Added, res.Removed)
	}
	return res.Swept, err
}

func syncCursor(store *storage.Store) (int, error) {
	client, err := cursor.NewClient()
	if err != nil {
		return 0, err
	}
	defer client.Close()
	composers, err := client.List(cursor.ListOptions{})
	if err != nil {
		return 0, err
	}
	n := 0
	for _, c := range composers {
		sess := storage.Session{
			Tool:             "cursor",
			SessionID:        c.ID,
			Workspace:        c.Workspace,
			Status:           "synced",
			ExtractionStatus: "ok",
			LastUpdatedAt:    c.LastUpdatedAt.UTC().Format(time.RFC3339),
			CreatedAt:        c.CreatedAt.UTC().Format(time.RFC3339),
			PhaseHint:        c.UnifiedMode,
		}
		if _, err := store.UpsertSession(sess); err != nil {
			continue
		}
		n++
	}
	return n, nil
}

func newLogger(jsonOut bool) *slog.Logger {
	opts := &slog.HandlerOptions{Level: slog.LevelInfo}
	if jsonOut {
		return slog.New(slog.NewJSONHandler(os.Stdout, opts))
	}
	return slog.New(slog.NewTextHandler(os.Stdout, opts))
}

func trim(s string) string {
	return strings.TrimSpace(s)
}

func parseNums(s string) map[int]bool {
	result := map[int]bool{}
	s = trim(s)
	if s == "" {
		return result
	}
	for _, p := range strings.Split(s, ",") {
		p = trim(p)
		n, _ := strconv.Atoi(p)
		if n > 0 {
			result[n] = true
		}
	}
	return result
}

// migrateLegacyInstall moves ~/.aptsy and Aptsy hook entries onto Selfship
// names. A failure is reported but does not stop the command.
func migrateLegacyInstall() {
	notes, err := initpkg.MigrateFromAptsy()
	for _, n := range notes {
		fmt.Fprintf(os.Stderr, "selfship: %s\n", n)
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "selfship: moving the Aptsy install to Selfship: %v\n", err)
	}
}
