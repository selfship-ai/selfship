package webserver

import (
	"strings"
	"testing"

	"github.com/selfship-ai/selfship/pkg/storage"
)

func TestGroupExtrasCollapsesConsecutiveSteps(t *testing.T) {
	extras := []extraView{
		{Summary: "Thinking"},
		{Summary: "Tool call · Bash"},
		{Summary: "Tool result · Bash"},
	}
	blocks := groupExtras(extras)
	if len(blocks) != 1 {
		t.Fatalf("blocks = %d, want 1 grouped block", len(blocks))
	}
	if blocks[0].Summary != "3 agent steps" || len(blocks[0].Items) != 3 {
		t.Fatalf("group = %+v", blocks[0])
	}
}

func TestGroupExtrasDoesNotMergeSingleStep(t *testing.T) {
	extras := []extraView{{Summary: "Thinking"}}
	blocks := groupExtras(extras)
	if len(blocks) != 1 || len(blocks[0].Items) != 1 || blocks[0].Summary != "Thinking" {
		t.Fatalf("blocks = %+v", blocks)
	}
}

func TestGroupExtrasSplitsNonCollapsibleRuns(t *testing.T) {
	extras := []extraView{
		{Summary: "Tool call · Read"},
		{Summary: "Tool result · Read"},
		{Summary: "weird_kind"},
		{Summary: "Tool call · Bash"},
	}
	blocks := groupExtras(extras)
	if len(blocks) != 3 {
		t.Fatalf("blocks = %d, want 3", len(blocks))
	}
	if blocks[0].Summary != "2 agent steps" || blocks[1].Summary != "weird_kind" {
		t.Fatalf("blocks = %+v", blocks)
	}
}

func TestGroupTurnsOrderingAndAttachment(t *testing.T) {
	msgs := []storage.Message{
		{ID: 1, Kind: storage.KindUserText, Text: "hi", CreatedAt: "2026-01-01T00:00:00Z"},
		{ID: 2, Kind: storage.KindThinking, Text: "plan"},
		{ID: 3, Kind: storage.KindToolCall, ToolName: "Bash", Text: "go test"},
		{ID: 4, Kind: storage.KindAssistantText, Text: "done", CreatedAt: "2026-01-01T00:01:00Z"},
		{ID: 5, Kind: storage.KindToolCall, ToolName: "Read", Text: "x"},
	}
	turns := groupTurns(msgs)
	if len(turns) != 2 {
		t.Fatalf("turns = %d", len(turns))
	}
	if turns[0].Kind != storage.KindUserText || turns[0].Leading != nil {
		t.Fatalf("user turn = %+v", turns[0])
	}
	if len(turns[1].Leading) != 1 || turns[1].Leading[0].Summary != "2 agent steps" {
		t.Fatalf("assistant leading = %+v", turns[1].Leading)
	}
	if len(turns[1].Trailing) != 1 || turns[1].Trailing[0].Items[0].Summary != "Tool call · Read" {
		t.Fatalf("assistant trailing = %+v", turns[1].Trailing)
	}
}

func TestGroupTurnsFlushPendingBeforeUser(t *testing.T) {
	msgs := []storage.Message{
		{ID: 1, Kind: storage.KindAssistantText, Text: "first"},
		{ID: 2, Kind: storage.KindToolCall, ToolName: "Bash", Text: "x"},
		{ID: 3, Kind: storage.KindUserText, Text: "next"},
	}
	turns := groupTurns(msgs)
	if len(turns) != 2 {
		t.Fatalf("turns = %d", len(turns))
	}
	if len(turns[0].Trailing) != 1 || turns[0].Trailing[0].Items[0].Summary != "Tool call · Bash" {
		t.Fatalf("tool should trail assistant: %+v", turns[0].Trailing)
	}
	if turns[1].Kind != storage.KindUserText {
		t.Fatal("user turn missing")
	}
}

func TestCollapsibleExtraPrefixes(t *testing.T) {
	for _, summary := range []string{"Tool call · X", "Tool result · X · error", "Thinking", "System"} {
		if !collapsibleExtra(summary) {
			t.Fatalf("%q should collapse", summary)
		}
	}
	if collapsibleExtra("weird") {
		t.Fatal("unknown summary should not collapse")
	}
}

func TestGroupExtrasEmpty(t *testing.T) {
	if blocks := groupExtras(nil); blocks != nil {
		t.Fatalf("got %v", blocks)
	}
}

func TestGroupTurnsAnchorPreservedInGroup(t *testing.T) {
	msgs := []storage.Message{
		{ID: 10, Kind: storage.KindThinking, Text: "a"},
		{ID: 11, Kind: storage.KindToolCall, ToolName: "Bash", Text: "b"},
		{ID: 12, Kind: storage.KindAssistantText, Text: "ok"},
	}
	turns := groupTurns(msgs)
	if len(turns) != 1 {
		t.Fatalf("turns = %d", len(turns))
	}
	items := turns[0].Leading[0].Items
	if items[0].Anchor != "m-10" || items[1].Anchor != "m-11" {
		t.Fatalf("anchors = %q %q", items[0].Anchor, items[1].Anchor)
	}
	if !strings.HasPrefix(items[0].Anchor, "m-") {
		t.Fatal("anchor format changed")
	}
}
