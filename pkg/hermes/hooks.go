package hermes

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// hookEvents are the shell hooks that mean "read this profile's state.db".
// on_session_end fires when a run finishes. post_llm_call fires at the end of
// a turn, while the session is still open.
var hookEvents = []string{"on_session_end", "post_llm_call"}

// InstallAll writes the Selfship hook and allowlist entry into every ready home.
func InstallAll(root, bridgePath string) error {
	for _, h := range Discover(root) {
		if err := InstallHome(h, bridgePath); err != nil {
			return fmt.Errorf("hermes: install %s: %w", h.Name, err)
		}
	}
	return nil
}

// InstallHome adds the bridge command to one profile and pre-approves it.
func InstallHome(h Home, bridgePath string) error {
	command := BridgeCommand(bridgePath, h.Path)
	if err := ensureHooks(h.Config, command); err != nil {
		return err
	}
	return approveHook(h.Path, command)
}

func ensureHooks(path, command string) error {
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	next := rewriteBridgeCommands(string(data), command)
	for _, event := range hookEvents {
		next = ensureHookEvent(next, event, command)
	}
	if next == string(data) {
		return nil
	}
	if !strings.HasSuffix(next, "\n") {
		next += "\n"
	}
	return os.WriteFile(path, []byte(next), 0o644)
}

// rewriteBridgeCommands points existing Selfship hook lines, and leftover Aptsy
// and sslearn ones, at command. Other hook commands in the file stay as they are.
func rewriteBridgeCommands(content, command string) string {
	quoted := strconv.Quote(command)
	lines := strings.Split(content, "\n")
	for i, line := range lines {
		if !strings.Contains(line, "command:") {
			continue
		}
		if !strings.Contains(line, "selfship-bridge") && !strings.Contains(line, "aptsy-bridge") && !strings.Contains(line, "sslearn-bridge") {
			continue
		}
		idx := strings.Index(line, "command:")
		lines[i] = line[:idx] + "command: " + quoted
	}
	return strings.Join(lines, "\n")
}

func ensureHookEvent(content, event, command string) string {
	if eventHasCommand(content, event, command) {
		return content
	}
	item := "    - command: " + strconv.Quote(command)
	lines := strings.Split(content, "\n")
	hooksAt, sectionEnd := hooksSection(lines)
	if hooksAt < 0 {
		block := "\n# selfship hooks\nhooks:\n  " + event + ":\n" + item + "\n"
		if strings.HasSuffix(content, "\n") || content == "" {
			return content + strings.TrimPrefix(block, "\n")
		}
		return content + block
	}
	eventAt := -1
	for i := hooksAt + 1; i < sectionEnd; i++ {
		if strings.TrimSpace(lines[i]) == event+":" && indentOf(lines[i]) == 2 {
			eventAt = i
			break
		}
	}
	if eventAt < 0 {
		insert := []string{"  " + event + ":", item}
		lines = insertLines(lines, hooksAt+1, insert)
		return strings.Join(lines, "\n")
	}
	insertAt := eventAt + 1
	for i := eventAt + 1; i < sectionEnd; i++ {
		if strings.TrimSpace(lines[i]) == "" {
			insertAt = i
			continue
		}
		if indentOf(lines[i]) <= 2 {
			break
		}
		insertAt = i + 1
	}
	lines = insertLines(lines, insertAt, []string{item})
	return strings.Join(lines, "\n")
}

func eventHasCommand(content, event, command string) bool {
	lines := strings.Split(content, "\n")
	hooksAt, sectionEnd := hooksSection(lines)
	if hooksAt < 0 {
		return false
	}
	inEvent := false
	for i := hooksAt + 1; i < sectionEnd; i++ {
		trim := strings.TrimSpace(lines[i])
		if trim == "" {
			continue
		}
		if indentOf(lines[i]) == 2 && strings.HasSuffix(trim, ":") {
			inEvent = trim == event+":"
			continue
		}
		if inEvent && strings.Contains(lines[i], command) {
			return true
		}
	}
	return false
}

func hooksSection(lines []string) (start, end int) {
	start = -1
	for i, line := range lines {
		if indentOf(line) == 0 && strings.TrimSpace(line) == "hooks:" {
			start = i
			break
		}
	}
	if start < 0 {
		return -1, 0
	}
	end = len(lines)
	for i := start + 1; i < len(lines); i++ {
		if strings.TrimSpace(lines[i]) == "" {
			continue
		}
		if indentOf(lines[i]) == 0 {
			end = i
			break
		}
	}
	return start, end
}

func indentOf(line string) int {
	n := 0
	for _, r := range line {
		if r == ' ' {
			n++
			continue
		}
		if r == '\t' {
			n += 2
			continue
		}
		break
	}
	return n
}

func insertLines(lines []string, at int, extra []string) []string {
	if at > len(lines) {
		at = len(lines)
	}
	out := make([]string, 0, len(lines)+len(extra))
	out = append(out, lines[:at]...)
	out = append(out, extra...)
	out = append(out, lines[at:]...)
	return out
}

type allowlist struct {
	Approvals []allowEntry `json:"approvals"`
}

type allowEntry struct {
	Event                 string `json:"event"`
	Command               string `json:"command"`
	ApprovedAt            string `json:"approved_at"`
	ScriptMtimeAtApproval string `json:"script_mtime_at_approval,omitempty"`
}

func approveHook(home, command string) error {
	path := filepath.Join(home, "shell-hooks-allowlist.json")
	var list allowlist
	if data, err := os.ReadFile(path); err == nil {
		_ = json.Unmarshal(data, &list)
	}
	have := map[string]bool{}
	for _, entry := range list.Approvals {
		if entry.Command == command {
			have[entry.Event] = true
		}
	}
	bridge := command
	if i := strings.Index(command, " hermes "); i > 0 {
		bridge = command[:i]
	}
	mtime := ""
	if info, err := os.Stat(bridge); err == nil {
		mtime = info.ModTime().UTC().Format("2006-01-02T15:04:05Z")
	}
	now := time.Now().UTC().Format("2006-01-02T15:04:05Z")
	added := false
	for _, event := range hookEvents {
		if have[event] {
			continue
		}
		list.Approvals = append(list.Approvals, allowEntry{
			Event:                 event,
			Command:               command,
			ApprovedAt:            now,
			ScriptMtimeAtApproval: mtime,
		})
		added = true
	}
	if !added && fileExists(path) {
		return nil
	}
	data, err := json.MarshalIndent(list, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	return os.WriteFile(path, data, 0o644)
}

func fileExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}
