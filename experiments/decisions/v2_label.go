package main

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/selfship-ai/selfship/pkg/inference"
)

// Experiment v2: offer-free human decision & rationale labelling.
// Every human turn after an agent step (idx > 0) is classified by:
//   1. v2_dtype: what kind of decision / steering move the human made (or none).
//   2. v2_why:   broad, generic reason WHY the human made that decision.

const (
	v2TypeQ = "v2_dtype"
	v2WhyQ  = "v2_why"
)

const v2TypeInstr = "Below is one turn in a coding session: what the human asked earlier, what the AI agent did and replied, " +
	"and the human's next message. Classify what kind of decision or steering move the human's next message represents."

var v2TypeCriteria = map[string]string{
	"none":            `Not a substantive steering decision: a bare go-ahead ("yes", "ok", "continue", "looks good"), thanks, or an auto-inserted plan template ("Implement the plan as specified").`,
	"choose_approach": "Picks between options, overrides the agent's design/approach, or specifies an architectural, UX, or technical constraint/tradeoff.",
	"correct_reject":  "Pushes back on, rejects, reverts, or corrects something the agent did, missed, broke, or claimed.",
	"narrow_scope":    "Cuts scope, defers extras, removes unnecessary work, or constrains the agent to only one specific part.",
	"seek_clarity":    "Pauses or steps back to ask a question, request an explanation, or gather more information/research before deciding.",
	"verify_first":    "Holds off on advancing to test, run, inspect logs/data, double-check evidence, or review before trusting or shipping.",
	"pivot":           "Moves on to a different task, a new bug/requirement, a higher priority, or the next phase of work.",
	"approve_ship":    "Explicitly decides the work is ready to ship: asks to commit, push, open/merge a PR, tag, release, or deploy.",
}

const v2WhyInstr = "Below is a turn in a coding session where the human made a steering decision after an AI agent's work. " +
	"From the human's message in context, decide the primary underlying REASON why the human made this decision."

var v2WhyCriteria = map[string]string{
	"did_not_understand": "The human did not understand what the agent did, proposed, or explained, and needed clarity or a simpler explanation first.",
	"needs_research":     "Not enough information yet: the human wants more investigation, code reading, data, or exploration before committing to a path.",
	"different_pov":      "The human has a different architectural, product, UX, or design point of view, taste, or requirement than the agent's default.",
	"distrust_or_error":  "The agent made a mistake, broke something, missed a requirement, or made an unverified claim; the human does not trust the result yet.",
	"risk_or_safety":     "Concern about blast radius, reversibility, security, exposure, production stability, or wanting to stage/test safely before committing.",
	"scope_or_focus":     "Avoiding bloat, over-engineering, or distraction; keeping the change tight, minimal, or focused on the immediate goal.",
	"priority_shift":     "A different or more urgent task, bug, or external priority took precedence over the current thread.",
	"ready_to_advance":   "Satisfied with the current state or evidence and ready to move forward to the next step, build, or ship.",
	"unclear":            "Too short or ambiguous to tell why the human made this decision.",
}

const v2TurnsSchema = `
CREATE TABLE IF NOT EXISTS v2_turns (
	step_id INTEGER PRIMARY KEY,
	prev_step_id INTEGER,
	session_rowid INTEGER,
	idx INTEGER,
	tool TEXT,
	repo TEXT,
	started_at TEXT,
	prev_intent TEXT,
	prev_failed INTEGER,
	prev_has_files INTEGER,
	prev_has_cmds INTEGER,
	phase TEXT,
	dtype TEXT,
	dtype_conf REAL,
	why TEXT,
	why_conf REAL
);
CREATE INDEX IF NOT EXISTS v2_turns_session ON v2_turns(session_rowid, idx);
`

type v2Step struct {
	id, sessionID       int64
	idx                 int
	tool, repo, started string
	user, agent         string
	files, cmds         string
	failed              int
	intent              string
}

