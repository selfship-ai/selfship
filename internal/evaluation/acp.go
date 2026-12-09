package evaluation

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/selfship-ai/selfship/pkg/inference"
)

// acpCommand is the Agent Client Protocol entry for a runtime, when one exists.
func acpCommand(id string) (bin string, args []string, env []string, ok bool) {
	switch id {
	case "cursor":
		bin, ok = firstBin("cursor-agent", "agent")
		args = []string{"acp"}
	case "claude_code":
		bin, ok = firstBin("claude-agent-acp", "claude-code-acp")
	case "codex":
		bin, ok = firstBin("codex-acp")
	case "hermes":
		bin, ok = firstBin("hermes-acp")
		env = []string{"HERMES_ACP_SKIP_CONFIGURED_MCP=1"}
	case "opencode":
		bin, ok = firstBin("opencode")
		args = []string{"acp"}
	case "goose":
		bin, ok = firstBin("goose")
		args = []string{"acp"}
	default:
		return "", nil, nil, false
	}
	if !ok {
		return "", nil, nil, false
	}
	return bin, args, env, true
}

// SetCommandLookupForTest replaces PATH lookup for the duration of a test.
func SetCommandLookupForTest(fn func(string) (string, error)) func() {
	prev := lookPath
	if fn == nil {
		lookPath = userLookPath
	} else {
		lookPath = fn
	}
	return func() { lookPath = prev }
}

func firstBin(names ...string) (string, bool) {
	for _, name := range names {
		if path, err := lookPath(name); err == nil && path != "" {
			return path, true
		}
	}
	return "", false
}

func resolveACP(bin string, args []string, model string, extraEnv []string) (inference.Config, error) {
	if strings.TrimSpace(bin) == "" {
		return inference.Config{}, fmt.Errorf("the ACP command is missing")
	}
	shown := strings.TrimSpace(model)
	if shown == "" {
		shown = filepath.Base(bin)
	}
	return inference.Config{
		ChatModel: shown,
		Command: inference.Command{
			Model: shown,
			Run: func(ctx context.Context, system, user string) (string, error) {
				prompt := strings.TrimSpace(system) + "\n\n" + user
				return promptACP(ctx, bin, args, extraEnv, model, prompt)
			},
		},
	}, nil
}

func resolveCustom(s Settings) (inference.Config, error) {
	bin, args, err := resolveCommand(s.Command, s.Args)
	if err != nil {
		return inference.Config{}, err
	}
	return resolveACP(bin, args, s.Model, nil)
}

func resolveCommand(command, args string) (string, []string, error) {
	bin := strings.TrimSpace(command)
	if bin == "" || strings.ContainsAny(bin, "|&;`$<>") {
		return "", nil, fmt.Errorf("enter the command that speaks ACP")
	}
	if strings.Contains(bin, " ") {
		return "", nil, fmt.Errorf("put arguments in the arguments field")
	}
	if !strings.Contains(bin, "/") {
		found, err := lookPath(bin)
		if err != nil {
			return "", nil, fmt.Errorf("%s is not on PATH", bin)
		}
		bin = found
	} else if _, err := os.Stat(bin); err != nil {
		return "", nil, fmt.Errorf("cannot run %s", bin)
	}
	return bin, strings.Fields(args), nil
}

// HasACP reports whether this agent has an ACP command Selfship can start.
func HasACP(id string) bool {
	_, _, _, ok := acpCommand(id)
	return ok
}

// ListModels asks the agent's ACP command for its current model catalog.
// Each entry is the model id the agent accepts, including parameter brackets.
func ListModels(ctx context.Context, id string) ([]string, error) {
	bin, args, env, ok := acpCommand(id)
	if !ok {
		return nil, fmt.Errorf("%s has no ACP command to ask for models", display(id))
	}
	env, err := withAgentAuth(id, env)
	if err != nil {
		return nil, err
	}
	return listACPModels(ctx, bin, args, env)
}

