package skills

import (
	"encoding/json"
	"path"
	"regexp"
	"strconv"
	"strings"
)

// Action types. Every agent's tool call is reduced to one of these.
const (
	ActionShell = "shell"
	ActionRead  = "read"
	ActionWrite = "write"
	ActionOther = "other"
)

// Action is one tool call the agent made, in a shape that does not depend on
// which agent made it.
type Action struct {
	Name    string   `json:"name"`
	Type    string   `json:"type"`
	Command string   `json:"command,omitempty"` // the shell command as the agent sent it
	Paths   []string `json:"paths,omitempty"`   // files a read or write call names
	Failed  bool     `json:"failed,omitempty"`
}

// Commands is the action's shell command split into simple commands, with
// navigation dropped. See SplitCommand.
func (a Action) Commands() []string {
	if a.Type != ActionShell {
		return nil
	}
	return SplitCommand(a.Command)
}

var (
	shellTools = set("bash", "shell", "exec_command", "shell_command", "local_shell", "local_shell_call",
		"run_terminal_cmd", "run_terminal_command", "run_terminal_command_v2", "terminal",
		"execute_bash", "execute_command", "run_command", "run_shell_command")
	readTools = set("read", "read_file", "read_file_v2", "view", "view_file", "notebookread", "read_many_files")
	// editorTools take a "command" that says whether they read or write.
	editorTools = set("str_replace_editor", "file_editor", "text_editor", "str_replace_based_edit_tool")
	writeTools  = set("edit", "multiedit", "write", "notebookedit", "strreplace", "str_replace", "edit_file",
		"edit_file_v2", "search_replace", "write_file", "create_file", "patch", "apply_patch", "delete_file",
		"delete", "replace", "write_to_file", "replace_in_file")
	pathKeys = []string{"file_path", "path", "filePath", "target_file", "targetFile", "relativeWorkspacePath",
		"notebook_path", "filename", "file", "absolute_path"}
	patchFile = regexp.MustCompile(`(?m)^\*\*\* (?:Add|Update|Delete) File: (.+)$`)
)

func set(names ...string) map[string]bool {
	out := make(map[string]bool, len(names))
	for _, n := range names {
		out[n] = true
	}
	return out
}

// NormalizeCall reduces one stored tool call to an Action. agent is the
// messages.tool column (claude_code, codex, cursor, goose, hermes, openhands),
// name is tool_name, and input is the payload's input as JSON. input may be
// cut short; fields are then read from the text that is left.
func NormalizeCall(agent, name, input string) Action {
	args := parseArgs(input)
	if agent == "openhands" || name == "" {
		if n, inner, ok := unwrapToolCall(args); ok {
			if name == "" {
				name = n
			}
			args = inner
		}
	}
	a := Action{Name: name, Type: ActionOther}
	base := toolBase(name)
	switch {
	case shellTools[base]:
		a.Type = ActionShell
		a.Command = commandOf(args, input)
	case editorTools[base]:
		if strings.EqualFold(stringField(args, input, "command"), "view") {
			a.Type = ActionRead
		} else {
			a.Type = ActionWrite
		}
		a.Paths = pathsOf(args, input)
	case readTools[base]:
		a.Type = ActionRead
		a.Paths = pathsOf(args, input)
	case writeTools[base]:
		a.Type = ActionWrite
		a.Paths = pathsOf(args, input)
	}
	return a
}

// toolBase lowercases a tool name and drops an extension prefix such as
// goose's "developer__". MCP tools keep their last segment.
func toolBase(name string) string {
	name = strings.ToLower(strings.TrimSpace(name))
	if i := strings.LastIndex(name, "__"); i >= 0 {
		name = name[i+2:]
	}
	return name
}

