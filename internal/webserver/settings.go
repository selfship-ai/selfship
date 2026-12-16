package webserver

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/selfship-ai/selfship/internal/config"
	"github.com/selfship-ai/selfship/internal/evaluation"
	"github.com/selfship-ai/selfship/internal/update"
	"github.com/selfship-ai/selfship/internal/version"
	"gopkg.in/yaml.v3"
)

type settingsPage struct {
	Agents             []settingsAgent
	AgentsJSON         string
	Current            evaluation.Settings
	Doc                config.Document
	Tools              []settingsTool
	KeySaved           bool
	Saved              bool
	Error              string
	Status             string
	FixedCommand       string
	FixedArgs          string
	Custom             bool
	SelectedModel      string
	CanRefresh         bool
	UpdateStatus       stampedText
	Labels             evaluation.LabelChoice
	LabelsStatus       string
	LabelProviders     []settingsLabelProvider
	LabelProvidersJSON string
}

type settingsTool struct {
	Name     string `json:"name"`
	Label    string `json:"label"`
	Home     string `json:"home"`
	HookType string `json:"hookType"`
	Enabled  bool   `json:"enabled"`
}

type settingsAgent struct {
	ID       string   `json:"id"`
	Name     string   `json:"name"`
	Models   []string `json:"models"`
	Callable bool     `json:"callable"`
	Reason   string   `json:"reason"`
	Command  string   `json:"command"`
	Args     string   `json:"args"`
	Refresh  bool     `json:"refresh"`
	NeedsKey bool     `json:"needsKey"`
	KeySaved bool     `json:"keySaved"`
}

func (s *Server) handleSettings(w http.ResponseWriter, r *http.Request) {
	page := s.settingsView()
	page.Saved = r.URL.Query().Get("saved") == "1"
	renderPage(w, r, http.StatusOK, settingsPageView(page))
}

func (s *Server) handleSettingsSave(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	path := evaluation.ConfigPath()
	currentDoc, err := config.LoadDocument(path)
	if err != nil {
		s.rejectSettings(w, r, config.DefaultDocument(), evaluation.Settings{}, "The config file could not be read.")
		return
	}
	nextDoc, docErr := documentFromForm(r, currentDoc)
	next, key, agentKey, evalErr := evaluationFromForm(r, s.sessionModels())
	labels, labelsErr := labelsFromForm(r)
	if labelsErr != nil {
		s.rejectSettings(w, r, nextDoc, next, labelsErr.Error())
		return
	}
	if docErr != nil {
		s.rejectSettings(w, r, nextDoc, next, docErr.Error())
		return
	}
	if evalErr != nil {
		msg := evalErr.Error()
		// The rest of the form is its own settings. A rejected evaluation
		// choice must not throw away an address, tool, or switch the user changed.
		if _, ok := formValue(r, "webserver_addr"); ok {
			if err := config.SaveDocument(path, nextDoc, nil); err != nil {
				s.rejectSettings(w, r, nextDoc, next, err.Error())
				return
			}
			if err := labels.save(); err != nil {
				s.rejectSettings(w, r, nextDoc, next, err.Error())
				return
			}
			msg = "Other settings were saved. " + msg
		}
		s.rejectSettings(w, r, nextDoc, next, msg)
		return
	}
	var restore func()
	if key != "" {
		keyPath, undo, err := evaluation.SwapAPIKey(key)
		if err != nil {
			s.rejectSettings(w, r, nextDoc, next, err.Error())
			return
		}
		restore = undo
		next.OpenAI.APIKeyFile = keyPath
	}
	if agentKey != "" {
		_, undo, err := evaluation.SwapAgentKey(next.Tool, agentKey)
		if err != nil {
			if restore != nil {
				restore()
			}
			s.rejectSettings(w, r, nextDoc, next, err.Error())
			return
		}
		prev := restore
		restore = func() {
			undo()
			if prev != nil {
				prev()
			}
		}
	}
	if _, err := evaluation.Resolve(next); err != nil {
		if restore != nil {
			restore()
		}
		s.rejectSettings(w, r, nextDoc, next, err.Error())
		return
	}
	var evalNode yaml.Node
	if err := evalNode.Encode(next); err != nil {
		if restore != nil {
			restore()
		}
		s.rejectSettings(w, r, nextDoc, next, err.Error())
		return
	}
	if err := config.SaveDocument(path, nextDoc, &evalNode); err != nil {
		if restore != nil {
			restore()
		}
		s.rejectSettings(w, r, nextDoc, next, err.Error())
		return
	}
	if err := labels.save(); err != nil {
		s.rejectSettings(w, r, nextDoc, next, "Other settings were saved. Step labels were not: "+err.Error())
		return
	}
	http.Redirect(w, r, "/settings?saved=1", http.StatusSeeOther)
}