// ListCommandModels asks a custom ACP command for its current model catalog.
func ListCommandModels(ctx context.Context, command, args string) ([]string, error) {
	bin, argv, err := resolveCommand(command, args)
	if err != nil {
		return nil, err
	}
	return listACPModels(ctx, bin, argv, nil)
}

func listACPModels(ctx context.Context, bin string, args, extraEnv []string) ([]string, error) {
	if _, ok := ctx.Deadline(); !ok {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
	}
	proc, err := startACPProcess(ctx, bin, args, extraEnv)
	if err != nil {
		return nil, err
	}
	defer proc.stop()
	name := filepath.Base(bin)
	if err := proc.conn.initialize(ctx); err != nil {
		return nil, fmt.Errorf("%s: %w%s", name, err, stderrNote(proc.stderr))
	}
	created, err := proc.conn.call(ctx, "session/new", map[string]any{"cwd": proc.dir, "mcpServers": []any{}})
	if err != nil && isAuthError(err) {
		return nil, fmt.Errorf("%s is not signed in, so its model list is unavailable", name)
	}
	if err != nil {
		return nil, fmt.Errorf("%s: %w%s", name, err, stderrNote(proc.stderr))
	}
	return catalogIDs(created), nil
}

func catalogIDs(raw json.RawMessage) []string {
	var out []string
	seen := map[string]bool{}
	for _, item := range availableModels(raw) {
		id := strings.TrimSpace(item.ID)
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		out = append(out, id)
	}
	return out
}

type acpProc struct {
	cmd    *exec.Cmd
	conn   *acpConn
	stdin  io.WriteCloser
	stderr *strings.Builder
	dir    string
}

func startACPProcess(ctx context.Context, bin string, args, extraEnv []string) (*acpProc, error) {
	dir, err := os.MkdirTemp("", "selfship-eval-")
	if err != nil {
		return nil, err
	}
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Dir = dir
	isolateProcess(cmd)
	cmd.Env = commandEnviron(extraEnv)
	cmd = commandInUserSession(ctx, cmd)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		os.RemoveAll(dir)
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		os.RemoveAll(dir)
		return nil, err
	}
	stderr := &strings.Builder{}
	cmd.Stderr = &limitedWriter{w: stderr, n: 4000}
	if err := cmd.Start(); err != nil {
		os.RemoveAll(dir)
		return nil, err
	}
	conn := newACP(stdin, stdout)
	go conn.read()
	return &acpProc{cmd: cmd, conn: conn, stdin: stdin, stderr: stderr, dir: dir}, nil
}

func (p *acpProc) stop() {
	if p == nil {
		return
	}
	if p.stdin != nil {
		_ = p.stdin.Close()
	}
	stopProcess(p.cmd)
	if p.dir != "" {
		_ = os.RemoveAll(p.dir)
	}
}

func promptACP(ctx context.Context, bin string, args, extraEnv []string, model, prompt string) (string, error) {
	if _, ok := ctx.Deadline(); !ok {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, cliTimeout)
		defer cancel()
	}
	proc, err := startACPProcess(ctx, bin, args, extraEnv)
	if err != nil {
		return "", err
	}
	defer proc.stop()

	if err := proc.conn.initialize(ctx); err != nil {
		return "", fmt.Errorf("%s: %w%s", bin, err, stderrNote(proc.stderr))
	}
	params := map[string]any{"cwd": proc.dir, "mcpServers": []any{}}
	created, err := proc.conn.call(ctx, "session/new", params)
	if err != nil && isAuthError(err) {
		if method := proc.conn.authMethod(); method != "" {
			// The agent has no stored login. authenticate is the one-time
			// sign-in. Cursor opens a browser for that call; Claude's
			// subscription login is a terminal flow and is not started here.
			slog.Warn("evaluation runtime has no stored login", "command", filepath.Base(bin), "method", method)
			if _, authErr := proc.conn.call(ctx, "authenticate", map[string]any{"methodId": method}); authErr != nil {
				return "", authErr
			}
			created, err = proc.conn.call(ctx, "session/new", params)
		}
	}
	if err != nil {
		return "", fmt.Errorf("%s: %w%s", bin, err, stderrNote(proc.stderr))
	}
	var session struct {
		SessionID string `json:"sessionId"`
	}
	_ = json.Unmarshal(created, &session)
	if session.SessionID == "" {
		return "", fmt.Errorf("%s did not open a session%s", bin, stderrNote(proc.stderr))
	}
	if err := proc.conn.applyModel(ctx, session.SessionID, model, created); err != nil {
		if missing := unlistedModel(created, model); missing != "" {
			return "", fmt.Errorf("%s %w", missing, err)
		}
		return "", fmt.Errorf("%s: %w%s", bin, err, stderrNote(proc.stderr))
	}
	result, err := proc.conn.call(ctx, "session/prompt", map[string]any{
		"sessionId": session.SessionID,
		"prompt":    []any{map[string]any{"type": "text", "text": prompt}},
	})
	if err != nil {
		return "", fmt.Errorf("%s: %w%s", bin, err, stderrNote(proc.stderr))
	}
	text := strings.TrimSpace(proc.conn.text())
	if text == "" {
		if reason := stopReason(result); reason != "" {
			return "", fmt.Errorf("%s stopped (%s)%s", bin, reason, stderrNote(proc.stderr))
		}
		return "", fmt.Errorf("%s returned an empty response%s", bin, stderrNote(proc.stderr))
	}
	return text, nil
}