// parseArgs decodes input as an object. A JSON string is kept as the
// "input" key so a patch sent as plain text can still be read.
func parseArgs(input string) map[string]any {
	input = strings.TrimSpace(input)
	if input == "" {
		return nil
	}
	var v any
	if err := json.Unmarshal([]byte(input), &v); err != nil {
		return nil
	}
	switch t := v.(type) {
	case map[string]any:
		return t
	case string:
		var inner map[string]any
		if err := json.Unmarshal([]byte(t), &inner); err == nil {
			return inner
		}
		return map[string]any{"input": t}
	}
	return nil
}

// unwrapToolCall reads an LLM tool call object ({"name","arguments"} or
// {"function":{"name","arguments"}}), which OpenHands stores as the input.
func unwrapToolCall(args map[string]any) (string, map[string]any, bool) {
	if args == nil {
		return "", nil, false
	}
	call := args
	if fn, ok := args["function"].(map[string]any); ok {
		call = fn
	}
	raw, ok := call["arguments"]
	if !ok {
		return "", nil, false
	}
	name, _ := call["name"].(string)
	switch v := raw.(type) {
	case map[string]any:
		return name, v, true
	case string:
		var inner map[string]any
		if err := json.Unmarshal([]byte(v), &inner); err == nil {
			return name, inner, true
		}
	}
	return name, nil, true
}

func commandOf(args map[string]any, input string) string {
	for _, key := range []string{"command", "cmd"} {
		switch v := args[key].(type) {
		case string:
			return strings.TrimSpace(v)
		case []any:
			return argvCommand(v)
		}
	}
	if args == nil {
		if s := looseField(input, "command"); s != "" {
			return s
		}
		return looseField(input, "cmd")
	}
	return ""
}

// argvCommand turns ["bash","-lc","go test ./..."] into its script, and any
// other argv into one line.
func argvCommand(v []any) string {
	argv := make([]string, 0, len(v))
	for _, x := range v {
		if s, ok := x.(string); ok {
			argv = append(argv, s)
		}
	}
	if len(argv) >= 3 && isShell(argv[0]) && isScriptFlag(argv[1]) {
		return strings.TrimSpace(argv[2])
	}
	for i, s := range argv {
		if strings.ContainsAny(s, " \t") {
			argv[i] = strconv.Quote(s)
		}
	}
	return strings.Join(argv, " ")
}

func stringField(args map[string]any, input, key string) string {
	if s, ok := args[key].(string); ok {
		return strings.TrimSpace(s)
	}
	if args == nil {
		return looseField(input, key)
	}
	return ""
}

func pathsOf(args map[string]any, input string) []string {
	var out []string
	seen := map[string]bool{}
	add := func(p string) {
		p = strings.TrimSpace(p)
		if p != "" && !seen[p] {
			seen[p] = true
			out = append(out, p)
		}
	}
	for _, key := range pathKeys {
		add(stringField(args, input, key))
	}
	for _, key := range []string{"paths", "files", "file_paths"} {
		if list, ok := args[key].([]any); ok {
			for _, x := range list {
				if s, ok := x.(string); ok {
					add(s)
				}
			}
		}
	}
	// apply_patch and multi-file patches name files inside the patch text.
	// Cut-short JSON still has its newlines escaped.
	text := input
	if args == nil {
		text = strings.ReplaceAll(input, `\n`, "\n")
	}
	for _, key := range []string{"input", "patch"} {
		if s, ok := args[key].(string); ok {
			text = s
			break
		}
	}
	for _, m := range patchFile.FindAllStringSubmatch(text, -1) {
		add(m[1])
	}
	return out
}

// looseFields match "key":"value" for every key NormalizeCall reads.
var looseFields = func() map[string]*regexp.Regexp {
	out := map[string]*regexp.Regexp{}
	for _, key := range append([]string{"command", "cmd"}, pathKeys...) {
		out[key] = regexp.MustCompile(`"` + regexp.QuoteMeta(key) + `"\s*:\s*"((?:[^"\\]|\\.)*)"`)
	}
	return out
}()