func (s *Server) rejectSettings(w http.ResponseWriter, r *http.Request, doc config.Document, current evaluation.Settings, msg string) {
	page := s.composeSettings(doc, current)
	page.Error = msg
	renderPage(w, r, http.StatusBadRequest, settingsPageView(page))
}

func documentFromForm(r *http.Request, prev config.Document) (config.Document, error) {
	doc := prev
	if v, ok := formValue(r, "webserver_addr"); ok {
		doc.WebServerAddr = strings.TrimSpace(v)
	}
	if v, ok := formValue(r, "data_dir"); ok {
		doc.DataDir = strings.TrimSpace(v)
	}
	if v, ok := formValue(r, "mcp_addr"); ok {
		doc.MCPAddr = strings.TrimSpace(v)
	}
	if _, ok := r.PostForm["log_json"]; ok {
		doc.LogJSON = postedBool(r, "log_json")
	}
	if _, ok := r.PostForm["update_auto"]; ok {
		doc.UpdateMode = config.UpdateOff
		if postedBool(r, "update_auto") {
			doc.UpdateMode = config.UpdateAuto
		}
	}
	if v, ok := formValue(r, "update_interval"); ok {
		doc.UpdateInterval = strings.TrimSpace(v)
	}
	if names, ok := r.PostForm["tool_name"]; ok {
		homes := r.PostForm["tool_home"]
		hooks := r.PostForm["tool_hook"]
		if len(homes) != len(names) || len(hooks) != len(names) {
			return doc, errString("tool rows were incomplete")
		}
		enabled := map[string]bool{}
		for _, name := range r.PostForm["tool_enabled"] {
			enabled[name] = true
		}
		seen := map[string]bool{}
		var tools []config.ToolConfig
		for i, name := range names {
			name = strings.TrimSpace(name)
			if seen[name] {
				return doc, errString("tool rows were incomplete")
			}
			seen[name] = true
			tools = append(tools, config.ToolConfig{
				Name:     name,
				Enabled:  enabled[name],
				Home:     strings.TrimSpace(homes[i]),
				HookType: strings.TrimSpace(hooks[i]),
			})
		}
		doc.Tools = tools
	}
	if err := doc.Validate(); err != nil {
		return doc, err
	}
	return doc, nil
}

func evaluationFromForm(r *http.Request, models map[string][]string) (evaluation.Settings, string, string, error) {
	current, _ := evaluation.Load()
	next := current
	next.Mode = r.PostFormValue("mode")
	switch next.Mode {
	case evaluation.ModeTool:
		next.Tool = r.PostFormValue("tool")
		next.Model = strings.TrimSpace(r.PostFormValue("agent_model"))
		if next.Model == "" {
			next.Model = strings.TrimSpace(r.PostFormValue("agent_model_text"))
		}
		next.Command = ""
		next.Args = ""
		if next.Tool == "custom" {
			next.Command = strings.TrimSpace(r.PostFormValue("command"))
			next.Args = strings.TrimSpace(r.PostFormValue("args"))
			if next.Command == "" {
				return next, "", "", errString("Enter the command that speaks ACP.")
			}
			return next, "", "", nil
		}
		agent, ok := evaluation.Find(next.Tool, models)
		if !ok {
			return next, "", "", errString("That agent is not installed.")
		}
		if !agent.Callable {
			return next, "", "", errString(agent.Reason)
		}
		if !evaluation.AcceptModel(agent, next.Model) {
			return next, "", "", errString("Choose a model this agent can run.")
		}
		agentKey := ""
		if evaluation.NeedsAgentKey(next.Tool) {
			agentKey = strings.TrimSpace(r.PostFormValue("agent_key"))
			if agentKey == "" && !evaluation.KeySaved(evaluation.AgentKeyFile(next.Tool)) {
				return next, "", "", errString(evaluation.BlockedReason(next))
			}
		}
		return next, "", agentKey, nil
	case evaluation.ModeOpenAI:
		base, err := evaluation.NormalizeBaseURL(r.PostFormValue("base_url"))
		if err != nil {
			return next, "", "", err
		}
		model := strings.TrimSpace(r.PostFormValue("openai_model"))
		if model == "" {
			return next, "", "", errString("Choose a model for the endpoint.")
		}
		next.OpenAI.BaseURL = base
		next.OpenAI.Model = model
		if next.OpenAI.APIKeyFile == "" {
			next.OpenAI.APIKeyFile = evaluation.DefaultKeyFile()
		}
		key := strings.TrimSpace(r.PostFormValue("api_key"))
		if key == "" && !evaluation.KeySaved(next.OpenAI.APIKeyFile) {
			return next, "", "", errString("Add an API key for the endpoint.")
		}
		return next, key, "", nil
	default:
		return next, "", "", errString("Choose an installed agent or an OpenAI-compatible endpoint.")
	}
}

