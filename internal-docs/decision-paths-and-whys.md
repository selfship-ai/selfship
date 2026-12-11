# Decision paths and whys: experiment notes

Status: experiment, December 2026. Branch `exp/decision-whys`. Code in
`experiments/decisions/`. Experiment v2 has since been graduated into the
daemon and `/behaviour` UI — see [Behaviour Analysis & `/behaviour` Page](behaviour.md).

## Intention

Selfship stores the chats between a person and their coding agents and already
labels each step's outcome (corrected, success, neutral). We wanted to go one
level further and model **how a person steers an agent**:

1. **Decision paths.** At the end of most replies the agent offers a next step.
   Sometimes the person takes it, sometimes ignores it, sometimes goes deep
   along a chain of offers, sometimes broad across many threads, sometimes
   neither. What are the recurring paths and workflows?
2. **Whys.** Why does the person decide that way? We treat each why as a
   hypothesis with evidence, kept in three layers:
   - **L1 module:** a decision about one piece of code, API or data shape.
   - **L2 product / operations:** architecture, deployment, cost, security,
     what end users see.
   - **L3 person:** the person's own way of working, true across projects.
   Whys should be derived from the data, gain or lose support as new evidence
   arrives, and be promoted to a wider layer when they hold across repos.
3. **Test the whys.** An engine that builds whys from earlier evidence,
   uses them to predict the person's next decision, compares the prediction with
   what the person did, and updates. Its accuracy tells us whether the whys are
   real or only plausible.

The data is one person's own history: 776 sessions with at least two messages
from the person, 7,601 steps, April to December 2026, mostly from Cursor, Claude
Code and Hermes.

## Method

Everything reads `selfship.db` read-only and writes to a separate SQLite file,
`~/.selfship/experiments/decisions/decisions.db`, plus an HTML report next to
it.

```
go run ./experiments/decisions extract   # sessions → steps (pkg/skills), offers by rules
go run ./experiments/decisions label     # Jev: intent, offer, response, why-not, reason layer
go run ./experiments/decisions themes    # Jev: theme for each reason sentence
go run ./experiments/decisions derive    # goal trees, hypotheses, evidence
go run ./experiments/decisions engine    # why engine replay (more Jev calls)
go run ./experiments/decisions report    # report.html
```

**Labelling.** Every model call is one TypeSafe Jev `choice` call with secrets
redacted, cached in a `labels` table by a hash of the text it judged. About
20,500 calls in total, none failed, roughly 45 calls a second at 12 workers.

| Question | Asked of | Choices |
|---|---|---|
| intent | each person message | plan, build, debug, review, verify, ship, ops, research, write, continue |
| offer | the agent's closing text, when rules or a `?` suggest an offer | none, ship, verify, extend, fix, cleanup, explore, choose |
| response | the closing offer plus the person's next message | accept, modify, redirect, correct, decline |
| why_not | responses that did not take the offer | off_goal, new_priority, wrong_approach, keeps_control, not_ready, enough, needs_info |
| reason_layer | person sentences with a reason marker ("because", "so that", "never", …) | module, product, personal, none |
| theme | reason sentences with a layer | 13 candidate themes + other |
| why_conflict, why_fit | the offer in context | which theme the offer goes against / serves, or none |
| why_enforced | the offer plus the person's reply | which theme the reply insists on, or none |
| decide | the offer in context, with or without known whys | take, pass |

A response of accept or modify counts as **taking** the offer.

**Goal tree.** Rules: taking an offer goes one level deeper. A correction or a
bare "continue" stays on the same goal. Otherwise the step is matched to open
threads by shared files and content words: a match with the current thread is a
sibling, a match with an older thread is a return to it, and no match starts a
new thread.

**Pathways.** Each session becomes its sequence of intents, with repeats merged
and "continue" dropped. The analysis mines 3–5 step sequences that recur in 6+
sessions, keeps the longest version of each, and builds a next-intent transition
matrix.

**Hypotheses.** These are stored with Beta-style support and contradiction,
evidence rows, and a monthly history.
- **Stated whys** come from reason sentences grouped by theme. Each session
  counts once.