// looseField reads "key":"value" from JSON that was cut short.
func looseField(input, key string) string {
	re, ok := looseFields[key]
	if !ok {
		return ""
	}
	m := re.FindStringSubmatch(input)
	if m == nil {
		return ""
	}
	var s string
	if err := json.Unmarshal([]byte(`"`+m[1]+`"`), &s); err != nil {
		return ""
	}
	return strings.TrimSpace(s)
}

var exitLine = regexp.MustCompile(`(?mi)^\s*(?:exit code:?|process exited with code|exited with code)\s*(-?\d+)`)

// ResultFailed reports a tool result that failed: the agent flagged it as an
// error, or it carries a non-zero exit code, either as a field of the output
// (exitCode) or as the "Exit code N" line Claude Code and Codex print.
func ResultFailed(isError bool, exitCode, head string) bool {
	if isError {
		return true
	}
	if code, err := strconv.Atoi(strings.TrimSpace(exitCode)); err == nil {
		return code != 0
	}
	if m := exitLine.FindStringSubmatch(head); m != nil {
		code, err := strconv.Atoi(m[1])
		return err == nil && code != 0
	}
	return false
}

// navigation is dropped from commands: it reads or moves around and says
// little about the job.
var navigation = set("cd", "ls", "ll", "la", "pwd", "cat", "bat", "head", "tail", "less", "more", "grep", "egrep",
	"rg", "ag", "ack", "find", "fd", "wc", "echo", "printf", "which", "type", "tree", "sort", "uniq", "cut",
	"tr", "sed", "awk", "jq", "tee", "xargs", "sleep", "true", "false", ":", "clear", "file", "stat", "du",
	"df", "pushd", "popd", "export", "set", "unset", "source", ".", "date", "whoami", "env", "test", "[",
	"realpath", "dirname", "basename", "column", "nl", "diff", "cmp", "history", "read", "exit")

// wrappers run the command that follows them.
var wrappers = set("sudo", "time", "nohup", "exec", "command", "nice", "caffeinate")

// prefixKeywords come before a command in shell control flow; the command
// after them is kept. blockKeywords open or close a block and are dropped
// with the rest of their segment.
var (
	prefixKeywords = set("do", "then", "else", "elif", "if", "while", "until", "!", "{", "(")
	blockKeywords  = set("for", "select", "case", "done", "fi", "esac", "}", ")", ";;", "function")
)

// SplitCommand splits a shell command into simple commands. It splits on
// &&, ||, ;, | and newlines, strips VAR=value prefixes and wrappers such as
// sudo, unwraps bash -lc '…', and drops navigation (cd, ls, grep, cat, …).
// Each command keeps its arguments; CommandKey shortens it.
func SplitCommand(cmd string) []string {
	return splitCommand(cmd, 0)
}

func splitCommand(cmd string, depth int) []string {
	var out []string
	for _, seg := range splitSegments(cmd) {
		tokens := shellFields(seg)
		start := 0
		for start < len(tokens) {
			t := tokens[start]
			switch {
			case isAssignment(t):
				start++
			case wrappers[t] || prefixKeywords[t]:
				start++
			case t == "timeout" && start+1 < len(tokens):
				start += 2
			default:
				goto done
			}
		}
	done:
		if start >= len(tokens) {
			continue
		}
		tokens = tokens[start:]
		if blockKeywords[tokens[0]] {
			continue
		}
		if isShell(tokens[0]) && len(tokens) >= 3 && isScriptFlag(tokens[1]) && depth < 3 {
			out = append(out, splitCommand(unquote(tokens[2]), depth+1)...)
			continue
		}
		name := path.Base(unquote(tokens[0]))
		if navigation[name] || strings.HasPrefix(name, "#") {
			continue
		}
		out = append(out, strings.Join(tokens, " "))
	}
	return out
}

