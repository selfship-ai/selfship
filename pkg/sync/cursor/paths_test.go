package cursor

import (
	"path/filepath"
	"testing"
)

func TestSanitizeWorkspacePath(t *testing.T) {
	tests := []struct {
		in   string
		want string
	}{
		{"/Users/rabbit/workspace/selfship.ai/learn", "Users-rabbit-workspace-selfship-ai-learn"},
		{"/tmp/foo", "tmp-foo"},
	}
	for _, tc := range tests {
		got := SanitizeWorkspacePath(tc.in)
		if got != tc.want {
			t.Errorf("SanitizeWorkspacePath(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestFileURIToPath(t *testing.T) {
	got := fileURIToPath("file:///Users/rabbit/workspace/selfship.ai/learn")
	want := filepath.Clean("/Users/rabbit/workspace/selfship.ai/learn")
	if got != want {
		t.Errorf("fileURIToPath = %q, want %q", got, want)
	}
}

func TestRoleFromType(t *testing.T) {
	if roleFromType(1) != RoleUser {
		t.Fatal("type 1 should be user")
	}
	if roleFromType(2) != RoleAssistant {
		t.Fatal("type 2 should be assistant")
	}
}

func TestParseTranscriptLine(t *testing.T) {
	line := `{"role":"user","message":{"content":[{"type":"text","text":"hello world"}]}}`
	msg, ok, err := parseTranscriptLine(line, 1)
	if err != nil || !ok {
		t.Fatalf("parseTranscriptLine: ok=%v err=%v", ok, err)
	}
	if msg.Text != "hello world" || msg.Role != RoleUser || msg.Kind != "user_text" {
		t.Fatalf("unexpected message: %+v", msg)
	}

	toolLine := `{"role":"assistant","message":{"content":[{"type":"text","text":"hi"},{"type":"tool_use","name":"Read","input":{"path":"a.go"}}]}}`
	blocks, err := parseTranscriptBlocks(toolLine, 2)
	if err != nil {
		t.Fatal(err)
	}
	if len(blocks) != 2 || blocks[1].Kind != "tool_call" || blocks[1].ToolName != "Read" {
		t.Fatalf("blocks = %+v", blocks)
	}
}
