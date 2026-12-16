package webserver

import (
	"fmt"
	"net/http"
	"net/url"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/a-h/templ"
	"github.com/selfship-ai/selfship/pkg/storage"
)

const sessionListPage = 100

func (s *Server) handleSessions(w http.ResponseWriter, r *http.Request) {
	if s.store == nil {
		http.Error(w, "store unavailable", http.StatusServiceUnavailable)
		return
	}
	agent := r.URL.Query().Get("agent")
	pageNum, ok := pageQuery(r)
	if !ok {
		http.Error(w, "bad page", http.StatusBadRequest)
		return
	}
	tools, err := s.store.ListSessionTools()
	if err != nil {
		http.Error(w, "failed to list sessions", http.StatusInternalServerError)
		return
	}
	total, err := s.store.CountSessions(agent)
	if err != nil {
		http.Error(w, "failed to list sessions", http.StatusInternalServerError)
		return
	}
	pages := 0
	if total > 0 {
		pages = (total + sessionListPage - 1) / sessionListPage
	}
	var sums []storage.SessionSummary
	if pageNum <= pages {
		sums, err = s.store.ListSessionSummaries(sessionListPage, (pageNum-1)*sessionListPage, agent)
		if err != nil {
			http.Error(w, "failed to list sessions", http.StatusInternalServerError)
			return
		}
	}
	page := sessionsPage{
		Page:  pageNum,
		Pages: pages,
		AllOn: agent == "",
	}
	switch {
	case pageNum > 1 && len(sums) == 0:
		page.Empty = "No older sessions."
	case agent != "":
		page.Empty = "No sessions for this agent."
	default:
		page.Empty = "No sessions yet. They show up here after a chat ends."
	}
	if pages > 0 && pageNum > 1 {
		prev := pageNum - 1
		if prev > pages {
			prev = pages
		}
		page.Prev = sessionsHref(agent, prev)
	}
	if pageNum < pages {
		page.Next = sessionsHref(agent, pageNum+1)
	}
	sortSessionTools(tools)
	page.Agents = make([]agentLink, 0, len(tools))
	for _, tool := range tools {
		page.Agents = append(page.Agents, agentLink{
			Name:     toolName(tool),
			Href:     sessionsHref(tool, 1),
			Selected: tool == agent,
		})
	}
	page.Rows = make([]sessionRow, 0, len(sums))
	for _, sum := range sums {
		title := oneLine(sum.Title, 160)
		if title == "" {
			title = "(no user message)"
		}
		page.Rows = append(page.Rows, sessionRow{
			ID:    sum.ID,
			When:  formatWhen(activityAt(sum.Session)),
			At:    activityAt(sum.Session),
			Tool:  toolName(sum.Tool),
			Title: title,
			Meta:  listMeta(sum.Session),
			User:  sum.Email,
			Cloud: sum.Cloud,
		})
	}
	renderPage(w, r, http.StatusOK, sessionsView(page))
}

func renderPage(w http.ResponseWriter, r *http.Request, status int, view templ.Component) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	_ = view.Render(r.Context(), w)
}