// CommandKey is a command and its subcommand: "git status", "supabase db",
// "./scripts/x.sh deploy", "python -m pytest", "npm run build".
func CommandKey(cmd string) string {
	tokens := shellFields(cmd)
	if len(tokens) == 0 {
		return ""
	}
	name := unquote(tokens[0])
	if strings.HasPrefix(name, "/") {
		name = path.Base(name)
	}
	parts := []string{name}
	rest := tokens[1:]
	if name == "git" {
		// git -C <dir> and git -c <k=v> take a value before the subcommand.
		for len(rest) >= 2 && (rest[0] == "-C" || rest[0] == "-c") {
			rest = rest[2:]
		}
	}
	if len(rest) == 0 {
		return name
	}
	sub := unquote(rest[0])
	switch {
	case sub == "-m" && len(rest) >= 2:
		return name + " -m " + unquote(rest[1])
	case strings.HasPrefix(sub, "-") || strings.ContainsAny(sub, "/=.$\"'`") || sub == "":
		return name
	}
	parts = append(parts, sub)
	if (sub == "run" || sub == "exec" || sub == "x" || sub == "dlx") && len(rest) >= 2 {
		next := unquote(rest[1])
		if !strings.HasPrefix(next, "-") && !strings.ContainsAny(next, "/=$\"'`") {
			parts = append(parts, next)
		}
	}
	return strings.Join(parts, " ")
}

func isShell(s string) bool {
	switch path.Base(unquote(s)) {
	case "bash", "sh", "zsh", "dash", "fish":
		return true
	}
	return false
}

// isScriptFlag matches -c, -lc, -ic, -ec and similar.
func isScriptFlag(s string) bool {
	return strings.HasPrefix(s, "-") && !strings.HasPrefix(s, "--") && strings.HasSuffix(s, "c")
}

func isAssignment(t string) bool {
	i := strings.IndexByte(t, '=')
	if i <= 0 {
		return false
	}
	for j, r := range t[:i] {
		if !(r == '_' || (r >= 'A' && r <= 'Z') || (r >= 'a' && r <= 'z') || (j > 0 && r >= '0' && r <= '9')) {
			return false
		}
	}
	return true
}

// splitSegments splits on top-level &&, ||, ;, |, & and newlines, outside quotes.
func splitSegments(cmd string) []string {
	var out []string
	var cur strings.Builder
	var quote rune
	escaped := false
	flush := func() {
		if s := strings.TrimSpace(cur.String()); s != "" {
			out = append(out, s)
		}
		cur.Reset()
	}
	runes := []rune(cmd)
	var heredocs []string // delimiters whose bodies start after this line
	depth := 0            // open $( substitutions, whose separators do not split
	for i := 0; i < len(runes); i++ {
		r := runes[i]
		if quote != '\'' && !escaped {
			if r == '$' && i+1 < len(runes) && runes[i+1] == '(' {
				depth++
				cur.WriteString("$(")
				i++
				continue
			}
			if r == ')' && depth > 0 {
				depth--
				cur.WriteRune(r)
				continue
			}
		}
		if depth > 0 {
			if r == '\\' {
				escaped = !escaped
			} else {
				escaped = false
			}
			cur.WriteRune(r)
			continue
		}
		if r == '\n' && quote == 0 && !escaped && len(heredocs) > 0 {
			flush()
			i = skipHeredocs(runes, i+1, heredocs) - 1
			heredocs = nil
			continue
		}
		if r == '<' && quote == 0 && !escaped && i+1 < len(runes) && runes[i+1] == '<' &&
			(i+2 >= len(runes) || runes[i+2] != '<') {
			if delim, n := heredocDelimiter(runes[i+2:]); delim != "" {
				heredocs = append(heredocs, delim)
				cur.WriteString("<<" + delim)
				i += 1 + n
				continue
			}
		}
		switch {
		case escaped:
			escaped = false
			cur.WriteRune(r)
		case r == '\\' && quote != '\'':
			escaped = true
			if i+1 < len(runes) && runes[i+1] == '\n' {
				i++ // a line continuation joins the lines
				escaped = false
				cur.WriteRune(' ')
				continue
			}
			cur.WriteRune(r)
		case quote != 0:
			if r == quote {
				quote = 0
			}
			cur.WriteRune(r)
		case r == '\'' || r == '"' || r == '`':
			quote = r
			cur.WriteRune(r)
		case r == ';' || r == '\n' || r == '|':
			flush()
		case r == '&':
			// Keep redirections such as 2>&1 and &> in the segment.
			prev := rune(0)
			if i > 0 {
				prev = runes[i-1]
			}
			next := rune(0)
			if i+1 < len(runes) {
				next = runes[i+1]
			}
			if prev == '>' || next == '>' {
				cur.WriteRune(r)
				continue
			}
			flush()
		default:
			cur.WriteRune(r)
		}
	}
	flush()
	return out
}