func loadV2Steps(db *sql.DB) ([]v2Step, error) {
	rows, err := db.Query(`
		SELECT s.id, s.session_rowid, s.idx, se.tool, se.repo, se.started_at,
		       s.user_text, s.agent_last, s.files, s.commands, s.failed,
		       COALESCE(d.intent, '')
		FROM steps s
		JOIN sessions se ON se.id = s.session_rowid
		LEFT JOIN decisions d ON d.step_id = s.id
		ORDER BY s.session_rowid, s.idx`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []v2Step
	for rows.Next() {
		var r v2Step
		if err := rows.Scan(&r.id, &r.sessionID, &r.idx, &r.tool, &r.repo, &r.started,
			&r.user, &r.agent, &r.files, &r.cmds, &r.failed, &r.intent); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func formatActivity(s v2Step) string {
	var parts []string
	if s.files != "" {
		fs := strings.Split(s.files, "\n")
		if len(fs) > 6 {
			fs = append(fs[:6], fmt.Sprintf("(+%d more)", len(fs)-6))
		}
		parts = append(parts, "Files: "+strings.Join(fs, ", "))
	}
	if s.cmds != "" {
		cs := strings.Split(s.cmds, "\n")
		if len(cs) > 5 {
			cs = append(cs[:5], fmt.Sprintf("(+%d more)", len(cs)-5))
		}
		parts = append(parts, "Commands: "+strings.Join(cs, "; "))
	}
	if s.failed > 0 {
		parts = append(parts, fmt.Sprintf("Failed tool calls: %d", s.failed))
	}
	if len(parts) == 0 {
		return "(no tool calls)"
	}
	return strings.Join(parts, "\n")
}

// v2PreState is everything known BEFORE the human sends their next message.
func v2PreState(prev v2Step) string {
	var b strings.Builder
	b.WriteString("[Earlier human message]\n")
	b.WriteString(tail(prev.user, 1000))
	b.WriteString("\n\n[Agent activity]\n")
	b.WriteString(formatActivity(prev))
	b.WriteString("\n\n[Agent reply]\n")
	b.WriteString(tail(prev.agent, 1500))
	return b.String()
}

// v2FullState includes the human's next message (used for ground-truth labelling only).
func v2FullState(prev, cur v2Step) string {
	return v2PreState(prev) + "\n\n[Human next message]\n" + tail(cur.user, 1800)
}

// mkV2 hashes both instructions and state so instruction changes never collide in cache
// and no synthetic metadata is ever injected into state text.
func mkV2(q, state, instr string, criteria map[string]string) job {
	state = inference.RedactSecrets(state)
	return job{q: q, key: hash(instr + "\x00" + state), state: state, instr: instr, criteria: criteria}
}

func cachedV2(db *sql.DB, q, state, instr string) (string, float64) {
	key := hash(instr + "\x00" + inference.RedactSecrets(state))
	var c string
	var conf float64
	_ = db.QueryRow(`SELECT choice, confidence FROM labels WHERE question = ? AND key = ?`, q, key).Scan(&c, &conf)
	return c, conf
}

func runJobsV2(db *sql.DB, jev inference.Jev, all []job, workers int) error {
	var jobs []job
	seen := map[string]bool{}
	for _, j := range all {
		k := j.q + j.key
		if seen[k] {
			continue
		}
		seen[k] = true
		var x int
		if db.QueryRow(`SELECT 1 FROM labels WHERE question = ? AND key = ?`, j.q, j.key).Scan(&x) == nil {
			continue
		}
		jobs = append(jobs, j)
	}
	if len(jobs) == 0 {
		fmt.Println("v2-label: 0 new calls (all cached)")
		return nil
	}
	fmt.Printf("v2-label: %d new calls (%d workers)\n", len(jobs), workers)
	ch := make(chan job)
	var wg sync.WaitGroup
	var done, failed atomic.Int64
	var mu sync.Mutex
	start := time.Now()
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := range ch {
				ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
				ans, err := jev.Choice(ctx, j.state, j.instr, j.criteria)
				cancel()
				if err != nil {
					if failed.Add(1) <= 5 {
						fmt.Println("v2-label: call failed:", err)
					}
					continue
				}
				mu.Lock()
				_, err = db.Exec(`INSERT OR REPLACE INTO labels(question, key, choice, confidence) VALUES (?,?,?,?)`,
					j.q, j.key, ans.Choice, ans.Confidence)
				mu.Unlock()
				if err != nil {
					fmt.Println("v2-label: store:", err)
				}
				if n := done.Add(1); n%500 == 0 {
					fmt.Printf("v2-label: %d/%d (%.0fs)\n", n, len(jobs), time.Since(start).Seconds())
				}
			}
		}()
	}
	for _, j := range jobs {
		ch <- j
	}
	close(ch)
	wg.Wait()
	fmt.Printf("v2-label: %d done, %d failed in %.0fs\n", done.Load(), failed.Load(), time.Since(start).Seconds())
	return nil
}

func phaseOf(idx int) string {
	switch {
	case idx <= 2:
		return "early"
	case idx <= 6:
		return "mid"
	default:
		return "late"
	}
}

func v2Label(db *sql.DB, home string) error {
	if _, err := db.Exec(v2TurnsSchema); err != nil {
		return err
	}
	key, err := os.ReadFile(filepath.Join(home, ".selfship", "sship-oss", "typesafe_key"))
	if err != nil {
		return fmt.Errorf("read typesafe key: %w", err)
	}
	jev := inference.Jev{APIKey: strings.TrimSpace(string(key))}
	steps, err := loadV2Steps(db)
	if err != nil {
		return err
	}

	type pair struct{ prev, cur v2Step }
	var pairs []pair
	for i := 1; i < len(steps); i++ {
		if steps[i].sessionID != steps[i-1].sessionID {
			continue
		}
		if strings.TrimSpace(steps[i].user) == "" {
			continue
		}
		pairs = append(pairs, pair{steps[i-1], steps[i]})
	}

	// Stage 1: classify every human turn's decision type.
	var typeJobs []job
	for _, p := range pairs {
		typeJobs = append(typeJobs, mkV2(v2TypeQ, v2FullState(p.prev, p.cur), v2TypeInstr, v2TypeCriteria))
	}
	if err := runJobsV2(db, jev, typeJobs, 16); err != nil {
		return err
	}

	// Stage 2: for every substantive decision turn (dtype != none), label WHY.
	var whyJobs []job
	for _, p := range pairs {
		st := v2FullState(p.prev, p.cur)
		dt, _ := cachedV2(db, v2TypeQ, st, v2TypeInstr)
		if dt == "" || dt == "none" {
			continue
		}
		whyJobs = append(whyJobs, mkV2(v2WhyQ, st, v2WhyInstr, v2WhyCriteria))
	}
	if err := runJobsV2(db, jev, whyJobs, 16); err != nil {
		return err
	}

	// Materialize v2_turns table.
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`DELETE FROM v2_turns`); err != nil {
		return err
	}
	for _, p := range pairs {
		st := v2FullState(p.prev, p.cur)
		dt, dtConf := cachedV2(db, v2TypeQ, st, v2TypeInstr)
		why, whyConf := "", 0.0
		if dt != "" && dt != "none" {
			why, whyConf = cachedV2(db, v2WhyQ, st, v2WhyInstr)
		}
		hasFiles := 0
		if p.prev.files != "" {
			hasFiles = 1
		}
		hasCmds := 0
		if p.prev.cmds != "" {
			hasCmds = 1
		}
		if _, err := tx.Exec(`INSERT INTO v2_turns(
			step_id, prev_step_id, session_rowid, idx, tool, repo, started_at,
			prev_intent, prev_failed, prev_has_files, prev_has_cmds, phase,
			dtype, dtype_conf, why, why_conf) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
			p.cur.id, p.prev.id, p.cur.sessionID, p.cur.idx, p.cur.tool, p.cur.repo, p.cur.started,
			p.prev.intent, p.prev.failed, hasFiles, hasCmds, phaseOf(p.cur.idx),
			dt, dtConf, why, whyConf); err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	fmt.Printf("v2-label: materialized %d turns into v2_turns\n", len(pairs))
	return nil
}

// v2Peek prints a random sample of labelled v2 turns for manual quality inspection.
func v2Peek(db *sql.DB) error {
	rows, err := db.Query(`
		SELECT t.dtype, t.why, t.prev_failed, s.user_text, p.agent_last
		FROM v2_turns t
		JOIN steps s ON s.id = t.step_id
		JOIN steps p ON p.id = t.prev_step_id
		WHERE t.dtype != 'none'
		ORDER BY random() LIMIT 20`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var dt, why, user, agent string
		var failed int
		rows.Scan(&dt, &why, &failed, &user, &agent)
		fmt.Printf("--- dtype=%-15s why=%-18s failed=%d\nAGENT: %s\nHUMAN: %s\n",
			dt, why, failed,
			strings.ReplaceAll(tail(agent, 200), "\n", " "),
			strings.ReplaceAll(clip(user, 220), "\n", " "))
	}
	return nil
}