func (c *acpConn) initialize(ctx context.Context) error {
	params := map[string]any{
		"clientInfo":         map[string]string{"name": "selfship", "version": "0"},
		"clientCapabilities": map[string]any{},
	}
	params["protocolVersion"] = 1
	if _, err := c.call(ctx, "initialize", params); err == nil || !unsupportedProtocol(err) {
		return err
	}
	params["protocolVersion"] = 2
	_, err := c.call(ctx, "initialize", params)
	return err
}

func unsupportedProtocol(err error) bool {
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "protocol version") || strings.Contains(msg, "protocolversion")
}

func stderrNote(stderr *strings.Builder) string {
	msg := strings.TrimSpace(stderr.String())
	if msg == "" {
		return ""
	}
	return ": " + msg
}

func isAuthError(err error) bool {
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "authentication") ||
		strings.Contains(msg, "unauthorized") ||
		strings.Contains(msg, "not authenticated") ||
		strings.Contains(msg, "auth required") ||
		strings.Contains(msg, "login")
}

type rpcError struct {
	code   int
	msg    string
	detail string
}

func (e *rpcError) Error() string {
	msg := e.msg
	if msg == "" {
		msg = fmt.Sprintf("agent error %d", e.code)
	}
	if e.detail != "" && !strings.Contains(msg, e.detail) {
		return msg + ": " + e.detail
	}
	return msg
}

func methodMissing(err error) bool {
	var rpc *rpcError
	if errors.As(err, &rpc) && (rpc.code == -32601 || strings.Contains(strings.ToLower(rpc.msg), "method not found")) {
		return true
	}
	return strings.Contains(strings.ToLower(err.Error()), "method not found")
}

type acpMsg struct {
	ID     json.RawMessage `json:"id"`
	Method string          `json:"method"`
	Params json.RawMessage `json:"params"`
	Result json.RawMessage `json:"result"`
	Error  *struct {
		Code    int             `json:"code"`
		Message string          `json:"message"`
		Data    json.RawMessage `json:"data"`
	} `json:"error"`
}

type acpConn struct {
	w      io.WriteCloser
	r      *bufio.Scanner
	mu     sync.Mutex
	next   int64
	wait   map[string]chan acpMsg
	write  sync.Mutex
	chunks []string
	auth   []string
	closed chan struct{}
	err    error
}

func newACP(w io.WriteCloser, r io.Reader) *acpConn {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 64*1024), 2<<20)
	return &acpConn{
		w:      w,
		r:      sc,
		next:   1,
		wait:   map[string]chan acpMsg{},
		closed: make(chan struct{}),
	}
}