func pageQuery(r *http.Request) (int, bool) {
	raw := r.URL.Query().Get("page")
	if raw == "" {
		return 1, true
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n < 1 {
		return 0, false
	}
	return n, true
}

func sessionsHref(agent string, page int) string {
	q := url.Values{}
	if agent != "" {
		q.Set("agent", agent)
	}
	if page > 1 {
		q.Set("page", strconv.Itoa(page))
	}
	if len(q) == 0 {
		return "/"
	}
	return "/?" + q.Encode()
}

func sortSessionTools(tools []string) {
	rank := map[string]int{}
	for i, tool := range knownTools {
		rank[tool] = i
	}
	sort.Slice(tools, func(i, j int) bool {
		ri, oki := rank[tools[i]]
		rj, okj := rank[tools[j]]
		if !oki {
			ri = len(knownTools)
		}
		if !okj {
			rj = len(knownTools)
		}
		if ri != rj {
			return ri < rj
		}
		return tools[i] < tools[j]
	})
}

func (s *Server) handleSession(w http.ResponseWriter, r *http.Request) {
	if s.store == nil {
		http.Error(w, "store unavailable", http.StatusServiceUnavailable)
		return
	}
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		http.NotFound(w, r)
		return
	}
	sess, err := s.store.GetSessionByID(id)
	if err != nil {
		http.Error(w, "failed to load session", http.StatusInternalServerError)
		return
	}
	if sess == nil {
		http.NotFound(w, r)
		return
	}
	msgs, err := s.store.ListMessagesBySession(sess.ID)
	if err != nil {
		http.Error(w, "failed to load messages", http.StatusInternalServerError)
		return
	}
	page := sessionPage{
		Title:     sessionTitle(msgs),
		Tool:      toolName(sess.Tool),
		Workspace: sess.Workspace,
		Model:     sess.Model,
		Branch:    sess.Branch,
		PRNumber:  sess.PRNumber,
		When:      formatWhen(activityAt(*sess)),
		At:        activityAt(*sess),
		Turns:     groupTurns(msgs),
		RunBy:     sess.HumanID,
	}
	cloud, err := s.store.IsSessionCloud(sess.ID)
	if err != nil {
		s.logger.Warn("session origin", "error", err)
	}
	page.Cloud = cloud
	tel, err := s.store.GetSessionTelemetry(sess.ID)
	if err != nil {
		s.logger.Warn("session telemetry", "error", err)
	}
	applySessionTelemetry(&page, tel)
	renderPage(w, r, http.StatusOK, sessionView(page))
}

type sessionsPage struct {
	Rows   []sessionRow `json:"rows"`
	Agents []agentLink  `json:"agents"`
	AllOn  bool         `json:"allOn"`
	Page   int          `json:"page"`
	Pages  int          `json:"pages"`
	Prev   string       `json:"prev"`
	Next   string       `json:"next"`
	Empty  string       `json:"empty"`
}

type agentLink struct {
	Name     string `json:"name"`
	Href     string `json:"href"`
	Selected bool   `json:"selected"`
}

type sessionRow struct {
	ID    int64  `json:"id"`
	When  string `json:"when"`
	At    string `json:"at"`
	Tool  string `json:"tool"`
	Title string `json:"title"`
	Meta  string `json:"meta"`
	User  string `json:"user"`
	Cloud bool   `json:"cloud"`
}

type sessionPage struct {
	Title     string     `json:"title"`
	Tool      string     `json:"tool"`
	Workspace string     `json:"workspace"`
	Model     string     `json:"model"`
	Branch    string     `json:"branch"`
	PRNumber  string     `json:"prNumber"`
	When      string     `json:"when"`
	At        string     `json:"at"`
	Turns     []turnView `json:"turns"`
	Cloud     bool       `json:"cloud"`
	// From OpenTelemetry, when the agent sent it.
	RunBy           string     `json:"runBy"`
	Entrypoint      string     `json:"entrypoint"`
	Cost            string     `json:"cost"`
	Tokens          string     `json:"tokens"`
	Email           string     `json:"email"`
	AccountUUID     string     `json:"accountUuid"`
	OrgID           string     `json:"orgId"`
	RemoteSessionID string     `json:"remoteSessionId"`
	Account         []factView `json:"account"`
	Usage           []factView `json:"usage"`
	TelemetrySeen   string     `json:"telemetrySeen"`
	TelemetrySeenAt string     `json:"telemetrySeenAt"`
}

// factView is one label and value in a session detail group.
type factView struct {
	Label string `json:"label"`
	Value string `json:"value"`
	Mono  bool   `json:"mono"`
}

func sessionHref(id int64) templ.SafeURL {
	return templ.SafeURL("/sessions/" + strconv.FormatInt(id, 10))
}

type turnView struct {
	Kind     string       `json:"kind"`
	Text     string       `json:"text"`
	When     string       `json:"when"`
	At       string       `json:"at"`
	Anchor   string       `json:"anchor"`
	Leading  []extraBlock `json:"leading"`
	Trailing []extraBlock `json:"trailing"`
}

type extraBlock struct {
	Summary string      `json:"summary"`
	Items   []extraView `json:"items"`
}

type extraView struct {
	Summary string `json:"summary"`
	Text    string `json:"text"`
	Anchor  string `json:"anchor"`
}

