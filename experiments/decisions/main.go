// Command decisions is a throwaway experiment: it reads Selfship's chat store
// read-only, models the decisions a person makes after each agent turn
// (which offered follow-ups they take, ignore or redirect), finds recurring
// pathways, and keeps layered "why" hypotheses with evidence. It writes to its
// own SQLite file and an HTML report. Nothing here is used by the daemon.
//
//	go run ./experiments/decisions extract
//	go run ./experiments/decisions label     # Jev calls
//	go run ./experiments/decisions derive
//	go run ./experiments/decisions report
package main

import (
	"database/sql"
	"fmt"
	"os"
	"path/filepath"

	_ "modernc.org/sqlite"
)

const schema = `
CREATE TABLE IF NOT EXISTS sessions (
	id INTEGER PRIMARY KEY, tool TEXT, session_id TEXT, repo TEXT, started_at TEXT, steps INTEGER);
CREATE TABLE IF NOT EXISTS steps (
	id INTEGER PRIMARY KEY, session_rowid INTEGER, idx INTEGER,
	user_text TEXT, agent_last TEXT, next_user TEXT, outcome TEXT,
	files TEXT, modules TEXT, commands TEXT, failed INTEGER);
CREATE INDEX IF NOT EXISTS steps_session ON steps(session_rowid, idx);
CREATE TABLE IF NOT EXISTS offers (
	id INTEGER PRIMARY KEY, step_id INTEGER, position INTEGER, text TEXT, kind TEXT, outward INTEGER);
CREATE INDEX IF NOT EXISTS offers_step ON offers(step_id);
-- Jev labels survive a new extract: keyed by the text they judged.
CREATE TABLE IF NOT EXISTS labels (
	question TEXT, key TEXT, choice TEXT, confidence REAL, PRIMARY KEY(question, key));
-- derived
CREATE TABLE IF NOT EXISTS decisions (
	step_id INTEGER PRIMARY KEY, intent TEXT, response TEXT, edge TEXT, depth INTEGER, node INTEGER, parent INTEGER);
CREATE TABLE IF NOT EXISTS hypotheses (
	id TEXT PRIMARY KEY, layer INTEGER, scope TEXT, claim TEXT, predicts TEXT, source TEXT,
	alpha REAL, beta REAL, status TEXT, first_seen TEXT, last_seen TEXT, history TEXT);
CREATE TABLE IF NOT EXISTS evidence (
	hypothesis_id TEXT, ref TEXT, kind TEXT, direction INTEGER, weight REAL, quote TEXT, at TEXT, conf REAL);
CREATE TABLE IF NOT EXISTS links (from_id TEXT, to_id TEXT, alpha REAL, beta REAL);
`

func main() {
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, "usage: decisions extract|label|derive|report")
		os.Exit(2)
	}
	home, _ := os.UserHomeDir()
	srcPath := filepath.Join(home, ".selfship", "sship-oss", "ingest_data", "selfship.db")
	outDir := filepath.Join(home, ".selfship", "experiments", "decisions")
	if err := os.MkdirAll(outDir, 0o700); err != nil {
		fail(err)
	}
	out, err := sql.Open("sqlite", filepath.Join(outDir, "decisions.db")+"?_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)")
	if err != nil {
		fail(err)
	}
	defer out.Close()
	if _, err := out.Exec(schema); err != nil {
		fail(err)
	}
	switch os.Args[1] {
	case "extract":
		src, err := sql.Open("sqlite", "file:"+srcPath+"?mode=ro")
		if err != nil {
			fail(err)
		}
		defer src.Close()
		err = extract(src, out)
		if err != nil {
			fail(err)
		}
	case "label":
		err = label(out, home)
	case "peek":
		err = peek(out)
	case "reasons":
		err = dumpReasons(out, os.Args[2])
	case "themes":
		err = labelThemes(out, home)
	case "engine":
		err = runEngine(out, home)
	case "derive":
		err = derive(out)
	case "report":
		err = report(out, filepath.Join(outDir, "report.html"))
	case "v2-label":
		err = v2Label(out, home)
	case "v2-peek":
		err = v2Peek(out)
	case "v2-test":
		err = v2Test(out, home)
	case "v2-report":
		err = v2Report(out, filepath.Join(outDir, "report_v2.html"))
	default:
		err = fmt.Errorf("unknown command %q", os.Args[1])
	}
	if err != nil {
		fail(err)
	}
}

func fail(err error) {
	fmt.Fprintln(os.Stderr, "decisions:", err)
	os.Exit(1)
}