func (c *acpConn) read() {
	defer close(c.closed)
	for c.r.Scan() {
		line := strings.TrimSpace(c.r.Text())
		if line == "" || !strings.HasPrefix(line, "{") {
			continue
		}
		var msg acpMsg
		if json.Unmarshal([]byte(line), &msg) != nil {
			continue
		}
		if msg.Method != "" && idKey(msg.ID) != "" {
			c.reply(msg)
			continue
		}
		if msg.Method != "" {
			c.note(msg)
			continue
		}
		if key := idKey(msg.ID); key != "" {
			c.mu.Lock()
			ch := c.wait[key]
			c.mu.Unlock()
			if ch != nil {
				ch <- msg
			}
		}
	}
	c.mu.Lock()
	c.err = c.r.Err()
	if c.err == nil {
		c.err = io.EOF
	}
	for id, ch := range c.wait {
		close(ch)
		delete(c.wait, id)
	}
	c.mu.Unlock()
}

func (c *acpConn) reply(msg acpMsg) {
	var result any
	switch msg.Method {
	case "session/request_permission":
		result = map[string]any{"outcome": map[string]any{"outcome": "cancelled"}}
	default:
		c.send(map[string]any{
			"jsonrpc": "2.0",
			"id":      msg.ID,
			"error":   map[string]any{"code": -32601, "message": "selfship does not provide " + msg.Method},
		})
		return
	}
	c.send(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": result})
}

func (c *acpConn) note(msg acpMsg) {
	if msg.Method != "session/update" {
		return
	}
	text := messageChunk(msg.Params)
	if text == "" {
		return
	}
	c.mu.Lock()
	c.chunks = append(c.chunks, text)
	c.mu.Unlock()
}

func (c *acpConn) call(ctx context.Context, method string, params any) (json.RawMessage, error) {
	c.mu.Lock()
	id := c.next
	c.next++
	key := strconv.FormatInt(id, 10)
	ch := make(chan acpMsg, 1)
	c.wait[key] = ch
	c.mu.Unlock()
	defer func() {
		c.mu.Lock()
		delete(c.wait, key)
		c.mu.Unlock()
	}()
	if err := c.send(map[string]any{"jsonrpc": "2.0", "id": id, "method": method, "params": params}); err != nil {
		return nil, err
	}
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case msg, ok := <-ch:
		if !ok {
			return nil, fmt.Errorf("the agent closed the connection")
		}
		return c.finish(method, msg)
	case <-c.closed:
		select {
		case msg, ok := <-ch:
			if ok {
				return c.finish(method, msg)
			}
		default:
		}
		return nil, fmt.Errorf("the agent closed the connection")
	}
}

func (c *acpConn) finish(method string, msg acpMsg) (json.RawMessage, error) {
	if msg.Error != nil && (msg.Error.Message != "" || msg.Error.Code != 0) {
		return nil, &rpcError{code: msg.Error.Code, msg: msg.Error.Message, detail: errorDetail(msg.Error.Data)}
	}
	if method == "initialize" {
		c.rememberAuth(msg.Result)
	}
	return msg.Result, nil
}

func (c *acpConn) rememberAuth(raw json.RawMessage) {
	var doc struct {
		AuthMethods []struct {
			ID   string   `json:"id"`
			Args []string `json:"args"`
		} `json:"authMethods"`
	}
	if json.Unmarshal(raw, &doc) != nil {
		return
	}
	var ids []string
	for _, method := range doc.AuthMethods {
		if method.ID != "" && len(method.Args) == 0 {
			ids = append(ids, method.ID)
		}
	}
	c.mu.Lock()
	c.auth = ids
	c.mu.Unlock()
}

func (c *acpConn) authMethod() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, id := range c.auth {
		if id == "cursor_login" {
			return id
		}
	}
	if len(c.auth) > 0 {
		return c.auth[0]
	}
	return ""
}

func (c *acpConn) text() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return strings.Join(c.chunks, "")
}

func (c *acpConn) send(v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	c.write.Lock()
	defer c.write.Unlock()
	_, err = c.w.Write(append(b, '\n'))
	return err
}