func activityAt(sess storage.Session) string {
	if sess.LastUpdatedAt != "" {
		return sess.LastUpdatedAt
	}
	return sess.IngestedAt
}

func sessionTitle(msgs []storage.Message) string {
	for _, m := range msgs {
		if displayKind(m) == storage.KindUserText {
			if title := oneLine(m.Text, 160); title != "" {
				return title
			}
		}
	}
	return "(no user message)"
}

func listMeta(sess storage.Session) string {
	var parts []string
	if sess.Workspace != "" {
		parts = append(parts, filepath.Base(sess.Workspace))
	}
	if sess.Model != "" {
		parts = append(parts, sess.Model)
	}
	if sess.Branch != "" {
		parts = append(parts, sess.Branch)
	}
	if sess.PRNumber != "" {
		parts = append(parts, "#"+sess.PRNumber)
	}
	if sess.ExtractionStatus != "" && sess.ExtractionStatus != "ok" {
		parts = append(parts, sess.ExtractionStatus)
	}
	return strings.Join(parts, " · ")
}

func groupTurns(msgs []storage.Message) []turnView {
	var turns []turnView
	var pending []extraView
	flushPending := func() {
		if len(pending) == 0 {
			return
		}
		blocks := groupExtras(pending)
		if n := len(turns); n > 0 && turns[n-1].Kind == storage.KindAssistantText {
			turns[n-1].Trailing = append(turns[n-1].Trailing, blocks...)
		} else {
			turns = append(turns, turnView{Leading: blocks})
		}
		pending = nil
	}
	for i := range msgs {
		m := msgs[i]
		kind := displayKind(m)
		if kind != storage.KindUserText && kind != storage.KindAssistantText {
			pending = append(pending, extraView{
				Summary: extraSummary(m, kind),
				Text:    m.Text,
				Anchor:  anchor(m.ID),
			})
			continue
		}
		turn := turnView{
			Kind:   kind,
			Text:   m.Text,
			When:   formatWhen(m.CreatedAt),
			At:     m.CreatedAt,
			Anchor: anchor(m.ID),
		}
		if kind == storage.KindAssistantText {
			turn.Leading = groupExtras(pending)
			pending = nil
		} else {
			flushPending()
		}
		turns = append(turns, turn)
	}
	flushPending()
	return turns
}

func groupExtras(extras []extraView) []extraBlock {
	if len(extras) == 0 {
		return nil
	}
	var blocks []extraBlock
	i := 0
	for i < len(extras) {
		if collapsibleExtra(extras[i].Summary) {
			j := i + 1
			for j < len(extras) && collapsibleExtra(extras[j].Summary) {
				j++
			}
			if j-i > 1 {
				blocks = append(blocks, extraBlock{
					Summary: fmt.Sprintf("%d agent steps", j-i),
					Items:   extras[i:j],
				})
				i = j
				continue
			}
		}
		blocks = append(blocks, extraBlock{Summary: extras[i].Summary, Items: extras[i : i+1]})
		i++
	}
	return blocks
}

func collapsibleExtra(summary string) bool {
	switch {
	case summary == "Thinking", summary == "System":
		return true
	case strings.HasPrefix(summary, "Tool call"):
		return true
	case strings.HasPrefix(summary, "Tool result"):
		return true
	default:
		return false
	}
}

func anchor(id int64) string {
	if id <= 0 {
		return ""
	}
	return "m-" + strconv.FormatInt(id, 10)
}

func displayKind(m storage.Message) string {
	if m.Kind != "" {
		return m.Kind
	}
	switch m.Role {
	case "user":
		return storage.KindUserText
	case "tool":
		return storage.KindToolResult
	case "system":
		return storage.KindSystem
	default:
		return storage.KindAssistantText
	}
}

func extraSummary(m storage.Message, kind string) string {
	switch kind {
	case storage.KindThinking:
		return "Thinking"
	case storage.KindToolCall:
		if m.ToolName != "" {
			return "Tool call · " + m.ToolName
		}
		return "Tool call"
	case storage.KindToolResult:
		label := "Tool result"
		if m.ToolName != "" {
			label += " · " + m.ToolName
		}
		if m.IsError {
			label += " · error"
		}
		return label
	case storage.KindSystem:
		return "System"
	default:
		return kind
	}
}

