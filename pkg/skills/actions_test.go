package skills

import (
	"reflect"
	"strings"
	"testing"
)

func TestNormalizeCallPerAgent(t *testing.T) {
	cases := []struct {
		name, agent, tool, input string
		want                     Action
	}{
		{"claude bash", "claude_code", "Bash", `{"command":"go build ./... && go test ./...","description":"build"}`,
			Action{Name: "Bash", Type: ActionShell, Command: "go build ./... && go test ./..."}},
		{"claude read", "claude_code", "Read", `{"file_path":"/repo/pkg/a.go","limit":20}`,
			Action{Name: "Read", Type: ActionRead, Paths: []string{"/repo/pkg/a.go"}}},
		{"claude edit", "claude_code", "Edit", `{"file_path":"/repo/pkg/a.go","old_string":"x","new_string":"y"}`,
			Action{Name: "Edit", Type: ActionWrite, Paths: []string{"/repo/pkg/a.go"}}},
		{"claude mcp", "claude_code", "mcp__hoop__exec", `{"connection":"db","input":"select 1"}`,
			Action{Name: "mcp__hoop__exec", Type: ActionOther}},
		{"codex exec_command", "codex", "exec_command", `{"cmd":"make test","yield_time_ms":1000}`,
			Action{Name: "exec_command", Type: ActionShell, Command: "make test"}},
		{"codex shell argv", "codex", "shell", `{"command":["bash","-lc","cd /repo && go vet ./..."]}`,
			Action{Name: "shell", Type: ActionShell, Command: "cd /repo && go vet ./..."}},
		{"codex apply_patch", "codex", "apply_patch", `"*** Begin Patch\n*** Update File: pkg/a.go\n@@\n-x\n+y\n*** Add File: pkg/b.go\n+z\n*** End Patch"`,
			Action{Name: "apply_patch", Type: ActionWrite, Paths: []string{"pkg/a.go", "pkg/b.go"}}},
		{"cursor terminal", "cursor", "run_terminal_command_v2", `{"command":"npm run build","cwd":""}`,
			Action{Name: "run_terminal_command_v2", Type: ActionShell, Command: "npm run build"}},
		{"cursor read", "cursor", "read_file_v2", `{"path":"/w/src/x.ts","offset":1}`,
			Action{Name: "read_file_v2", Type: ActionRead, Paths: []string{"/w/src/x.ts"}}},
		{"cursor edit", "cursor", "edit_file_v2", `{"relativeWorkspacePath":"/w/src/x.ts","noCodeblock":true}`,
			Action{Name: "edit_file_v2", Type: ActionWrite, Paths: []string{"/w/src/x.ts"}}},
		{"cursor jsonl shell", "cursor", "Shell", `{"command":"pytest -q","description":"tests"}`,
			Action{Name: "Shell", Type: ActionShell, Command: "pytest -q"}},
		{"cursor jsonl strreplace", "cursor", "StrReplace", `{"path":"/tmp/a.py","old_string":"a","new_string":"b"}`,
			Action{Name: "StrReplace", Type: ActionWrite, Paths: []string{"/tmp/a.py"}}},
		{"goose shell", "goose", "developer__shell", `{"command":"cargo test"}`,
			Action{Name: "developer__shell", Type: ActionShell, Command: "cargo test"}},
		{"goose editor view", "goose", "developer__text_editor", `{"command":"view","path":"/r/main.rs"}`,
			Action{Name: "developer__text_editor", Type: ActionRead, Paths: []string{"/r/main.rs"}}},
		{"goose editor write", "goose", "developer__text_editor", `{"command":"str_replace","path":"/r/main.rs"}`,
			Action{Name: "developer__text_editor", Type: ActionWrite, Paths: []string{"/r/main.rs"}}},
		{"hermes terminal", "hermes", "terminal", `{"command":"which python3 && python3 --version"}`,
			Action{Name: "terminal", Type: ActionShell, Command: "which python3 && python3 --version"}},
		{"hermes patch", "hermes", "patch", `{"mode":"replace","path":"/h/config.yaml","old_string":"a"}`,
			Action{Name: "patch", Type: ActionWrite, Paths: []string{"/h/config.yaml"}}},
		{"hermes write_file", "hermes", "write_file", `{"content":"x","path":"/h/theme.ts"}`,
			Action{Name: "write_file", Type: ActionWrite, Paths: []string{"/h/theme.ts"}}},
		{"openhands tool_call", "openhands", "execute_bash", `{"id":"c1","name":"execute_bash","arguments":"{\"command\":\"poetry run pytest\"}"}`,
			Action{Name: "execute_bash", Type: ActionShell, Command: "poetry run pytest"}},
		{"openhands function", "openhands", "", `{"id":"c2","type":"function","function":{"name":"str_replace_editor","arguments":"{\"command\":\"create\",\"path\":\"/w/app.py\"}"}}`,
			Action{Name: "str_replace_editor", Type: ActionWrite, Paths: []string{"/w/app.py"}}},
		{"cut short", "claude_code", "Write", `{"file_path":"/repo/big.txt","content":"aaaaaaaaaaaaaaaa`,
			Action{Name: "Write", Type: ActionWrite, Paths: []string{"/repo/big.txt"}}},
		{"cut short patch", "codex", "apply_patch", `"*** Begin Patch\n*** Update File: pkg/a.go\n@@\n-xxxxxxxxxxxxxxx`,
			Action{Name: "apply_patch", Type: ActionWrite, Paths: []string{"pkg/a.go"}}},
		{"cut short shell", "cursor", "run_terminal_command_v2", `{"command":"go test ./pkg/...","cwd":"/w","options":{"x":"yyyyy`,
			Action{Name: "run_terminal_command_v2", Type: ActionShell, Command: "go test ./pkg/..."}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := NormalizeCall(c.agent, c.tool, c.input)
			if !reflect.DeepEqual(got, c.want) {
				t.Fatalf("got %+v\nwant %+v", got, c.want)
			}
		})
	}
}