func (c *acpConn) applyModel(ctx context.Context, sessionID, model string, created json.RawMessage) error {
	model = strings.TrimSpace(model)
	if model == "" {
		return nil
	}
	if configID, ok := modelConfigID(created, model); ok {
		_, err := c.call(ctx, "session/set_config_option", map[string]any{
			"sessionId": sessionID,
			"configId":  configID,
			"value":     model,
		})
		return err
	}
	chosen := model
	resolved, ok := resolveListedModel(created, model)
	if ok {
		chosen = resolved
	}
	_, err := c.call(ctx, "session/set_model", map[string]any{
		"sessionId": sessionID,
		"modelId":   chosen,
	})
	if err == nil || (!ok && !modelListed(created, model) && methodMissing(err)) {
		return nil
	}
	return err
}

// resolveListedModel maps a saved model name onto a session/new catalog id.
// Cursor's catalog ids look like grok-4.7[context=256k,reasoning_effort=high,fast=true]
// while the settings name is the display name plus an effort, grok-4.7-high.
func resolveListedModel(raw json.RawMessage, want string) (string, bool) {
	want = strings.TrimSpace(want)
	if want == "" {
		return "", false
	}
	models := availableModels(raw)
	for _, item := range models {
		if item.ID == want {
			return item.ID, true
		}
	}
	var named []listedModel
	for _, item := range models {
		if item.Name == want {
			named = append(named, item)
		}
	}
	if id, ok := chooseModel(named, ""); ok {
		return id, true
	}
	family, effort, ok := splitModelEffort(want)
	if !ok {
		return "", false
	}
	var familyMatches []listedModel
	for _, item := range models {
		name := item.Name
		if name == "" {
			name = modelFamily(item.ID)
		}
		if name == family || modelFamily(item.ID) == family {
			familyMatches = append(familyMatches, item)
		}
	}
	return chooseModel(familyMatches, effort)
}

type listedModel struct {
	ID   string
	Name string
}

func availableModels(raw json.RawMessage) []listedModel {
	var doc struct {
		Models struct {
			Available []struct {
				ModelID string `json:"modelId"`
				Name    string `json:"name"`
			} `json:"availableModels"`
		} `json:"models"`
	}
	if json.Unmarshal(raw, &doc) != nil {
		return nil
	}
	out := make([]listedModel, 0, len(doc.Models.Available))
	for _, item := range doc.Models.Available {
		if item.ModelID == "" {
			continue
		}
		out = append(out, listedModel{ID: item.ModelID, Name: item.Name})
	}
	return out
}

func chooseModel(cands []listedModel, effort string) (string, bool) {
	if effort != "" {
		var matched []listedModel
		for _, item := range cands {
			if modelEffortValue(item.ID) == effort {
				matched = append(matched, item)
			}
		}
		cands = matched
	}
	if len(cands) == 0 {
		return "", false
	}
	if len(cands) == 1 {
		return cands[0].ID, true
	}
	for _, item := range cands {
		if v, ok := modelParam(item.ID, "fast"); ok && v == "true" {
			return item.ID, true
		}
	}
	return cands[0].ID, true
}

func modelFamily(id string) string {
	if i := strings.IndexByte(id, '['); i > 0 {
		return id[:i]
	}
	return id
}

func splitModelEffort(model string) (string, string, bool) {
	for _, name := range []string{"xhigh", "high", "medium", "low"} {
		suffix := "-" + name
		if strings.HasSuffix(model, suffix) && len(model) > len(suffix) {
			return strings.TrimSuffix(model, suffix), name, true
		}
	}
	return "", "", false
}

func modelEffortValue(id string) string {
	for _, key := range []string{"reasoning_effort", "effort", "reasoning"} {
		if v, ok := modelParam(id, key); ok {
			return v
		}
	}
	return ""
}

func modelParam(id, key string) (string, bool) {
	start := strings.IndexByte(id, '[')
	end := strings.LastIndexByte(id, ']')
	if start < 0 || end <= start {
		return "", false
	}
	for _, part := range strings.Split(id[start+1:end], ",") {
		k, v, found := strings.Cut(strings.TrimSpace(part), "=")
		if found && k == key {
			return v, true
		}
	}
	return "", false
}