var knownTools = []string{"claude_code", "cursor", "codex", "hermes", "goose", "openhands"}

func toolName(tool string) string {
	switch tool {
	case "claude_code":
		return "Claude Code"
	case "cursor":
		return "Cursor"
	case "codex":
		return "Codex"
	case "hermes":
		return "Hermes"
	case "goose":
		return "Goose"
	case "openhands":
		return "OpenHands"
	default:
		if tool == "" {
			return "Unknown"
		}
		return tool
	}
}

func formatWhen(raw string) string {
	if raw == "" {
		return ""
	}
	t, err := time.Parse(time.RFC3339, raw)
	if err != nil {
		return raw
	}
	return t.Local().Format("Jan 2, 15:04")
}

func oneLine(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	runes := []rune(s)
	if n > 0 && len(runes) > n {
		return string(runes[:n]) + "…"
	}
	return s
}

// applySessionTelemetry adds what OpenTelemetry stored on the session.
func applySessionTelemetry(page *sessionPage, tel *storage.SessionTelemetry) {
	if tel == nil || tel.Empty() {
		return
	}
	if tel.RemoteSessionID != "" {
		page.Cloud = true
	}
	if tel.Email != "" {
		page.RunBy = tel.Email
	}
	page.Entrypoint = tel.Entrypoint
	page.Email = tel.Email
	page.AccountUUID = tel.AccountUUID
	page.OrgID = tel.OrgID
	page.RemoteSessionID = tel.RemoteSessionID
	page.TelemetrySeen = formatWhen(tel.LastSeenAt)
	page.TelemetrySeenAt = tel.LastSeenAt
	if page.TelemetrySeen == "" {
		page.TelemetrySeen = tel.LastSeenAt
	}
	addFact := func(list *[]factView, label, value string, mono bool) {
		if value != "" {
			*list = append(*list, factView{Label: label, Value: value, Mono: mono})
		}
	}
	addFact(&page.Account, "Email", tel.Email, false)
	addFact(&page.Account, "Account UUID", tel.AccountUUID, true)
	addFact(&page.Account, "Organization", tel.OrgID, true)
	addFact(&page.Account, "Cloud session", tel.RemoteSessionID, true)
	addFact(&page.Account, "Plan", tel.Plan, false)
	addFact(&page.Account, "Seat", tel.SeatType, false)
	addFact(&page.Account, "Provider", tel.APIProvider, false)
	addFact(&page.Account, "Terminal", tel.TerminalType, false)
	if tel.APIRequests > 0 || tel.CostMicros > 0 {
		page.Cost = fmt.Sprintf("$%.2f", float64(tel.CostMicros)/1e6)
		page.Tokens = fmt.Sprintf("%s in · %s out · %s cache read",
			groupDigits(tel.InputTokens+tel.CacheCreationTokens), groupDigits(tel.OutputTokens), groupDigits(tel.CacheReadTokens))
	}
	addFact(&page.Usage, "Cost", fmt.Sprintf("$%.2f", float64(tel.CostMicros)/1e6), false)
	addFact(&page.Usage, "Input tokens", groupDigits(tel.InputTokens), false)
	addFact(&page.Usage, "Output tokens", groupDigits(tel.OutputTokens), false)
	addFact(&page.Usage, "Cache read", groupDigits(tel.CacheReadTokens), false)
	addFact(&page.Usage, "Cache write", groupDigits(tel.CacheCreationTokens), false)
	addFact(&page.Usage, "API requests", groupDigits(tel.APIRequests), false)
	addFact(&page.Usage, "API errors", groupDigits(tel.APIErrors), false)
	addFact(&page.Usage, "Tool rejections", groupDigits(tel.ToolRejections), false)
}

// groupDigits writes n with thousands separators.
func groupDigits(n int64) string {
	s := strconv.FormatInt(n, 10)
	neg := strings.HasPrefix(s, "-")
	if neg {
		s = s[1:]
	}
	var b strings.Builder
	for i, c := range s {
		if i > 0 && (len(s)-i)%3 == 0 {
			b.WriteByte(',')
		}
		b.WriteRune(c)
	}
	if neg {
		return "-" + b.String()
	}
	return b.String()
}
