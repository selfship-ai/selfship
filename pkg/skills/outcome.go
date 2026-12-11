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
// anywhere in the first correctionWindow bytes of the line, since pushback
// comes first and a long request often says "that is wrong" about something
// else. Approval phrases, correctionStarts, and notCorrections
// match only at the start of the line, read with punctuation removed, so
// "no, it's fine" reads as "no it's fine". An approval may follow an agree
// word ("yes, merge it"), so "add sources so it works" is not an approval.
// A lead word matches only as the first word. Corrections are checked first.
// notCorrections start lines that lead with "no" but do not push back, and
// waitFor words after "wait" make it an instruction ("wait for the deploy").
// A line that starts with "/" runs a slash command and is neutral.
var (
	correctionLeads = []string{
		"no", "nope", "nah", "wait", "stop", "ugh", "wrong", "incorrect", "revert", "undo", "rollback", "wtf",
	}
	correctionStarts = []string{
		"not quite", "not really", "that's wrong", "thats wrong", "that is wrong", "this is wrong", "it's wrong",
		"its wrong",
	}
	correctionPhrases = []string{
		"still broken", "still failing", "still fails", "still not", "still doesn't", "still does not",
		"still doesnt", "still don't", "still dont", "still do not", "still can't", "still cant", "still cannot",
		"still no", "still getting", "still seeing", "still the same", "still wrong", "still an error",
		"something's wrong", "somethings wrong",
		"something is wrong", "something went wrong", "not what i", "did you miss",
		"not right", "not true", "isn't true", "not good enough", "not upto", "not up to", "doesn't work",
		"does not work", "doesnt work", "didn't work", "did not work", "didnt work", "not working",
		"isn't working", "is not working", "it broke", "you broke", "broke the", "broken again", "revert that",
		"revert it", "revert the", "undo that", "undo it", "roll back", "rolled back", "you missed", "you forgot",
		"you didn't", "you did not", "don't do", "do not do", "shouldn't have", "should not have",
		"why did you", "why are you", "why didn't you", "why didnt you", "what the hell", "this is dangerous",
		"try again", "same error again", "same issue again", "same problem again", "still happening",
		"[request interrupted by user", "i said",
	}
	notCorrections = []string{
		"no need", "no worries", "no problem", "no rush", "no prob", "no its fine", "no it's fine",
		"no it is fine", "no thats fine", "no that's fine", "no its ok", "no it's ok", "no thats ok",
		"no that's ok", "no change needed", "no changes needed", "no further changes", "nope its all good",
		"nope it's all good", "no its all good", "no it's all good", "no all good", "nope all good",
	}
	waitFor       = []string{"for", "until", "till", "a", "on", "while"}
	agreeLeads    = []string{"yes", "yeah", "yep", "yup", "ok", "okay", "okaym", "sure"}
	approvalLeads = []string{
		"perfect", "great", "nice", "awesome", "excellent", "thanks", "thank", "thx", "ty", "lgtm", "works",
		"worked", "cool", "beautiful", "brilliant", "amazing", "good", "exactly", "yay", "sweet",
	}
	approvalPhrases = []string{
		"it works", "that works", "this works", "works now", "working now", "it's working", "its working",
		"working fine", "that worked", "it worked", "looks good", "look good", "looks great", "looks fine",
		"this is fine", "that's fine", "thats fine", "i can confirm", "confirmed", "ship it", "ship",
		"commit", "git commit", "new branch commit", "push", "merge", "go live", "lets go live",
		"let's go live", "deploy it", "redeploy", "good job", "well done",
		"all good", "that's it", "thats it", "that fixed", "fixed it", "nailed it", "love it", "much better",
	}
)

// Classify labels a step by the first line of the person's next message.
func Classify(next string) string {
	line := firstLine(next)
	if line == "" || strings.HasPrefix(line, "/") {
		return OutcomeNeutral
	}
	plain := plainLine(line)
	lead, rest := leadWord(plain)
	leadCorrects := oneOf(lead, correctionLeads) && !startsWithPhrase(plain, notCorrections)
	if lead == "wait" {
		next, _ := leadWord(rest)
		leadCorrects = !oneOf(next, waitFor)
	}
	switch {
	case hasPhrase(window(line), correctionPhrases), leadCorrects, startsWithPhrase(plain, correctionStarts):
		return OutcomeCorrected
	case startsWithPhrase(plain, approvalPhrases), oneOf(lead, approvalLeads):
		return OutcomeSuccess
	case oneOf(lead, agreeLeads) && startsWithPhrase(rest, approvalPhrases):
		return OutcomeSuccess
	}
	return OutcomeNeutral
}

// correctionWindow is how much of a line is searched for correction phrases.
const correctionWindow = 120

// window cuts line to correctionWindow bytes, ending at a word boundary so a
// phrase is never matched on half of a word.
func window(line string) string {
	if len(line) <= correctionWindow {
		return line
	}
	cut := strings.LastIndexByte(line[:correctionWindow], ' ')
	if cut < 0 {
		cut = correctionWindow
	}
	return line[:cut]
}

// plainLine replaces punctuation other than apostrophes and "&" with spaces
// and collapses runs of space.
func plainLine(line string) string {
	mapped := strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsDigit(r) || r == '\'' || r == '&' {
			return r
		}
		return ' '
	}, line)
	return strings.Join(strings.Fields(mapped), " ")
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
