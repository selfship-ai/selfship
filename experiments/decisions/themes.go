package main

import (
	"database/sql"
	"os"
	"path/filepath"
	"strings"

	"github.com/selfship-ai/selfship/pkg/inference"
)

// Candidate whys. In the full design a generative model proposes these from
// the reason sentences and revises them each pass; for this experiment they
// were drafted once by reading a sample of the sentences. Jev then assigns
// every reason sentence to one theme (or other), and each assignment is a
// piece of evidence. Layer is where the theme is expected to sit; the
// evidence decides the scope it actually holds in.
type theme struct {
	key, layer, title, criterion string
}

var themes = []theme{
	{"plain_language", "personal", "Write so a human gets it in one read",
		"Wants output in plain, simple, human language that is understood in one read: no jargon, short, clear wording, explain terms."},
	{"grounded", "personal", "Claims must be grounded in evidence",
		"Wants claims backed by evidence: grounded in tool calls, code or data, double-checked, not assumed from stale docs; say what was not verified."},
	{"surgical", "personal", "Do exactly what's needed, nothing more",
		"Wants tight scope and precision: do only what is required, no unwanted extras, finish the piece in hand, avoid scope creep."},
	{"reviewable", "personal", "Make it easy for a human reviewer to judge",
		"Wants work explained for a reviewer: why it is there, what impact it has, layered root cause, so a person can judge or correct it."},
	{"plan_first", "personal", "Plan before code",
		"Wants a plan, design or spec agreed before code is written, and close to the intended architecture."},
	{"keep_a_way_back", "personal", "Keep a way back / try before committing",
		"Wants to try something first or keep it reversible: commit or branch before a risky change, test locally first, so it can be reverted or checked."},
	{"fewer_moving_parts", "product", "Fewer moving parts and services",
		"Prefers less complexity and fewer tools, knobs, services or providers: drop unused services and env vars, avoid heavy tooling, don't build what can be used."},
	{"cost", "product", "Cost and spend matter",
		"Reasons about money: hosting cost, plan price, cheaper model, not paying for idle servers."},
	{"self_healing_ops", "product", "Deploys and services must recover on their own",
		"Wants operations that survive failure: auto-restart, deploys that do not leave things down, safe cutover, cleanup after deploy, monitoring."},
	{"determinism", "product", "One consistent path, deterministic behaviour",
		"Wants one path for everyone and repeatable, deterministic behaviour: no ad-hoc variants, consistent names, constants not strings, automation over manual steps."},
	{"user_facing", "product", "Shaped by what end users see and do",
		"Reasons from the product's end users: what they see in the UI, their onboarding, their intent, their trust, or the product's positioning."},
	{"security", "product", "Least exposure and fail-safe security",
		"Reasons about security and exposure: not public, fail closed, keys and permissions, proof of actions, untrusted input."},
	{"module_contract", "module", "How a specific module or API must behave",
		"States how one specific piece of code, API, data field, or job must behave or be shaped."},
	{"other", "", "Other", "None of the above."},
}

const themeQ = "theme"

const themeInstr = "This sentence comes from a person instructing an AI coding agent and gives a reason or rule. Decide which " +
	"theme it is an instance of."

func themeCriteria() map[string]string {
	m := map[string]string{}
	for _, t := range themes {
		m[t.key] = t.criterion
	}
	return m
}

func themeOf(key string) theme {
	for _, t := range themes {
		if t.key == key {
			return t
		}
	}
	return themes[len(themes)-1]
}

// labelThemes assigns every reason sentence with a layer to a theme.
func labelThemes(db *sql.DB, home string) error {
	key, err := os.ReadFile(filepath.Join(home, ".selfship", "sship-oss", "typesafe_key"))
	if err != nil {
		return err
	}
	jev := inference.Jev{APIKey: strings.TrimSpace(string(key))}
	rows, err := db.Query(`SELECT user_text FROM steps WHERE user_text != ''`)
	if err != nil {
		return err
	}
	var jobs []job
	for rows.Next() {
		var u string
		rows.Scan(&u)
		for _, t := range reasonSentences(u) {
			if l := cached(db, reasonQ, t); l != "" && l != "none" {
				jobs = append(jobs, mk(themeQ, t, themeInstr, themeCriteria()))
			}
		}
	}
	rows.Close()
	return runJobs(db, jev, jobs)
}