func formValue(r *http.Request, key string) (string, bool) {
	vals, ok := r.PostForm[key]
	if !ok || len(vals) == 0 {
		return "", false
	}
	return vals[0], true
}

func postedBool(r *http.Request, key string) bool {
	vals := r.PostForm[key]
	if len(vals) == 0 {
		return false
	}
	switch vals[len(vals)-1] {
	case "1", "true", "on":
		return true
	default:
		return false
	}
}

func (s *Server) handleSettingsModels(w http.ResponseWriter, r *http.Request) {
	id := r.URL.Query().Get("tool")
	agent, ok := evaluation.Find(id, s.sessionModels())
	if !ok {
		http.Error(w, "unknown agent", http.StatusNotFound)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"id":       agent.ID,
		"name":     agent.Name,
		"models":   agent.Models,
		"callable": agent.Callable,
		"reason":   agent.Reason,
	})
}

func (s *Server) handleRefreshAgentModels(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	tool := strings.TrimSpace(r.PostFormValue("tool"))
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	var models []string
	var err error
	switch tool {
	case "":
		err = errString("choose an agent")
	case "custom":
		models, err = evaluation.ListCommandModels(ctx, r.PostFormValue("command"), r.PostFormValue("args"))
	default:
		if posted := strings.TrimSpace(r.PostFormValue("agent_key")); posted != "" && evaluation.NeedsAgentKey(tool) {
			_, undo, swapErr := evaluation.SwapAgentKey(tool, posted)
			if swapErr != nil {
				writeJSON(w, http.StatusBadGateway, map[string]any{"error": swapErr.Error()})
				return
			}
			defer undo()
		}
		models, err = evaluation.ListModels(ctx, tool)
	}
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]any{"error": err.Error()})
		return
	}
	if models == nil {
		models = []string{}
	}
	if tool != "" {
		s.rememberCatalog(tool, models)
	}
	writeJSON(w, http.StatusOK, map[string]any{"models": models})
}

func (s *Server) handleListEndpointModels(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	base := strings.TrimSpace(r.PostFormValue("base_url"))
	key := strings.TrimSpace(r.PostFormValue("api_key"))
	if key == "" {
		current, _ := evaluation.Load()
		path := current.OpenAI.APIKeyFile
		if path == "" {
			path = evaluation.DefaultKeyFile()
		}
		key, _ = evaluation.ReadAPIKey(path)
	}
	models, err := listEndpointModels(base, key)
	if r.Header.Get("HX-Request") == "true" {
		writeModelNote(w, models, err, r.PostFormValue("openai_model"))
		return
	}
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"models": models})
}

func writeModelNote(w http.ResponseWriter, models []string, err error, current string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	if err != nil {
		io.WriteString(w, `<p class="text-error">`+htmlEscape(err.Error())+`</p>`)
		return
	}
	note := "The endpoint returned no models."
	if len(models) > 0 {
		shown := models
		if len(shown) > 8 {
			shown = shown[:8]
		}
		note = strings.Join(shown, ", ")
	}
	io.WriteString(w, `<p>`+htmlEscape(note)+`</p>`)
	if strings.TrimSpace(current) == "" && len(models) > 0 {
		io.WriteString(w, `<input id="openai-model" name="openai_model" class="input input-bordered w-full" autocomplete="off" spellcheck="false" hx-swap-oob="true" value="`+htmlEscape(models[0])+`">`)
	}
}