- **Revealed whys** come from choices, replayed in time order. Each decision
  that fits a claim supports it, and each one that doesn't counts against it.
- **Scope.** A claim that holds in 3+ repos is person-level. A product theme
  said in 3+ repos is flagged as a candidate for L3.
- **Themes.** The 13 candidate themes were drafted once by reading a sample of
  reason sentences. In the full design, a generative model would propose and
  revise them each pass (see TODO).

## Results: decision paths

**Offers.** The agent ended a step with an offer 1,934 times. The person
answered 1,841 of them and took **53%**.

Take rate by kind of offer (taken as-is + with changes):

| Offer | n | Taken |
|---|---|---|
| Clean up / refactor | 63 | 73% |
| Fix a remaining issue | 231 | 58% |
| Ship (commit, PR, deploy) | 244 | 57% |
| Pick between options | 587 | 52% |
| Build more | 336 | 50% |
| Investigate / plan / write | 205 | 48% |
| Verify (test, run) | 175 | 45% |

Take rate by what the person was doing at the time:

| Doing | n | Taken |
|---|---|---|
| Review | 127 | 69% |
| Verify | 245 | 62% |
| Plan | 139 | 56% |
| Build | 232 | 52% |
| Ship | 61 | 51% |
| Write | 91 | 51% |
| Ops | 203 | 50% |
| Debug | 235 | 47% |
| Research | 395 | 46% |

The kind of offer matters little. The person follows the agent during review
and verification, and steers during research and debugging.