// heredocDelimiter reads the word after "<<": optional "-", optional quotes.
// n is how many runes it used.
func heredocDelimiter(rs []rune) (string, int) {
	i := 0
	if i < len(rs) && rs[i] == '-' {
		i++
	}
	for i < len(rs) && (rs[i] == ' ' || rs[i] == '\t') {
		i++
	}
	var q rune
	if i < len(rs) && (rs[i] == '\'' || rs[i] == '"') {
		q = rs[i]
		i++
	}
	start := i
	for i < len(rs) {
		r := rs[i]
		if q != 0 && r == q {
			break
		}
		if q == 0 && !(r == '_' || r == '-' || (r >= 'A' && r <= 'Z') || (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9')) {
			break
		}
		i++
	}
	word := string(rs[start:i])
	if q != 0 && i < len(rs) {
		i++
	}
	return word, i
}

// skipHeredocs returns the index after the body of each heredoc in turn,
// starting at from. A body ends at a line that is its delimiter.
func skipHeredocs(rs []rune, from int, delims []string) int {
	i := from
	for _, d := range delims {
		for i < len(rs) {
			end := i
			for end < len(rs) && rs[end] != '\n' {
				end++
			}
			line := strings.TrimSpace(string(rs[i:end]))
			i = end + 1
			if line == d {
				break
			}
		}
	}
	if i > len(rs) {
		i = len(rs)
	}
	return i
}

// shellFields splits on whitespace outside quotes and drops redirections.
// Quotes stay on the token so the text can be shown as it was written.
func shellFields(seg string) []string {
	var out []string
	var cur strings.Builder
	var quote rune
	escaped := false
	flush := func() {
		if cur.Len() > 0 {
			out = append(out, cur.String())
			cur.Reset()
		}
	}
	for _, r := range seg {
		switch {
		case escaped:
			escaped = false
			cur.WriteRune(r)
		case r == '\\' && quote != '\'':
			escaped = true
			cur.WriteRune(r)
		case quote != 0:
			if r == quote {
				quote = 0
			}
			cur.WriteRune(r)
		case r == '\'' || r == '"':
			quote = r
			cur.WriteRune(r)
		case r == ' ' || r == '\t':
			flush()
		default:
			cur.WriteRune(r)
		}
	}
	flush()
	kept := out[:0]
	skip := false
	for _, t := range out {
		if skip {
			skip = false
			continue
		}
		if isRedirect(t) {
			// "> file" names its target in the next token.
			if strings.TrimLeft(t, "0123456789&") == ">" || strings.TrimLeft(t, "0123456789&") == ">>" || t == "<" {
				skip = true
			}
			continue
		}
		kept = append(kept, t)
	}
	return kept
}

func isRedirect(t string) bool {
	s := strings.TrimLeft(t, "0123456789&")
	return strings.HasPrefix(s, ">") || strings.HasPrefix(s, "<")
}

func unquote(s string) string {
	if len(s) < 2 || s[len(s)-1] != s[0] {
		return s
	}
	switch s[0] {
	case '\'':
		return s[1 : len(s)-1]
	case '"':
		return strings.NewReplacer(`\"`, `"`, `\\`, `\`).Replace(s[1 : len(s)-1])
	}
	return s
}