func htmlEscape(s string) string {
	replacer := strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&#34;")
	return replacer.Replace(s)
}

func (s *Server) settingsView() settingsPage {
	doc, docErr := config.LoadDocument(evaluation.ConfigPath())
	current, evalErr := evaluation.Load()
	page := s.composeSettings(doc, current)
	if docErr != nil || evalErr != nil {
		page.Error = "The config file could not be read."
	}
	return page
}

func (s *Server) composeSettings(doc config.Document, current evaluation.Settings) settingsPage {
	models, alias := s.sessionCatalog()
	agents := evaluation.Agents(models)
	page := settingsPage{
		Current:      current,
		Doc:          doc,
		Agents:       []settingsAgent{},
		KeySaved:     evaluation.KeySaved(current.OpenAI.APIKeyFile) || evaluation.KeySaved(evaluation.DefaultKeyFile()),
		UpdateStatus: updateStatus(),
	}
	page.Labels, _ = evaluation.CurrentLabels(evaluation.ConfigPath())
	page.LabelsStatus = labelsStatus(page.Labels)
	page.LabelProviders, page.LabelProvidersJSON = labelProvidersView(page.Labels)
	shown := append([]config.ToolConfig(nil), doc.Tools...)
	sort.SliceStable(shown, func(i, j int) bool {
		ri, oki := toolRank(shown[i].Name)
		rj, okj := toolRank(shown[j].Name)
		if !oki {
			ri = len(knownTools)
		}
		if !okj {
			rj = len(knownTools)
		}
		if ri != rj {
			return ri < rj
		}
		return shown[i].Name < shown[j].Name
	})
	for _, tool := range shown {
		page.Tools = append(page.Tools, settingsTool{
			Name: tool.Name, Label: toolName(tool.Name),
			Home: tool.Home, HookType: tool.HookType, Enabled: tool.Enabled,
		})
	}
	for _, agent := range agents {
		models := agent.Models
		if models == nil {
			models = []string{}
		}
		page.Agents = append(page.Agents, settingsAgent{
			ID: agent.ID, Name: agent.Name, Models: models,
			Callable: agent.Callable, Reason: agent.Reason,
			Command: agent.Command, Args: agent.Args,
			Refresh:  evaluation.HasACP(agent.ID),
			NeedsKey: evaluation.NeedsAgentKey(agent.ID),
			KeySaved: evaluation.KeySaved(evaluation.AgentKeyFile(agent.ID)),
		})
	}
	page.Custom = current.Tool == "custom"
	page.SelectedModel = current.Model
	if id := alias[current.Tool][current.Model]; id != "" {
		page.SelectedModel = id
	}
	selected := current.Tool
	if selected == "" && len(page.Agents) > 0 {
		selected = page.Agents[0].ID
	}
	for i, agent := range page.Agents {
		if agent.ID != selected || page.SelectedModel == "" || strings.EqualFold(page.SelectedModel, "unknown") {
			continue
		}
		found := false
		for _, model := range agent.Models {
			if model == page.SelectedModel {
				found = true
				break
			}
		}
		if !found {
			page.Agents[i].Models = append([]string{page.SelectedModel}, agent.Models...)
		}
	}
	for _, agent := range page.Agents {
		if agent.ID == selected {
			page.FixedCommand = agent.Command
			page.FixedArgs = agent.Args
			break
		}
	}
	page.CanRefresh = page.Custom
	for _, agent := range page.Agents {
		if agent.ID == selected {
			page.CanRefresh = agent.Refresh
			break
		}
	}
	if reason := evaluation.BlockedReason(current); reason != "" {
		page.Status = reason
	} else if cfg, err := evaluation.Resolve(current); err != nil {
		page.Status = "Not configured. New chats are still stored. Choose a runtime so Selfship can make its own model calls."
	} else {
		if current.Mode == evaluation.ModeTool {
			page.Status = "Using " + agentLabel(page.Agents, current.Tool) + " · " + cfg.ChatModel
		} else {
			page.Status = "Using " + cfg.BaseURL + " · " + cfg.ChatModel
		}
	}
	raw, err := json.Marshal(page.Agents)
	if err != nil {
		raw = []byte("[]")
	}
	page.AgentsJSON = string(raw)
	return page
}

