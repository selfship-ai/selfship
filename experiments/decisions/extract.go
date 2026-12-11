package main

import (
	"database/sql"
	"fmt"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/selfship-ai/selfship/pkg/skills"
)

// extract reads the Selfship database read-only, splits every session into
// steps with pkg/skills, finds the follow-ups the agent offered at the end of
// each step, and writes sessions, steps and offers to the experiment db.
func extract(src, out *sql.DB) error {
	sessions, err := loadSessions(src)
	if err != nil {
		return err
	}
	rows, err := src.Query(`
		SELECT id, tool, session_id, kind,
		       CASE WHEN kind = 'tool_result' THEN substr(COALESCE(text, ''), 1, 400) ELSE COALESCE(text, '') END,
		       seq, COALESCE(tool_name, ''), COALESCE(tool_call_id, ''), COALESCE(is_error, 0),
		       CASE WHEN kind = 'tool_call' THEN COALESCE(substr(payload -> '$.input', 1, 2000), '') ELSE '' END,
		       CASE WHEN kind = 'tool_result' THEN COALESCE(
		           payload ->> '$.output.exitCode', payload ->> '$.output.exit_code',
		           payload ->> '$.output.metadata.exit_code', '') ELSE '' END
		FROM messages
		WHERE (kind IN ('user_text', 'assistant_text') AND TRIM(text) != '')
		   OR kind IN ('tool_call', 'tool_result')
		ORDER BY tool, session_id, seq, id`)
	if err != nil {
		return fmt.Errorf("read messages: %w", err)
	}
	var turnRows []skills.TurnRow
	for rows.Next() {
		var r skills.TurnRow
		var isErr int
		if err := rows.Scan(&r.ID, &r.Tool, &r.SessionID, &r.Kind, &r.Text, &r.Seq,
			&r.ToolName, &r.ToolCallID, &isErr, &r.Input, &r.ExitCode); err != nil {
			rows.Close()
			return err
		}
		r.IsError = isErr != 0
		turnRows = append(turnRows, r)
	}
	rows.Close()
	dialogues := skills.Group(turnRows)
	turnRows = nil

	tx, err := out.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, q := range []string{"DELETE FROM offers", "DELETE FROM steps", "DELETE FROM sessions"} {
		if _, err := tx.Exec(q); err != nil {
			return err
		}
	}
	var nSteps, nOffers int
	for _, d := range dialogues {
		steps := skills.Steps(d)
		// Only sessions where a person spoke at least twice have decisions.
		people := 0
		for _, s := range steps {
			if strings.TrimSpace(s.User) != "" {
				people++
			}
		}
		if people < 2 {
			continue
		}
		meta := sessions[d.Tool+"\x00"+d.SessionID]
		var files []string
		for _, s := range steps {
			files = append(files, s.Files...)
		}
		repo := meta.repo
		if repo == "" {
			repo = repoOf(files)
		}
		res, err := tx.Exec(`INSERT INTO sessions(tool, session_id, repo, started_at, steps) VALUES (?,?,?,?,?)`,
			d.Tool, d.SessionID, repo, meta.started, len(steps))
		if err != nil {
			return err
		}
		sid, _ := res.LastInsertId()
		for i, s := range steps {
			last := ""
			if n := len(s.Assistant); n > 0 {
				last = s.Assistant[n-1]
			}
			next := ""
			if i+1 < len(steps) {
				next = steps[i+1].User
			}
			res, err := tx.Exec(`INSERT INTO steps(session_rowid, idx, user_text, agent_last, next_user, outcome,
				files, modules, commands, failed) VALUES (?,?,?,?,?,?,?,?,?,?)`,
				sid, i, clip(s.User, 4000), clip(last, 6000), clip(next, 4000), s.Outcome,
				strings.Join(s.Files, "\n"), strings.Join(modulesOf(repo, s.Files), "\n"),
				strings.Join(s.Commands, "\n"), s.Failed)
			if err != nil {
				return err
			}
			stepID, _ := res.LastInsertId()
			nSteps++
			for pos, o := range Offers(last) {
				if _, err := tx.Exec(`INSERT INTO offers(step_id, position, text, kind, outward) VALUES (?,?,?,?,?)`,
					stepID, pos+1, o, offerKind(o), outward(o)); err != nil {
					return err
				}
				nOffers++
			}
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	fmt.Printf("extract: %d dialogues, %d steps, %d offers\n", len(dialogues), nSteps, nOffers)
	return nil
}

type sessionMeta struct {
	repo, started string
}

func loadSessions(src *sql.DB) (map[string]sessionMeta, error) {
	rows, err := src.Query(`SELECT tool, session_id, COALESCE(workspace, ''),
		COALESCE(NULLIF(created_at, ''), NULLIF(last_updated_at, ''), NULLIF(ingested_at, ''), '') FROM sessions`)
	if err != nil {
		return nil, fmt.Errorf("read sessions: %w", err)
	}
	defer rows.Close()
	out := map[string]sessionMeta{}
	for rows.Next() {
		var tool, id, ws, at string
		if err := rows.Scan(&tool, &id, &ws, &at); err != nil {
			return nil, err
		}
		out[tool+"\x00"+id] = sessionMeta{repo: repoRoot(ws), started: normTime(at)}
	}
	return out, rows.Err()
}

func normTime(s string) string {
	for _, f := range []string{time.RFC3339Nano, "2006-01-02 15:04:05", "2006-01-02T15:04:05"} {
		if t, err := time.Parse(f, s); err == nil {
			return t.UTC().Format(time.RFC3339)
		}
	}
	return s
}

// repoRoot shortens a workspace to the folder that names the project:
// ~/workspace/<org>/<repo>, else the workspace itself.
func repoRoot(ws string) string {
	ws = strings.TrimSpace(ws)
	if ws == "" {
		return ""
	}
	parts := strings.Split(strings.Trim(ws, "/"), "/")
	for i, p := range parts {
		if p == "workspace" && i+2 < len(parts) {
			return "/" + strings.Join(parts[:i+3], "/")
		}
	}
	return ws
}

// repoOf picks the project most of the step's files live in.
func repoOf(files []string) string {
	count := map[string]int{}
	for _, f := range files {
		if !strings.HasPrefix(f, "/") {
			continue
		}
		parts := strings.Split(strings.Trim(f, "/"), "/")
		for i, p := range parts {
			if p == "workspace" && i == 0 && len(parts) > 2 {
				// A dev box path: /workspace/<repo>/...
				count["/"+strings.Join(parts[:2], "/")]++
				break
			}
			if p == "workspace" && i+2 < len(parts) {
				count["/"+strings.Join(parts[:i+3], "/")]++
				break
			}
		}
	}
	best, n := "", 0
	for k, v := range count {
		if v > n || (v == n && k < best) {
			best, n = k, v
		}
	}
	return best
}

// modulesOf names the first two folders of each file below the repo.
func modulesOf(repo string, files []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, f := range files {
		rel := f
		if repo != "" && strings.HasPrefix(f, repo+"/") {
			rel = strings.TrimPrefix(f, repo+"/")
		} else if strings.HasPrefix(f, "/") {
			continue
		}
		dir := filepath.Dir(rel)
		if dir == "." {
			dir = "(root)"
		}
		parts := strings.Split(dir, "/")
		if len(parts) > 2 {
			parts = parts[:2]
		}
		m := strings.Join(parts, "/")
		if !seen[m] {
			seen[m] = true
			out = append(out, m)
		}
	}
	sort.Strings(out)
	return out
}

var (
	offerLead  = regexp.MustCompile(`(?i)^(?:[-*•]\s*|\d+[.)]\s*)?(?:\*\*)?(want me to|should i|shall i|shall we|would you like (?:me )?to|do you want (?:me )?to|i can (?:also )?|i could (?:also )?|we can (?:also )?|we could (?:also )?|if you(?:'d| would)? (?:want|like)|happy to|let me know if you(?:'d)? (?:want|like)|next,? (?:i|we)(?:'d| would| could| can)|i'd suggest|i recommend|i'd recommend|you (?:may|might) want to|want to |ready to |ready when |say the word|let's |go ahead and )`)
	nextHeader = regexp.MustCompile(`(?i)^(?:#+\s*|\*\*)?(next steps?|follow[- ]ups?|suggested next|possible next|options|what's next|recommended next|remaining|todo|to do)\b`)
	listItem   = regexp.MustCompile(`^\s*(?:[-*•]|\d+[.)])\s+(.+)$`)
)

// Offers returns the follow-ups an agent message proposes: sentences that
// offer more work ("Want me to…", "I can also…") and the items of a "Next
// steps" list.
func Offers(msg string) []string {
	var out []string
	seen := map[string]bool{}
	add := func(s string) {
		s = strings.TrimSpace(strings.Trim(strings.TrimSpace(s), "*"))
		if len([]rune(s)) < 8 {
			return
		}
		s = clip(s, 240)
		k := strings.ToLower(s)
		if !seen[k] {
			seen[k] = true
			out = append(out, s)
		}
	}
	lines := strings.Split(msg, "\n")
	// Offers sit at the end of a message; look at its last 40 lines.
	if len(lines) > 40 {
		lines = lines[len(lines)-40:]
	}
	inList := false
	for _, line := range lines {
		t := strings.TrimSpace(line)
		if t == "" {
			continue
		}
		if nextHeader.MatchString(t) {
			inList = true
			continue
		}
		if m := listItem.FindStringSubmatch(t); m != nil && inList {
			add(m[1])
			continue
		}
		if strings.HasPrefix(t, "#") {
			inList = false
		}
		for _, sentence := range splitSentences(t) {
			if offerLead.MatchString(strings.TrimSpace(sentence)) {
				add(sentence)
			}
		}
	}
	if len(out) > 6 {
		out = out[:6]
	}
	return out
}

func splitSentences(s string) []string {
	var out []string
	start := 0
	for i := 0; i < len(s); i++ {
		if (s[i] == '.' || s[i] == '?' || s[i] == '!') && (i+1 == len(s) || s[i+1] == ' ') {
			out = append(out, s[start:i+1])
			start = i + 1
		}
	}
	if start < len(s) {
		out = append(out, s[start:])
	}
	return out
}

var kindRules = []struct {
	kind string
	re   *regexp.Regexp
}{
	{"ship", regexp.MustCompile(`(?i)\b(commit|push|pull request|\bpr\b|merge|deploy|release|tag|publish|ship)`)},
	{"verify", regexp.MustCompile(`(?i)\b(test|verify|check|run |smoke|validate|benchmark|confirm|try it|reproduce)`)},
	{"cleanup", regexp.MustCompile(`(?i)\b(refactor|clean ?up|simplif|remove|rename|tidy|lint|dedup|delete)`)},
	{"docs", regexp.MustCompile(`(?i)\b(doc|readme|write (?:up|a)|changelog|comment|plan|spec)`)},
	{"fix", regexp.MustCompile(`(?i)\b(fix|address|resolve|handle|patch|debug)`)},
	{"explore", regexp.MustCompile(`(?i)\b(investigate|look into|dig|explore|analy|compare|research|find out|audit|review)`)},
	{"extend", regexp.MustCompile(`(?i)\b(add|implement|build|support|extend|create|wire|integrate|set up|setup|update|make)`)},
}

func offerKind(o string) string {
	for _, r := range kindRules {
		if r.re.MatchString(o) {
			return r.kind
		}
	}
	return "other"
}

var outwardRe = regexp.MustCompile(`(?i)\b(push|deploy|release|publish|merge|send|post|email|slack|pull request|\bpr\b)`)

func outward(o string) bool { return outwardRe.MatchString(o) }

func clip(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}