func TestSplitCommand(t *testing.T) {
	cases := []struct {
		in   string
		want []string
	}{
		{"cd /repo && go build ./... && go test ./...", []string{"go build ./...", "go test ./..."}},
		{"FOO=1 BAR=x supabase db push; ls -la", []string{"supabase db push"}},
		{"bash -lc 'cd app && npm test'", []string{"npm test"}},
		{`sh -c "git status | grep foo"`, []string{"git status"}},
		{"go test ./... 2>&1 | tail -20", []string{"go test ./..."}},
		{"sudo systemctl restart nginx || true", []string{"systemctl restart nginx"}},
		{"./scripts/x.sh deploy > out.log &", []string{"./scripts/x.sh deploy"}},
		{"python3 - <<'EOF'\nimport json\nprint(1)\nEOF\nmake lint", []string{"python3 -", "make lint"}},
		{"for f in a b; do\n  go run ./cmd/$f\ndone", []string{"go run ./cmd/$f"}},
		{"cat a.txt\ngrep -r x .", nil},
		{"echo 'a && b'; git push", []string{"git push"}},
		{"for f in $(grep -rl x src | head -5); do go vet $f; done", []string{"go vet $f"}},
		{`kill $(lsof -t -i:8080 | head -1) && make run`, []string{"kill $(lsof -t -i:8080 | head -1)", "make run"}},
	}
	for _, c := range cases {
		got := SplitCommand(c.in)
		if !reflect.DeepEqual(got, c.want) {
			t.Errorf("SplitCommand(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

func TestCommandKey(t *testing.T) {
	cases := map[string]string{
		"git status":                     "git status",
		"git -C /repo log --oneline -5":  "git log",
		"supabase db push --linked":      "supabase db",
		"./scripts/x.sh deploy --prod":   "./scripts/x.sh deploy",
		"go test ./...":                  "go test",
		"python3 -m pytest -q tests":     "python3 -m pytest",
		"npm run build":                  "npm run build",
		"curl -s https://example.com":    "curl",
		"/usr/local/bin/terraform apply": "terraform apply",
		"pytest tests/test_a.py":         "pytest",
		"make":                           "make",
	}
	for in, want := range cases {
		if got := CommandKey(in); got != want {
			t.Errorf("CommandKey(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestResultFailed(t *testing.T) {
	cases := []struct {
		isError    bool
		exit, head string
		want       bool
	}{
		{true, "", "", true},
		{false, "1", "", true},
		{false, "0", "Exit code 1", false}, // the field wins over text
		{false, "", "Exit code 2\nboom", true},
		{false, "", "Chunk ID: 1\nWall time: 1s\nProcess exited with code 1\nOutput:", true},
		{false, "", "Process exited with code 0", false},
		{false, "", "all good", false},
		{false, "-1", "", true},
	}
	for _, c := range cases {
		if got := ResultFailed(c.isError, c.exit, c.head); got != c.want {
			t.Errorf("ResultFailed(%v, %q, %q) = %v", c.isError, c.exit, c.head, got)
		}
	}
}

func TestGroupAttachesActionsAndSplitsSteps(t *testing.T) {
	rows := []TurnRow{
		{ID: 1, Tool: "claude_code", SessionID: "s", Kind: "user_text", Text: "fix the build"},
		{ID: 2, Tool: "claude_code", SessionID: "s", Kind: "user_text", Text: "<system-reminder>ignore me</system-reminder>"},
		{ID: 3, Tool: "claude_code", SessionID: "s", Kind: "assistant_text", Text: "Building."},
		{ID: 4, Tool: "claude_code", SessionID: "s", Kind: "tool_call", ToolName: "Bash", ToolCallID: "a", Input: `{"command":"go build ./..."}`},
		{ID: 5, Tool: "claude_code", SessionID: "s", Kind: "tool_call", ToolName: "Bash", ToolCallID: "b", Input: `{"command":"go test ./..."}`},
		{ID: 6, Tool: "claude_code", SessionID: "s", Kind: "tool_result", ToolCallID: "b", Text: "Exit code 1\nFAIL"},
		{ID: 7, Tool: "claude_code", SessionID: "s", Kind: "tool_result", ToolCallID: "a", Text: "ok"},
		{ID: 8, Tool: "claude_code", SessionID: "s", Kind: "tool_call", ToolName: "Edit", ToolCallID: "c", Input: `{"file_path":"/r/pkg/x/a.go"}`},
		{ID: 9, Tool: "claude_code", SessionID: "s", Kind: "assistant_text", Text: "Fixed."},
		{ID: 10, Tool: "claude_code", SessionID: "s", Kind: "assistant_text", Text: "Fixed."},
		{ID: 11, Tool: "claude_code", SessionID: "s", Kind: "user_text", Text: "now run it"},
		// Results with no id pair with the oldest open call.
		{ID: 12, Tool: "claude_code", SessionID: "s", Kind: "tool_call", ToolName: "Bash", Input: `{"command":"./run.sh"}`},
		{ID: 13, Tool: "claude_code", SessionID: "s", Kind: "tool_result", IsError: true, Text: "denied"},
	}
	ds := Group(rows)
	if len(ds) != 1 {
		t.Fatalf("dialogues = %d", len(ds))
	}
	steps := Steps(ds[0])
	if len(steps) != 2 {
		t.Fatalf("steps = %+v", steps)
	}
	s := steps[0]
	if s.User != "fix the build" || !reflect.DeepEqual(s.Assistant, []string{"Building.", "Fixed."}) {
		t.Fatalf("step 0 text = %q %q", s.User, s.Assistant)
	}
	if s.Counts[ActionShell] != 2 || s.Counts[ActionWrite] != 1 || s.Failed != 1 {
		t.Fatalf("step 0 counts = %v failed = %d", s.Counts, s.Failed)
	}
	if !reflect.DeepEqual(s.Commands, []string{"go build ./...", "go test ./..."}) || !reflect.DeepEqual(s.Files, []string{"/r/pkg/x/a.go"}) {
		t.Fatalf("step 0 commands = %q files = %q", s.Commands, s.Files)
	}
	if !s.Actions[1].Failed || s.Actions[0].Failed {
		t.Fatalf("failure went to the wrong call: %+v", s.Actions)
	}
	if steps[1].User != "now run it" || steps[1].Failed != 1 {
		t.Fatalf("step 1 = %+v", steps[1])
	}
	rendered := renderDialogue(clipDialogue(ds[0]))
	for _, want := range []string{
		"User: fix the build\nAssistant: Building.\nAssistant: Fixed.\n  Ran: go build ./... ▸ go test ./... (1 failed)\n  Edited: pkg/x/a.go\n",
		"User: now run it\n  Ran: ./run.sh (1 failed)\n",
	} {
		if !strings.Contains(rendered, want) {
			t.Fatalf("rendered missing %q:\n%s", want, rendered)
		}
	}
	if strings.Contains(rendered, "ignore me") {
		t.Fatalf("injected text leaked:\n%s", rendered)
	}
}

func TestSequencesCountSessions(t *testing.T) {
	session := func(id string, cmds ...string) Dialogue {
		var acts []Action
		for _, c := range cmds {
			acts = append(acts, Action{Name: "Bash", Type: ActionShell, Command: c})
		}
		return Dialogue{Tool: "cursor", SessionID: id, Turns: []Turn{
			{Role: "user", Text: "deploy"},
			{Role: "assistant", Text: "ok", Actions: acts},
			{Role: "user", Text: "again"},
			{Role: "assistant", Actions: acts},
		}}
	}
	ds := []Dialogue{
		session("a", "go build ./...", "go test ./...", "./deploy.sh prod"),
		session("b", "cd x && go build ./cmd", "go test -run X", "./deploy.sh prod --fast"),
		session("c", "go build ./...", "go test ./..."),
		session("d", "git add .", "git commit -m x", "git push"),
		session("e", "git add -A", "git commit -m y", "git push"),
	}
	seqs := Sequences(ds, 2, 10)
	if len(seqs) != 2 {
		t.Fatalf("sequences = %+v", seqs)
	}
	if got := strings.Join(seqs[0].Commands, " ▸ "); got != "go build ▸ go test" || len(seqs[0].Sessions) != 3 || seqs[0].Count != 6 {
		t.Fatalf("first = %+v", seqs[0])
	}
	if got := strings.Join(seqs[1].Commands, " ▸ "); got != "go build ▸ go test ▸ ./deploy.sh prod" || len(seqs[1].Sessions) != 2 {
		t.Fatalf("second = %+v", seqs[1])
	}
	var b strings.Builder
	writeSequences(&b, seqs)
	if !strings.Contains(b.String(), "- go build ▸ go test — 3 sessions: cursor a; cursor b; cursor c\n") {
		t.Fatalf("prompt section:\n%s", b.String())
	}
}

func TestBatchesRespectCapWithActions(t *testing.T) {
	var acts []Action
	for i := 0; i < 60; i++ {
		acts = append(acts,
			Action{Name: "Bash", Type: ActionShell, Command: "go test ./pkg/" + strings.Repeat("x", 90)},
			Action{Name: "Edit", Type: ActionWrite, Paths: []string{"/repo/pkg/" + strings.Repeat("y", 40) + ".go"}},
			Action{Name: "WebFetch", Type: ActionOther, Failed: true})
	}
	var dialogues []Dialogue
	for i := 0; i < 40; i++ {
		var turns []Turn
		for j := 0; j < 10; j++ {
			turns = append(turns,
				Turn{Role: "user", Text: strings.Repeat("u", maxTurnRunes)},
				Turn{Role: "assistant", Text: strings.Repeat("a", maxTurnRunes), Actions: acts})
		}
		dialogues = append(dialogues, Dialogue{Tool: "cursor", SessionID: "s" + strings.Repeat("0", 3) + string(rune('a'+i)), Turns: turns})
	}
	for _, d := range dialogues {
		clipped := clipDialogue(d)
		body := strings.TrimPrefix(renderDialogue(clipped), "## "+d.Tool+" "+d.SessionID+"\n")
		// Labels and newlines are not counted against the cap.
		runes := len([]rune(body))
		if runes > maxSessionRunes+len(clipped.Turns)*24 {
			t.Fatalf("session renders %d runes", runes)
		}
		if !strings.Contains(body, "  Ran: ") {
			t.Fatalf("actions dropped:\n%s", body)
		}
	}
	batches := Batches(dialogues)
	if len(batches) < 2 {
		t.Fatalf("batches = %d", len(batches))
	}
	for _, batch := range batches {
		n := 0
		for _, d := range batch {
			n += len(renderDialogue(d))
		}
		if n > maxBatchRunes+4*maxSessionRunes {
			t.Fatalf("batch size %d", n)
		}
	}
}

func TestGroupKeepsRepeatedLineAfterToolCalls(t *testing.T) {
	ds := Group([]TurnRow{
		{ID: 1, Tool: "cursor", SessionID: "s", Kind: "user_text", Text: "continue"},
		{ID: 2, Tool: "cursor", SessionID: "s", Kind: "user_text", Text: "continue"}, // stored twice
		{ID: 3, Tool: "cursor", SessionID: "s", Kind: "tool_call", ToolName: "Shell", Input: `{"command":"make"}`},
		{ID: 4, Tool: "cursor", SessionID: "s", Kind: "user_text", Text: "continue"},
		{ID: 5, Tool: "cursor", SessionID: "s", Kind: "tool_call", ToolName: "Shell", Input: `{"command":"make"}`},
	})
	if len(ds) != 1 || len(Steps(ds[0])) != 2 {
		t.Fatalf("dialogues = %+v", ds)
	}
	// MaxID is the newest spoken row, as before tool rows were read.
	if ds[0].MaxID != 4 {
		t.Fatalf("max id = %d", ds[0].MaxID)
	}
}

func TestGroupStripsCursorTimestamps(t *testing.T) {
	ds := Group([]TurnRow{
		{ID: 1, Tool: "cursor", SessionID: "s", Kind: "user_text", Text: "deploy it"},
		{ID: 2, Tool: "cursor", SessionID: "s", Kind: "assistant_text", Text: "Deployed."},
		{ID: 3, Tool: "cursor", SessionID: "s", Kind: "user_text", Text: "<timestamp>Monday, Sep 21, 2026, 2:53 PM</timestamp>\n<system_notification>The following task has finished.</system_notification>"},
		{ID: 4, Tool: "cursor", SessionID: "s", Kind: "user_text", Text: "<timestamp>Monday</timestamp> no, the other cluster"},
	})
	steps := Steps(ds[0])
	if len(steps) != 2 || steps[0].Outcome != OutcomeCorrected || steps[1].User != "no, the other cluster" {
		t.Fatalf("steps = %+v", steps)
	}
}

func TestGroupStripsClaudeCodeWrappers(t *testing.T) {
	ds := Group([]TurnRow{
		{ID: 1, Tool: "claude_code", SessionID: "s", Kind: "user_text", Text: "deploy it"},
		{ID: 2, Tool: "claude_code", SessionID: "s", Kind: "assistant_text", Text: "Deploying."},
		{ID: 3, Tool: "claude_code", SessionID: "s", Kind: "user_text", Text: "[handback-send-enforce] Your report has not been delivered."},
		{ID: 4, Tool: "claude_code", SessionID: "s", Kind: "user_text", Text: "The user sent a new message while you were working:\nno, the other cluster"},
	})
	steps := Steps(ds[0])
	if len(steps) != 2 || steps[0].Outcome != OutcomeCorrected || steps[1].User != "no, the other cluster" {
		t.Fatalf("steps = %+v", steps)
	}
}