func errorDetail(raw json.RawMessage) string {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || bytes.Equal(raw, []byte("null")) {
		return ""
	}
	var doc struct {
		Message string `json:"message"`
	}
	if json.Unmarshal(raw, &doc) == nil && strings.TrimSpace(doc.Message) != "" {
		return strings.TrimSpace(doc.Message)
	}
	var text string
	if json.Unmarshal(raw, &text) == nil {
		return strings.TrimSpace(text)
	}
	return ""
}

func modelConfigID(raw json.RawMessage, model string) (string, bool) {
	var doc struct {
		ConfigOptions []struct {
			ID       string `json:"id"`
			ConfigID string `json:"configId"`
			Category string `json:"category"`
			Options  []struct {
				Value string `json:"value"`
			} `json:"options"`
		} `json:"configOptions"`
	}
	if json.Unmarshal(raw, &doc) != nil {
		return "", false
	}
	for _, opt := range doc.ConfigOptions {
		if opt.Category != "model" {
			continue
		}
		id := opt.ConfigID
		if id == "" {
			id = opt.ID
		}
		if id == "" {
			continue
		}
		for _, choice := range opt.Options {
			if choice.Value == model {
				return id, true
			}
		}
	}
	return "", false
}

// unlistedModel explains a rejected model that the session's catalog does not
// offer. A saved id can come from a captured chat whose parameters the agent
// does not list, such as Cursor's fast=false.
func unlistedModel(raw json.RawMessage, model string) string {
	model = strings.TrimSpace(model)
	if model == "" || len(availableModels(raw)) == 0 {
		return ""
	}
	if _, ok := resolveListedModel(raw, model); ok {
		return ""
	}
	if _, ok := modelConfigID(raw, model); ok {
		return ""
	}
	return fmt.Sprintf("The agent does not offer the model %s. Open Settings → Evaluation, press Refresh models, and choose one from the list.", model)
}

func modelListed(raw json.RawMessage, model string) bool {
	var doc struct {
		Models struct {
			Available []struct {
				ModelID string `json:"modelId"`
			} `json:"availableModels"`
		} `json:"models"`
	}
	if json.Unmarshal(raw, &doc) != nil {
		return false
	}
	for _, item := range doc.Models.Available {
		if item.ModelID == model {
			return true
		}
	}
	return false
}

func messageChunk(params json.RawMessage) string {
	var doc struct {
		Update struct {
			SessionUpdate string          `json:"sessionUpdate"`
			Content       json.RawMessage `json:"content"`
		} `json:"update"`
	}
	if json.Unmarshal(params, &doc) != nil || doc.Update.SessionUpdate != "agent_message_chunk" {
		return ""
	}
	var one struct {
		Text string `json:"text"`
	}
	if json.Unmarshal(doc.Update.Content, &one) == nil && one.Text != "" {
		return one.Text
	}
	var many []struct {
		Text string `json:"text"`
	}
	if json.Unmarshal(doc.Update.Content, &many) != nil {
		return ""
	}
	var b strings.Builder
	for _, item := range many {
		b.WriteString(item.Text)
	}
	return b.String()
}

func stopReason(raw json.RawMessage) string {
	var doc struct {
		StopReason string `json:"stopReason"`
	}
	if json.Unmarshal(raw, &doc) != nil {
		return ""
	}
	return doc.StopReason
}

func idKey(raw json.RawMessage) string {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || bytes.Equal(raw, []byte("null")) {
		return ""
	}
	if raw[0] == '"' {
		var s string
		if json.Unmarshal(raw, &s) == nil {
			return s
		}
	}
	return string(raw)
}

type limitedWriter struct {
	w *strings.Builder
	n int
}

func (l *limitedWriter) Write(p []byte) (int, error) {
	if l.w.Len() < l.n {
		remain := l.n - l.w.Len()
		if len(p) > remain {
			p = p[:remain]
		}
		_, _ = l.w.Write(p)
	}
	return len(p), nil
}
