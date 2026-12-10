package skills

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/selfship-ai/selfship/pkg/inference"
)

func TestClassify(t *testing.T) {
	cases := map[string]string{
		"no, that's the wrong table":                   OutcomeCorrected,
		"Nope":                                         OutcomeCorrected,
		"wait — don't push yet":                        OutcomeCorrected,
		"It's still broken on staging":                 OutcomeCorrected,
		"that's wrong, use the v2 endpoint":            OutcomeCorrected,
		"Please revert that change":                    OutcomeCorrected,
		"the build still doesn’t pass":                 OutcomeCorrected,
		"[Request interrupted by user]":                OutcomeCorrected,
		"why did you delete the fixture?":              OutcomeCorrected,
		"Perfect!":                                     OutcomeSuccess,
		"works now, thanks":                            OutcomeSuccess,
		"Looks good. Ship it":                          OutcomeSuccess,
		"commit this":                                  OutcomeSuccess,
		"great, now do the same for the api":           OutcomeSuccess,
		"now add a test for the empty case":            OutcomeNeutral,
		"yes, merge it":                                OutcomeSuccess,
		"yes push it directly on main":                 OutcomeSuccess,
		"no need, this is good to send":                OutcomeNeutral,
		"abstract it out so it works for more sources": OutcomeNeutral,
		// Found by reading labelled steps from real history.
		"wait for the pr":                                OutcomeNeutral,
		"wait for 10 minutes, check greptile":            OutcomeNeutral,
		"wait, all of this was working a few hours back": OutcomeCorrected,
		"no, its fine. can you put these lists in gtm":   OutcomeNeutral,
		"no change needed, comment with your findings":   OutcomeNeutral,
		"add this as a comment in the same issue":        OutcomeNeutral,
		"/double-check in case you missed anything":      OutcomeNeutral,
		"(b) i still dont see a small table":             OutcomeCorrected,
		"hmm, this is dangerous. make it env specific":   OutcomeCorrected,
		"why are you trying with usdg and not usdc?":     OutcomeCorrected,
		"your message says x, which is not true":         OutcomeCorrected,
		"not now, for now just create a plan":            OutcomeNeutral,
		"nope, its all good.":                            OutcomeNeutral,
		"something's wrong. a comment was recorded":      OutcomeCorrected,
		"explore option d in detail. what would it take for us to do that? can we also have a situation where if a certain app does not contain any changes, that is not": OutcomeNeutral,
		"investigate more into these issues and tell me everything that is wrong here and what would set them correctly please thanks":                                    OutcomeNeutral,
		"commit push":                         OutcomeSuccess,
		"push":                                OutcomeSuccess,
		"commit now":                          OutcomeSuccess,
		"git commit, push origin,":            OutcomeSuccess,
		"new branch, commit, push, no pr":     OutcomeSuccess,
		"lets go live.":                       OutcomeSuccess,
		"yup":                                 OutcomeNeutral,
		"yes, redeploy":                       OutcomeSuccess,
		"this is fine. also add some logging": OutcomeSuccess,
		"okay i can confirm i see this in the ui": OutcomeSuccess,
		"commit in new branch push & open pr":     OutcomeSuccess,
		"knowledge base is in docs/":              OutcomeNeutral, // "no" is not a prefix match
		"notes:\nno, this line does not count":    OutcomeNeutral, // only the first line is read
		"":                                        OutcomeNeutral,
		"the network works differently on prod.":  OutcomeNeutral, // "works" leads only as the first word
	}
	for in, want := range cases {
		if got := Classify(in); got != want {
			t.Errorf("Classify(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestStepsLabelOutcomes(t *testing.T) {
	d := Dialogue{Tool: "cursor", SessionID: "s", Turns: []Turn{
		{Role: "assistant", Text: "Ready."},
		{Role: "user", Text: "deploy staging"},
		{Role: "assistant", Text: "Deployed."},
		{Role: "user", Text: "no, the other cluster"},
		{Role: "assistant", Text: "Deployed to the other cluster."},
		{Role: "user", Text: "perfect"},
		{Role: "assistant", Text: "Done."},
	}}
	var got []string
	for _, s := range Steps(d) {
		got = append(got, s.Outcome)
	}
	want := []string{OutcomeNeutral, OutcomeCorrected, OutcomeSuccess, OutcomeEnd}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("outcomes = %v, want %v", got, want)
	}
	rendered := renderDialogue(clipDialogue(d))
	if !strings.Contains(rendered, "User: deploy staging\nAssistant: Deployed.\n  → corrected\n") ||
		!strings.HasSuffix(rendered, "User: perfect\nAssistant: Done.\n  → end\n") {
		t.Fatalf("rendered:\n%s", rendered)
	}
	counts := Outcomes([]Dialogue{d})["cursor s"]
	if counts.Succeeded != 1 || counts.Corrected != 1 {
		t.Fatalf("counts = %+v", counts)
	}
}

func TestClipKeepsCorrectedStepsFirst(t *testing.T) {
	var turns []Turn
	for i := 0; i < 12; i++ {
		turns = append(turns,
			Turn{Role: "user", Text: fmt.Sprintf("step %d %s", i, strings.Repeat("u", maxTurnRunes))},
			Turn{Role: "assistant", Text: fmt.Sprintf("answer %d %s", i, strings.Repeat("a", maxTurnRunes))})
	}
	// Step 10 is corrected by step 11's message; step 11 holds the fix.
	turns[22].Text = "still broken, the port is wrong"
	turns[23].Text = "Fixed: the port is 5433."
	d := Dialogue{Tool: "cursor", SessionID: "s", Turns: turns}
	rendered := renderDialogue(clipDialogue(d))
	for _, want := range []string{"answer 10", "→ corrected", "User: still broken, the port is wrong\nAssistant: Fixed: the port is 5433.\n", "step 0 ", "steps left out)"} {
		if !strings.Contains(rendered, want) {
			t.Fatalf("rendered missing %q:\n%s", want, rendered)
		}
	}
	if strings.Index(rendered, "step 0 ") > strings.Index(rendered, "answer 10") {
		t.Fatalf("kept steps are out of order:\n%s", rendered)
	}
	// The labels come from the full session, not from the steps that were kept.
	for _, s := range Steps(clipDialogue(d)) {
		if strings.HasPrefix(s.Assistant[0], "answer 10") && s.Outcome != OutcomeCorrected {
			t.Fatalf("step 10 outcome after clipping = %q", s.Outcome)
		}
	}
}

// A corrected step followed by its fix reaches the model labelled, and a skill
// whose failure mode comes from it is kept with the step counts of its sessions.
func TestCorrectionAndFixBecomeAFailureMode(t *testing.T) {
	var dialogues []Dialogue
	for _, id := range []string{"a", "b", "c"} {
		dialogues = append(dialogues, Dialogue{Tool: "claude_code", SessionID: id, Turns: []Turn{
			{Role: "user", Text: "rotate the stripe key"},
			{Role: "assistant", Text: "Rotated.", Actions: []Action{{Name: "Bash", Type: ActionShell, Command: "gcloud secrets versions add stripe-key --data-file=k"}}},
			{Role: "user", Text: "no, the worker still uses the old one"},
			{Role: "assistant", Text: "Restarted the worker.", Actions: []Action{{Name: "Bash", Type: ActionShell, Command: "kubectl rollout restart deploy/worker"}}},
			{Role: "user", Text: "works now"},
			{Role: "assistant", Text: "Good."},
		}})
	}
	var prompt string
	model := &inference.Stub{ChatFn: func(_ context.Context, req inference.ChatRequest) (inference.ChatResponse, error) {
		prompt = req.User
		return inference.ChatResponse{Content: `{"skills":[
			{"key":"rotate-stripe-key","title":"Rotate the Stripe key","body":"When the Stripe key leaks.\n## Steps\n1. gcloud secrets versions add stripe-key\n## Verification\nThe worker logs show the new key id.\n## Failure modes\n- The worker keeps the old key: run kubectl rollout restart deploy/worker.","evidence":"e","sessions":["claude_code a","claude_code b","claude_code c"]},
			{"key":"no-verify","title":"No verification","body":"## Steps\n1. Do it.","evidence":"e","sessions":["claude_code a","claude_code b","claude_code c"]}
		]}`}, nil
	}}
	found, err := Discover(context.Background(), model, Input{Dialogues: dialogues})
	if err != nil {
		t.Fatal(err)
	}
	want := "User: rotate the stripe key\nAssistant: Rotated.\n  Ran: gcloud secrets versions add stripe-key --data-file=k\n  → corrected\n" +
		"User: no, the worker still uses the old one\nAssistant: Restarted the worker.\n  Ran: kubectl rollout restart deploy/worker\n  → success\n"
	if !strings.Contains(prompt, want) {
		t.Fatalf("prompt missing labelled steps:\n%s", prompt)
	}
	if len(found.Upserts) != 1 {
		t.Fatalf("upserts = %+v", found.Upserts)
	}
	p := found.Upserts[0]
	if !strings.Contains(p.Body, "## Failure modes\n- The worker keeps the old key: run kubectl rollout restart deploy/worker.") {
		t.Fatalf("body = %q", p.Body)
	}
	if p.Corrected != 3 || p.Succeeded != 3 {
		t.Fatalf("counts = %d succeeded, %d corrected", p.Succeeded, p.Corrected)
	}
}

func TestHasVerification(t *testing.T) {
	for body, want := range map[string]bool{
		"## Verification\nrun it":        true,
		"intro\n### verification steps":  true,
		"**Verification**: curl /health": true,
		"Verification: curl /health":     true,
		"## Steps\n1. verify it":         false,
		"no checks":                      false,
	} {
		if got := HasVerification(body); got != want {
			t.Errorf("HasVerification(%q) = %v", body, got)
		}
	}
}