func (s *Server) sessionModels() map[string][]string {
	models, _ := s.sessionCatalog()
	return models
}

func (s *Server) sessionCatalog() (map[string][]string, map[string]map[string]string) {
	var models map[string][]string
	var alias map[string]map[string]string
	if s.store != nil {
		rows, err := s.store.SessionModelCaptures()
		if err == nil {
			captures := make([]evaluation.Capture, len(rows))
			for i, row := range rows {
				captures[i] = evaluation.Capture{
					Tool: row.Tool, Model: row.Model, ModelID: row.ModelID, Params: row.Params,
				}
			}
			models, alias = evaluation.ModelsFromCaptures(captures)
		}
	}
	if models == nil {
		models = map[string][]string{}
	}
	s.catalogMu.Lock()
	defer s.catalogMu.Unlock()
	// A live catalog is what the agent accepts. Captured ids can carry
	// parameters the agent does not list, such as Cursor's fast=false.
	for id, live := range s.catalog {
		models[id] = append([]string(nil), live...)
	}
	return models, alias
}

func (s *Server) rememberCatalog(id string, models []string) {
	s.catalogMu.Lock()
	defer s.catalogMu.Unlock()
	if s.catalog == nil {
		s.catalog = map[string][]string{}
	}
	s.catalog[id] = append([]string(nil), models...)
}

func toolRank(name string) (int, bool) {
	for i, tool := range knownTools {
		if tool == name {
			return i, true
		}
	}
	return 0, false
}

func customCommand(page settingsPage) string {
	if !page.Custom {
		return ""
	}
	return page.Current.Command
}

func customArgs(page settingsPage) string {
	if !page.Custom {
		return ""
	}
	return page.Current.Args
}

func keyPlaceholder(page settingsPage) string {
	if page.KeySaved {
		return "Saved. Leave blank to keep it."
	}
	return "Required"
}

func agentLabel(agents []settingsAgent, id string) string {
	for _, agent := range agents {
		if agent.ID == id {
			return agent.Name
		}
	}
	return id
}

func listEndpointModels(base, key string) ([]string, error) {
	base, err := evaluation.NormalizeBaseURL(base)
	if err != nil {
		return nil, err
	}
	if key == "" {
		return nil, errString("endpoint URL and API key are required")
	}
	req, err := http.NewRequest(http.MethodGet, base+"/models", nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+key)
	client := &http.Client{
		Timeout: 15 * time.Second,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, errString("the endpoint returned " + resp.Status)
	}
	var doc struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &doc); err != nil {
		return nil, errString("the endpoint did not return a model list")
	}
	var out []string
	seen := map[string]bool{}
	for _, item := range doc.Data {
		id := strings.TrimSpace(item.ID)
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		out = append(out, id)
	}
	return out, nil
}

type errString string

func (e errString) Error() string { return string(e) }

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(true)
	_ = enc.Encode(v)
}

// updateStatus describes the running version and the last release check.
func updateStatus() stampedText {
	msg := "This is version " + version.Version + "."
	if !update.IsRelease(version.Version) {
		return plainText(msg + " Builds from source do not update themselves.")
	}
	st, err := update.LoadState(update.StatePath())
	var out stampedText
	switch {
	case err != nil:
		return plainText(msg)
	case st.Pending != nil:
		msg += " Version " + st.Pending.To + " is installed and starting."
	case update.Newer(version.Version, st.Latest):
		msg += " Version " + st.Latest + " is available."
	case !st.CheckedAt.IsZero():
		out.Before = msg + " Up to date as of "
		out.At = stampOf(st.CheckedAt, timeStyleShort)
		msg = "."
	}
	if st.Note != "" {
		msg += " " + st.Note
	}
	if st.Error != "" {
		msg += " " + st.Error
	}
	if out.At.IsZero() {
		return plainText(msg)
	}
	out.After = msg
	return out
}
