package behaviour

// Summary is the precomputed Behaviour snapshot stored in behaviour_runs.summary_json
// and rendered by the /behaviour UI page.
type Summary struct {
	Sessions          int          `json:"sessions"`
	TotalTurns        int          `json:"total_turns"`
	DecisionTurns     int          `json:"decision_turns"`
	SubstantivePct    float64      `json:"substantive_pct"`
	FrictionPct       float64      `json:"friction_pct"`
	Insights          []Insight    `json:"insights"`
	Workflows         []Workflow   `json:"workflows"`
	Whys              []BarRow     `json:"whys"`
	DecisionTypes     []BarRow     `json:"decision_types"`
	TriggersByFailure []TriggerRow `json:"triggers_by_failure"`
	TriggersByIntent  []TriggerRow `json:"triggers_by_intent"`
	TriggersByTool    []TriggerRow `json:"triggers_by_tool"`
	Chains            []ChainRow   `json:"chains"`
	Provider          string       `json:"provider"`
	Model             string       `json:"model"`
	UpdatedAt         string       `json:"updated_at"`
}

// Insight is one lead takeaway card shown at the top of the Behaviour page.
type Insight struct {
	Title  string `json:"title"`
	Metric string `json:"metric"`
	Body   string `json:"body"`
	Tone   string `json:"tone"` // "info", "warn", "good"
}

// Workflow is a recurring sequence of human work phases across sessions.
// Loop is a two-phase oscillation (Research ↔ Build) rather than a one-way path.
// WholeSessions is how many of Sessions have this as their entire phase path.
type Workflow struct {
	Steps         []string `json:"steps"`
	Sessions      int      `json:"sessions"`
	SharePct      float64  `json:"share_pct"`
	Loop          bool     `json:"loop,omitempty"`
	WholeSessions int      `json:"whole_sessions,omitempty"`
}

// BarRow is one horizontal bar entry for decision whys or decision types.
type BarRow struct {
	Key         string  `json:"key"`
	Label       string  `json:"label"`
	Description string  `json:"description,omitempty"`
	Count       int     `json:"count"`
	Pct         float64 `json:"pct"`
	IsFriction  bool    `json:"is_friction,omitempty"`
}

// MiniStat is a compact label + share pair inside a trigger or chain row.
type MiniStat struct {
	Key   string  `json:"key"`
	Label string  `json:"label"`
	Count int     `json:"count"`
	Pct   float64 `json:"pct"`
}

// TriggerRow shows the top decision drivers for a given situation (failure, work type, agent).
type TriggerRow struct {
	Key    string     `json:"key"`
	Label  string     `json:"label"`
	Count  int        `json:"count"`
	Top    []MiniStat `json:"top"`
	Shares []MiniStat `json:"shares,omitempty"`
}

// ChainRow shows what decision driver tends to follow a given driver in the same session.
type ChainRow struct {
	From      string     `json:"from"`
	FromLabel string     `json:"from_label"`
	Count     int        `json:"count"`
	Next      []MiniStat `json:"next"`
	Shares    []MiniStat `json:"shares,omitempty"`
}

var whyDisplay = map[string]struct {
	label, desc string
	friction    bool
}{
	"ready_to_advance":   {"Ready to advance", "Satisfied with the current state and moving forward to the next step or shipping.", false},
	"distrust_or_error":  {"Distrust or error", "Agent made a mistake, broke something, missed a requirement, or made an unverified claim.", true},
	"needs_research":     {"Needs more research", "Not enough information yet; wants investigation, code reading, or data before committing.", true},
	"different_pov":      {"Different point of view", "Different architectural, product, UX, or design preference than the agent's default.", true},
	"risk_or_safety":     {"Risk or safety", "Concern about blast radius, reversibility, security, exposure, or staging before committing.", true},
	"scope_or_focus":     {"Scope or focus", "Avoiding bloat or over-engineering; keeping changes minimal and focused.", true},
	"did_not_understand": {"Didn't understand", "Needed a clearer or simpler explanation of what the agent did or proposed.", true},
	"priority_shift":     {"Priority shift", "A different or more urgent task, bug, or requirement took precedence.", false},
	"unclear":            {"Unclear", "Too short or ambiguous to tell the underlying reason.", false},
}

var dtypeDisplay = map[string]struct{ label, desc string }{
	"pivot":           {"Pivot / next task", "Moves on to a different task, bug, higher priority, or next phase."},
	"seek_clarity":    {"Seek clarity", "Pauses to ask a question, get an explanation, or gather more context."},
	"verify_first":    {"Verify first", "Holds off to test, run, inspect logs/data, or review before trusting."},
	"choose_approach": {"Choose approach", "Picks between options or specifies an architectural, UX, or technical constraint."},
	"approve_ship":    {"Approve & ship", "Decides the work is ready to commit, push, open/merge a PR, or deploy."},
	"correct_reject":  {"Correct / reject", "Pushes back on, rejects, reverts, or corrects what the agent did or claimed."},
	"narrow_scope":    {"Narrow scope", "Cuts scope, defers extras, or pins the agent to one specific part."},
	"none":            {"Routine go-ahead", "Short confirmation or template with no substantive steering."},
}

var intentDisplay = map[string]string{
	"plan":     "Plan",
	"build":    "Build",
	"debug":    "Debug",
	"review":   "Review",
	"verify":   "Verify",
	"ship":     "Ship",
	"ops":      "Ops",
	"research": "Research",
	"write":    "Write",
	"continue": "Continue",
}

var toolDisplay = map[string]string{
	"cursor":      "Cursor",
	"claude_code": "Claude Code",
	"codex":       "Codex",
	"hermes":      "Hermes",
	"goose":       "Goose",
	"openhands":   "OpenHands",
}

func WhyLabel(k string) string {
	if v, ok := whyDisplay[k]; ok {
		return v.label
	}
	return k
}

func WhyDesc(k string) string {
	if v, ok := whyDisplay[k]; ok {
		return v.desc
	}
	return ""
}

func WhyIsFriction(k string) bool {
	if v, ok := whyDisplay[k]; ok {
		return v.friction
	}
	return false
}

func DTypeLabel(k string) string {
	if v, ok := dtypeDisplay[k]; ok {
		return v.label
	}
	return k
}

func DTypeDesc(k string) string {
	if v, ok := dtypeDisplay[k]; ok {
		return v.desc
	}
	return ""
}

func IntentLabel(k string) string {
	if v, ok := intentDisplay[k]; ok {
		return v
	}
	return k
}

func ToolLabel(k string) string {
	if v, ok := toolDisplay[k]; ok {
		return v
	}
	return k
}
