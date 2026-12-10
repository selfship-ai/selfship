package skills

import (
	"strings"
	"unicode"
)

// Step outcomes. A step is labelled by the first line of the person's next
// message; the last step of a session has no next message.
const (
	OutcomeCorrected = "corrected"
	OutcomeSuccess   = "success"
	OutcomeNeutral   = "neutral"
	OutcomeEnd       = "end"
)

// The word lists below are the whole classifier. A correction phrase matches
// anywhere in the line; an approval phrase only at its start, after an
// optional "yes" or "ok" ("yes, merge it"), so "add sources so it works" is
// not an approval. A lead word matches only as the first word. Corrections
// are checked first. notCorrections start lines that lead with "no" but do
// not push back.
var (
	correctionLeads = []string{
		"no", "nope", "nah", "wait", "stop", "ugh", "wrong", "incorrect", "revert", "undo", "rollback",
	}
	correctionPhrases = []string{
		"still broken", "still failing", "still fails", "still not", "still doesn't", "still does not",
		"still doesnt", "still getting", "still seeing", "still the same", "still wrong", "still an error",
		"that's wrong", "thats wrong", "that is wrong", "that's not", "thats not", "that is not", "not what i",
		"not right", "doesn't work", "does not work", "doesnt work", "didn't work", "did not work",
		"didnt work", "not working", "isn't working", "is not working", "it broke", "you broke", "broke the",
		"broken again", "revert that", "revert it", "revert the", "undo that", "undo it", "roll back",
		"rolled back", "you missed", "you forgot", "you didn't", "you did not", "don't do", "do not do",
		"shouldn't have", "should not have", "why did you", "try again", "same error", "same issue",
		"same problem", "still happening", "[request interrupted by user", "i said",
	}
	notCorrections = []string{"no need", "no worries", "no problem", "no rush", "no prob"}
	agreeLeads     = []string{"yes", "yeah", "yep", "ok", "okay", "sure"}
	approvalLeads  = []string{
		"perfect", "great", "nice", "awesome", "excellent", "thanks", "thank", "thx", "ty", "lgtm", "works",
		"worked", "cool", "beautiful", "brilliant", "amazing", "good", "exactly", "yay", "sweet",
	}
	approvalPhrases = []string{
		"it works", "that works", "this works", "works now", "working now", "that worked", "it worked",
		"looks good", "look good", "looks great", "ship it", "commit this", "commit it", "commit and push",
		"commit & push", "push it", "merge it", "good job", "well done", "all good", "that's it", "thats it",
		"that fixed", "fixed it", "nailed it", "love it", "much better",
	}
)

// Classify labels a step by the first line of the person's next message.
func Classify(next string) string {
	line := firstLine(next)
	if line == "" {
		return OutcomeNeutral
	}
	lead, rest := leadWord(line)
	soft := startsWithPhrase(line, notCorrections)
	switch {
	case hasPhrase(line, correctionPhrases), oneOf(lead, correctionLeads) && !soft:
		return OutcomeCorrected
	case startsWithPhrase(line, approvalPhrases), oneOf(lead, approvalLeads):
		return OutcomeSuccess
	case oneOf(lead, agreeLeads) && startsWithPhrase(rest, approvalPhrases):
		return OutcomeSuccess
	}
	return OutcomeNeutral
}

// leadWord splits off the first word, without punctuation, and returns the
// rest of the line with leading punctuation and spaces removed.
func leadWord(line string) (string, string) {
	words := strings.Fields(line)
	if len(words) == 0 {
		return "", ""
	}
	lead := strings.TrimFunc(words[0], func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) })
	rest := strings.TrimSpace(strings.TrimPrefix(line, words[0]))
	rest = strings.TrimLeftFunc(rest, func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) })
	return lead, rest
}

func startsWithPhrase(line string, phrases []string) bool {
	for _, p := range phrases {
		if strings.HasPrefix(line, p) && boundary(line, len(p)) {
			return true
		}
	}
	return false
}

func firstLine(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = s[:i]
	}
	s = strings.ToLower(strings.TrimSpace(s))
	return strings.NewReplacer("’", "'", "‘", "'").Replace(s)
}

func oneOf(word string, list []string) bool {
	for _, w := range list {
		if word == w {
			return true
		}
	}
	return false
}

// hasPhrase matches a phrase on word boundaries.
func hasPhrase(line string, phrases []string) bool {
	for _, p := range phrases {
		for i := 0; ; {
			j := strings.Index(line[i:], p)
			if j < 0 {
				break
			}
			start, end := i+j, i+j+len(p)
			if boundary(line, start-1) && boundary(line, end) {
				return true
			}
			i = start + 1
		}
	}
	return false
}

func boundary(s string, i int) bool {
	if i < 0 || i >= len(s) {
		return true
	}
	r := rune(s[i])
	return !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '\''
}

// OutcomeCount is how many steps of a set of sessions succeeded and how many
// were corrected.
type OutcomeCount struct {
	Succeeded int `json:"succeeded"`
	Corrected int `json:"corrected"`
}

// Outcomes counts step outcomes per session ref.
func Outcomes(dialogues []Dialogue) map[string]OutcomeCount {
	out := make(map[string]OutcomeCount, len(dialogues))
	for _, d := range dialogues {
		var c OutcomeCount
		for _, s := range Steps(d) {
			switch s.Outcome {
			case OutcomeSuccess:
				c.Succeeded++
			case OutcomeCorrected:
				c.Corrected++
			}
		}
		out[sessionRef(d.Tool, d.SessionID)] = c
	}
	return out
}

// withOutcomes sets each proposal's counts from the sessions it cites.
func withOutcomes(in []Proposal, counts map[string]OutcomeCount) []Proposal {
	for i := range in {
		var c OutcomeCount
		for _, ref := range in[i].Sessions {
			got := counts[ref]
			c.Succeeded += got.Succeeded
			c.Corrected += got.Corrected
		}
		in[i].Succeeded, in[i].Corrected = c.Succeeded, c.Corrected
	}
	return in
}