**Why offers are passed over** (Jev's reading of the reply, 873 passes):

| Reason | Share |
|---|---|
| Needs to understand something first | 33% |
| Something more urgent came up | 25% |
| Off the goal they are driving | 17% |
| Work not trusted yet: check or fix first | 16% |
| Wants to do or decide it themselves | 5% |
| Disagrees with the approach | 3% |
| Has enough, stops | 1% |

After passing on an offer, the next request is most often a question
(research, 31%).

**Depth and breadth.**

| How each next step moved | Share |
|---|---|
| Came back to an earlier thread | 33% |
| Started a new thread | 31% |
| Sideways (related task, same area) | 16% |
| Went deeper (took the agent's next step) | 14% |
| Said continue | 4% |
| Retried after a correction | 2% |

| Session shape | Share |
|---|---|
| Short (under 4 steps) | 30% |
| Never took an offer: drove every step | 26% |
| Broad: many threads, shallow | 21% |
| Mixed | 19% |
| Deep: followed one chain down | 4% |

The rule-based tree splits related questions with different wording into new
threads, so "new" is overstated (see TODO).

**Top pathways** (sessions containing the sequence):

| Pathway | Sessions |
|---|---|
| Build → Verify → Ship | 76 |
| Research → Build → Research | 48 |
| Verify → Build → Verify (fix loop) | 44 |
| Research → Build → Verify | 43 |
| Verify → Review → Ship | 42 |
| Build → Verify → Review | 40 |
| Build → Research → Build | 39 |
| Plan → Build → Verify | 37 |

Strongest transitions: Plan → Build 36%, Review → Ship 32%, Build → Verify 29%,
Verify → Ship 29%, Research → Build 27%, Write → Ship 26%.

## Results: whys

Stated whys (sessions in which the person gave such a reason, and how many repos
they span):

| Layer | Why | Sessions | Repos |
|---|---|---|---|
| L3 | Claims must be grounded in evidence | 22 | 8 |
| L3 | Do exactly what's needed, nothing more | 18 | 4 |
| L3 | Keep a way back / try before committing | 12 | 6 |
| L3 | Plan before code | 10 | 4 |
| L3 | Write so a human gets it in one read | 10 | 4 |
| L3 | Make it easy for a human reviewer to judge | 9 | 4 |
| L2 | Shaped by what end users see and do | 42 | 8 |
| L2 | One consistent path, deterministic behaviour | 25 | 10 |
| L2 | Deploys and services must recover on their own | 22 | 9 |
| L2 | Fewer moving parts and services | 19 | 5 |
| L2 | Least exposure and fail-safe security | 16 | 10 |
| L2 | Cost and spend matter | 8 | 3 |

L1 module reasons are kept as a per-repo decision log, 3–52 sessions per repo.
Every L2 theme spans 3+ repos, so each is flagged as possibly the person's own
operating habit rather than one product's. The promotion rule needs a stricter
test than repo count.

Revealed whys (tested against choices):
- **Ships on their own word**, rarely by accepting an offer: 86% of 508 shipping
  events. Established.
- **Takes cleanup offers**: 72% of 32. Established, in 2 repos.
- Claims of the form "passes on offer kind X mainly because Y" all came out
  contradicted or near 50%. No single reason dominates any offer kind.
- A table of take rate by (offer kind × current intent), trained on the first
  70% of decisions, was right 51% of the time on the last 30%. Always guessing
  the most common answer was right 55%.

## Results: the why engine

The engine replays the 1,841 answered offers in time order and uses only
earlier evidence at each step:
- A theme becomes **known** once it has been stated in 3+ earlier sessions.
- Each why keeps two track records: how often the person passed when an offer
  went against it, and how often the person took an offer that served it.
- Every 25 decisions, a why whose record in one situation (one intent or offer
  kind) beats its overall record by 10+ points, at 75%+ on 8+ cases, **grows a
  child** for that situation. Children override their parent there.
- A why with 12+ cases that is right less than 42% of the time is **retired**,
  and comes back if its record recovers past 50%.
- Over the replay it grew 16 children and retired 2.

**Test 1: take or pass.** None of the predictors beats chance by much.

| Predictor | Accuracy | On takes | On passes |
|---|---|---|---|
| Base rate so far | 52.1% | 81% | 20% |
| Context table (offer kind × intent) | 54.2% | 61% | 47% |
| Context + known whys | 54.2% | 62% | 46% |
| Jev, conversation only | 52.7% | 94% | 7% |
| Jev, conversation + known whys | 53.7% | 86% | 18% |

No predictor improves steadily over time. In the last quarter, the base rate and
Jev + whys both reach 58%, because more offers were taken in that period, which
favours any predictor that leans towards "take". Given
the whys, Jev predicts more passes, but not more correctly. The Jev reading of
which why an offer "goes against" was not informative on its own: when an offer
went against "grounded in evidence", the person passed 44% of the time, below
the overall 47%.

**Test 2: which principle the reply will insist on.** 1,012 of 1,841 replies
insisted on one of the principles. Before seeing the reply, the engine names the
why the offer goes against, but only once that why's record beats its base rate
by half again on 8+ cases. Jev's reading of the actual reply is the answer.

- The engine named a why 205 times and was right 23 times. Chance, from each
  why's base rate, would give about 5.
- On the second half of the history it was right 15.9% of the time (138 cases).
  Always naming the most common principle was right 14.3% (921 cases).
- Per why:

| Why the offer went against | Named | Hits | By chance | Lift |
|---|---|---|---|---|
| Least exposure and fail-safe security | 104 | 14 | 2.3 | 6.0× |
| Keep a way back / try before committing | 30 | 3 | 0.9 | 3.3× |
| Deploys and services must recover on their own | 23 | 1 | 0.4 | 2.4× |
| One consistent path, deterministic behaviour | 27 | 0 | 0.7 | 0× |
| Plan before code | 8 | 4 | 0.4 | 11× (small) |

## What we learned

1. **Whys do not decide whether an offer is taken.** That turns mostly on
   whether the person understands the offer yet and what else is urgent. The
   offer's category and the person's principles add nothing measurable.
2. **Some whys predict how the person pushes back.** Security is the clearest
   case: an offer that touches exposure draws a reply that insists on it about 6
   times as often as chance. Keep-a-way-back and self-healing ops show weaker
   lift on small counts.
3. **So whys belong before the offer, not in the decision to offer.** An agent
   that knows the person's whys should shape a proposal to meet them, for
   example by stating safeguards when a step touches exposure or can't be
   undone. It shouldn't decide whether to offer at all.
4. **Offers are often premature.** A third of passes are "I need to understand
   first", and the most common follow-up is a question. Explaining before
   offering may matter more than which offer is made.
5. **The workflows are short and loop-shaped.** Build → Verify → Ship and the
   Verify ↔ Build fix loop dominate. Deep chains of accepted offers are rare
   (4% of sessions), and in 26% of sessions the person drives every step.

## Limits

- Labels were spot-checked, not measured against hand labels.
- "Fix 1 and 2" counts as a full accept even when three items were offered.
- Cursor's "Implement the plan as specified" is a template, and it counts as
  taking an offer.
- Theme names were drafted after reading sentences from the whole history, so
  the engine's time ordering applies to evidence, not to theme names.
- Stated whys only gather support; nothing contradicts them yet.
- The step outcome before a decision uses the word lists, so most steps read
  neutral.
- One person's data. Repo count is a weak signal for promoting a why to L3.
- Chat text was sent to the configured decision provider for labelling,
  redacted, as the daemon already does for step labels. Results and quotes stay
  on the local machine. This doc keeps only aggregates.

## Audit of v1 & Pipeline Fixes

Before extending the experiment, we audited v1's code and `decisions.db` and
found several measurement, evaluation, and framing flaws:

1. **Test 2 ("6× lift on pushback") was largely a topic-echo artifact.**
   - Both `why_conflict` (predictor) and `why_enforced` (ground truth) used the
     same model, the same 12 criteria, and both received `[Agent, end of reply]`
     (1,200–1,500 chars).
   - **11 of the 23 Test 2 hits (48%) were actually `accept` replies** (e.g.
     short confirmations where the agent's text mentioned security or planning),
     and 36.9% of all `accept` replies were labelled as "insisting on a
     principle" (55% of all replies overall).
   - `Half2Engine` (15.9%) was scored only on the 138 cases where it chose to
     predict (15% coverage), while `Half2Base` (14.3%) was scored on all 921
     cases (100% coverage), and lift used full-history base rates after gating
     on early lift (winner's curse).
2. **`why_fit` was uncalibrated and Test 1 was starved of context.** `why_fit`
   returned `none` only 20 times out of 1,841 (98.9% non-`none`), flooding
   `whys` and `jev+whys` with noise. `offerState` also omitted prior turns and
   tool activity.
3. **Prompt contamination & cache-key collision in `jev+whys`.** `decideState`
   appended `<!-- whys ... -->` directly into the conversation text sent to Jev
   and rounded rates to `%.1f` while `decideInstr` formatted `%.0f%%`.
4. **Measurement & pipeline bugs fixed in code:**
   - **Timestamps:** `COALESCE(created_at, ...)` did not skip empty strings,
     leaving 15 Claude Code sessions at `started_at = ''` (sorted to the start
     of replay). Wrapping with `NULLIF(..., '')` reduced empty timestamps from
     **15 → 0**, and chronological replays now exclude any empty timestamps.
   - **Technical reason sentences:** `reasonSentences` previously dropped any
     message containing ` ``` `, `**`, or `\n#`, and any sentence with `>= 2`
     backticks (eliminating sentences with even one inline code span). It now
     skips fenced blocks, headings, and blockquotes line-by-line while keeping
     inline code spans.
   - **In-sample snooping in `revealed()`:** Claim direction and top pass-over
     reason are now chosen on the first 30% warmup and evaluated out-of-sample
     on the remaining 70%. This exposed `offer-cleanup` (previously reported as
     "established, 72% of 32") as **`contradicted` (16.3% on 45 held-out
     decisions)** due to non-stationarity across the history.
   - **`ship-self` double-counting & unit bug:** Replies accepting a ship offer
     are no longer double-counted as self-initiated `intent=ship` on the next
     step (removing 66 overlaps; `86.3% → 85.3%`), and `report.go` now displays
     actual evidence count (**950** events) instead of `alpha + beta - 2`
     (which halved counts due to `weight = 0.5`).
   - **Engine bookkeeping:** Replaced `liveChildOnly` with `matchingChildren`
     so `intent` children no longer starve `offer` children, and split
     retirement into per-direction `againstRetired` / `fitRetired`. On cached
     data, `whys` improved from `54.2%` (`46.0%` on passes) to **`54.5%`**
     (`53.2%` on passes), beating `context` (`54.0%`) for the first time.
   - **Framing mismatch:** Operationalizing "human decisions" only as responses
     to agent closing offers missed ~75% of turns (and 26% of sessions where no
     offer was ever taken).

## Experiment v2: Offer-Free Human Decision & Rationale Analysis

To address the framing flaw directly, we built an offer-free pipeline
(`v2-label`, `v2-peek`, `v2-test`, `v2-report`) over **all 6,825 post-agent
human turns** (`idx > 0`), with rich pre-reply context (earlier human message,
agent files/commands/failed tool calls, and agent reply) and clean cache keying
(`hash(instr + "\x00" + state)`).

```
go run ./experiments/decisions v2-label    # v2_dtype + v2_why across all idx > 0 turns
go run ./experiments/decisions v2-peek     # spot-check 20 random labelled turns
go run ./experiments/decisions v2-test     # strict chronological 70/30 session holdout
go run ./experiments/decisions v2-report   # triggers, chains, per-class F1, report_v2.html
```

### Coverage & Distributions

**6,141 of 6,825 turns (90.0%)** were substantive steering decisions (**3.3×**
v1's 1,841 offer answers), with only `1.8%` `unclear`:

| Decision Type (`v2_dtype`) | Turns | Share |
|---|---:|---:|
| `pivot` | 1,401 | 20.5% |
| `seek_clarity` | 1,275 | 18.7% |
| `verify_first` | 940 | 13.8% |
| `choose_approach` | 906 | 13.3% |
| `approve_ship` | 837 | 12.3% |
| `none` | 684 | 10.0% |
| `correct_reject` | 562 | 8.2% |
| `narrow_scope` | 220 | 3.2% |

| Decision Why (`v2_why`, n = 6,141) | Turns | Share |
|---|---:|---:|
| `ready_to_advance` | 2,071 | 33.7% |
| `distrust_or_error` | 1,334 | 21.7% |
| `needs_research` | 957 | 15.6% |
| `different_pov` | 560 | 9.1% |
| `risk_or_safety` | 392 | 6.4% |
| `scope_or_focus` | 328 | 5.3% |
| `did_not_understand` | 244 | 4.0% |
| `priority_shift` | 145 | 2.4% |
| `unclear` | 110 | 1.8% |

### Situational Triggers & Friction Chains

- **Failed tool calls (`prev_failed > 0`):** `distrust_or_error` jumps from
  **19% → 28%** (+9 points).
- **Planning (`plan`):** `different_pov` is the **#1 driver at 25%** (nearly 3×
  overall) and `scope_or_focus` jumps to **13%** (2.5× overall).
- **Building (`build`):** `distrust_or_error` is the **#1 driver at 34%**,
  exceeding `ready_to_advance` (33%).
- **Operations (`ops`):** `risk_or_safety` nearly doubles to **11%**, and
  `needs_research` hits **21%**.
- **Research (`research`):** `needs_research` reaches **30%**.
- **Across agents:** Cursor turns show **24% `distrust_or_error`** vs. Claude
  Code's **11%** (while Claude Code shows **14% `risk_or_safety`** and Hermes
  **15% `different_pov`**).
- **Within-session chains:** `needs_research → needs_research` recurs **31%**
  of the time; `distrust_or_error → distrust_or_error` loops **27%** of the
  time; `different_pov` is followed by `distrust_or_error` (24%) or another
  `different_pov` (20%).

### Predictive Test (Strict Chronological Session-Level 70/30 Holdout)

Train: 524 earlier sessions (4,193 turns). Test: 225 later sessions (1,778
turns). Every model predicts `v2_why` **before seeing the human's reply** and
is scored on the **exact same 100% of test turns**.

| Model | 8-class Acc | 8-class Macro-F1 | 4-bucket Acc | 4-bucket Macro-F1 | Friction Acc | Friction F1 |
|---|---:|---:|---:|---:|---:|---:|
| `base` (majority class) | 35.2% | 0.065 | 37.5% | 0.136 | 37.5% | 0.000 |
| `prev_why` (Markov) | 35.9% | 0.106 | 38.8% | 0.222 | 43.3% | 0.272 |
| `situation` (Naive Bayes) | 35.6% | 0.156 | 39.8% | 0.312 | 50.1% | 0.483 |
| **`jev_before` (pre-reply state only)** | 34.3% | **0.240** | **41.1%** | **0.382** | **57.3%** | **0.643** |
| `jev+profile` (pre-reply + past rates) | **36.7%** | 0.197 | 41.0% | 0.319 | 50.4% | 0.499 |

*(4 buckets: `epistemic` = `did_not_understand` + `needs_research`; `alignment`
= `different_pov` + `scope_or_focus`; `trust_risk` = `distrust_or_error` +
`risk_or_safety`; `progress` = `ready_to_advance` + `priority_shift`. Friction
= first three buckets vs. `progress`.)*

Per-class F1 (`situation` vs. `jev_before` vs. `jev+profile`):

| Why | Support | `situation` F1 | `jev_before` F1 | `jev+profile` F1 |
|---|---:|---:|---:|---:|
| `ready_to_advance` | 626 | 0.499 | 0.449 | 0.492 |
| `needs_research` | 267 | 0.350 | 0.341 | 0.346 |
| `distrust_or_error` | 348 | 0.238 | **0.324** | 0.285 |
| `risk_or_safety` | 162 | 0.012 | **0.300** | 0.298 |
| `different_pov` | 148 | 0.092 | **0.263** | 0.038 |
| `scope_or_focus` | 111 | 0.058 | **0.148** | 0.048 |
| `did_not_understand` | 75 | 0.000 | **0.063** | 0.022 |
| `priority_shift` | 41 | 0.000 | 0.030 | 0.045 |

### What v2 Proved

1. **Offer-free decision drivers have real pre-reply predictive signal.**
   Unlike v1, `jev_before` beats every baseline across Friction F1 (`0.643` vs.
   `0.483` Naive Bayes / `0.000` base), 4-bucket Macro-F1 (`0.382` vs. `0.312`
   / `0.136`), and 8-class Macro-F1 (`0.240` vs. `0.156` / `0.065`).
2. **Aggregate frequency profiles hurt minority-class recall.** Passing raw
   historical percentages (`jev+profile`) nudged raw accuracy up (`34.3% →
   36.7%`) by pulling predictions toward `ready_to_advance`, which collapsed
   `different_pov` F1 (`0.263 → 0.038`) and `scope_or_focus` F1 (`0.148 →
   0.048`). Personalization needs **concrete learned preferences and
   constraints**, not raw class base rates.

## Decision Provider Layer (TypeSafe & OpenRouter)

To decouple structured decision calls from a single billing account and allow
future providers to be added cleanly, we added a pluggable provider layer in
`pkg/inference/decision_provider.go`:
- `ChoiceClient` and `DecisionProvider` interfaces with a shared base
  (`baseDecisionProvider` + `systemOneClient`).
- Built-in providers with static supported model lists:
  - **`typesafe`** (`https://api.typesafe.ai/v1/systemone`, model `jev-1.14.0`)
  - **`openrouter`** (`https://openrouter.ai/api/alpha/decisions`, model `typesafe/jev-1.14`)
- Wired into `pkg/skills`, `internal/evaluation`, the Settings UI
  (`Evaluation → Step labels` with Provider + Model selectors and separate
  mode-`0600` key files), `experiments/decisions`, and `README.md`.

## Next

- **Hand-label ~100–200 held-out v2 turns** to measure Jev label accuracy
  independently of the same model family.
- **Extract concrete preferences/constraints** from `different_pov`,
  `risk_or_safety`, and `scope_or_focus` turns and test whether retrieving
  those beats `jev_before` (unlike raw frequency profiles).
- **Dynamic themes & better goal tree** (from `experiments/decisions/TODO.md`):
  update stated themes from `other` each pass and use Jev + agent files/commands
  to track open/closed threads.
