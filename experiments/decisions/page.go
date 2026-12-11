package main

const page = `<!DOCTYPE html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<title>How you steer coding agents — decision paths and whys</title>
<style>
.viz-root{color-scheme:light;--surface-1:#fff;--page:#f9f9f9;--ink:#191919;--ink-2:#666;--grid:#e7e7e7;--axis:#c2c2c2;--ring:rgba(11,11,11,.10);
 --s1:#257de0;--s2:#f47230;--s3:#00b894;--s4:#f2a600;--s5:#ee7fac;--on4:#0b0b0b;--good:#006c10}
@media (prefers-color-scheme:dark){:root:where(:not([data-theme="light"])) .viz-root{color-scheme:dark;--surface-1:#191919;--page:#0b0b0b;--ink:#efefef;--ink-2:#9c9c9c;--grid:#303030;--axis:#474747;--ring:rgba(255,255,255,.10);
 --s1:#338ced;--s2:#e76624;--s3:#00a888;--s4:#d28e05;--s5:#e24d8b;--good:#53c556}}
*{box-sizing:border-box}
body{margin:0;font:15px/1.5 system-ui,-apple-system,"Segoe UI",sans-serif}
.viz-root{background:var(--page);color:var(--ink);min-height:100vh;padding:32px 20px 80px}
main{max-width:1080px;margin:0 auto}
h1{font-size:28px;margin:0 0 6px;letter-spacing:-.01em}
h2{font-size:20px;margin:48px 0 4px}
h3{font-size:15px;margin:0 0 8px}
.sub{color:var(--ink-2);margin:0 0 18px;max-width:780px}
.card{background:var(--surface-1);border:1px solid var(--ring);border-radius:12px;padding:18px 20px}
.grid{display:grid;gap:16px}
.g4{grid-template-columns:repeat(4,1fr)} .g2{grid-template-columns:1fr 1fr} .g3{grid-template-columns:repeat(3,1fr)}
@media (max-width:820px){.g4,.g2,.g3{grid-template-columns:1fr 1fr}}
.stat b{display:block;font-size:30px;font-weight:600}
.stat span{color:var(--ink-2);font-size:13px}
.legend{display:flex;flex-wrap:wrap;gap:14px;font-size:13px;color:var(--ink-2);margin:0 0 12px}
.legend i{display:inline-block;width:10px;height:10px;border-radius:3px;margin-right:6px;vertical-align:-1px}
.row{display:grid;grid-template-columns:200px 1fr 56px;gap:12px;align-items:center;margin:7px 0;font-size:13px}
.row .lab{text-align:right;color:var(--ink)} .row .n{color:var(--ink-2);font-variant-numeric:tabular-nums}
.stack{display:flex;gap:2px;height:22px}
.stack div{height:100%;display:flex;align-items:center;justify-content:center;font-size:11px;color:#fff;overflow:hidden;white-space:nowrap}
.stack div:first-child{border-radius:4px 0 0 4px}.stack div:last-child{border-radius:0 4px 4px 0}
.k-accept{background:var(--s1)}.k-modify{background:var(--s2)}.k-redirect{background:var(--s3)}.k-decline{background:var(--s4);color:var(--on4)!important}.k-correct{background:var(--s5)}
.track{height:16px;position:relative}
.fill{height:100%;background:var(--s1);border-radius:0 4px 4px 0;min-width:2px}
.hbar .row{grid-template-columns:260px 1fr 70px}
.path{display:flex;flex-wrap:wrap;align-items:center;gap:6px;margin:4px 0 2px}
.chip{border:1px solid var(--ring);background:var(--page);border-radius:999px;padding:3px 11px;font-size:13px;font-weight:500}
.arrow{color:var(--ink-2)}
.pathrow{padding:12px 0;border-top:1px solid var(--grid)} .pathrow:first-child{border-top:0}
.ex{color:var(--ink-2);font-size:13px;margin-top:4px}
.cnt{margin-left:auto;color:var(--ink-2);font-size:13px;font-variant-numeric:tabular-nums}
table.hm{border-collapse:separate;border-spacing:2px;font-size:12px}
table.hm th{font-weight:500;color:var(--ink-2);padding:2px 6px}
table.hm th.r{text-align:right}
table.hm td{width:62px;height:30px;text-align:center;border-radius:4px;font-variant-numeric:tabular-nums}
.layer{border-top:4px solid var(--s1)} .layer.l2{border-top-color:var(--s2)} .layer.l1{border-top-color:var(--s3)}
.why{padding:12px 0;border-top:1px solid var(--grid)} .why:first-of-type{border-top:0}
.why .t{font-weight:600}
.meta{font-size:12px;color:var(--ink-2);display:flex;gap:10px;flex-wrap:wrap;align-items:center;margin:4px 0}
.tag{font-size:11px;border:1px solid var(--ring);border-radius:999px;padding:1px 8px;color:var(--ink-2)}
.tag.up{border-color:var(--s2);color:var(--ink)}
.q{font-size:13px;color:var(--ink-2);margin:3px 0 0 0;padding-left:10px;border-left:2px solid var(--grid)}
.spark path{fill:none;stroke:var(--s1);stroke-width:2;stroke-linecap:round;stroke-linejoin:round}
.spark .mid{stroke:var(--axis);stroke-dasharray:2 3}
.conf{display:inline-block;width:90px;height:8px;background:var(--grid);border-radius:4px;vertical-align:middle;overflow:hidden}
.conf i{display:block;height:100%;background:var(--s1)}
.tree{font-size:13px;margin:0;padding:0;list-style:none}
.tree li{padding:3px 0;display:flex;gap:8px;align-items:baseline}
.tree .e{font-size:11px;color:var(--ink-2);min-width:62px}
.tree .in{font-size:11px;border:1px solid var(--ring);border-radius:999px;padding:0 7px}
.callout{background:var(--surface-1);border-left:4px solid var(--s1);padding:12px 16px;border-radius:8px;margin:14px 0}
.small{font-size:13px;color:var(--ink-2)}
#tip{position:fixed;pointer-events:none;background:var(--ink);color:var(--surface-1);font-size:12px;padding:6px 9px;border-radius:6px;display:none;max-width:320px;z-index:9}
details summary{cursor:pointer;color:var(--ink-2);font-size:13px;margin-top:10px}
table.data{border-collapse:collapse;font-size:12px;margin-top:8px}
table.data td,table.data th{border-bottom:1px solid var(--grid);padding:3px 8px;text-align:right}
table.data td:first-child,table.data th:first-child{text-align:left}
</style></head>
<body><div class="viz-root"><main>
<h1>How you steer coding agents</h1>
<p class="sub">An experiment on {{.Sessions}} chat sessions ({{.Steps}} steps) from Selfship's store. Each step was labelled by Jev: what you asked for, what the agent offered next, how you answered, and why you passed. Hypotheses about <em>why</em> are kept in three layers with their evidence.</p>

<div class="grid g4">
 <div class="card stat"><b>{{.Sessions}}</b><span>sessions with 2+ messages from you</span></div>
 <div class="card stat"><b>{{.Offers}}</b><span>times the agent ended by offering a next step</span></div>
 <div class="card stat"><b>{{.Decided}}</b><span>of those, you answered</span></div>
 <div class="card stat"><b>{{.TakePct}}%</b><span>of answered offers taken (as-is or changed)</span></div>
</div>

<h2>1 · What you do with the agent's offers</h2>
<p class="sub">Sorted by how often you take each kind of offer. What kind of offer it is matters little; take rates sit near half.</p>
<div class="card">
 <div class="legend">{{range .RespKeys}}<span><i class="k-{{.Key}}"></i>{{.Label}}</span>{{end}}</div>
 {{range .ByOffer}}<div class="row"><div class="lab">{{.Label}}</div><div class="stack">{{range .Segs}}{{if gt .N 0}}<div class="k-{{.Key}}" style="flex:{{.N}}" data-tip="{{.Label}}: {{.N}} ({{pct .Pct}})">{{if ge .Pct 9.0}}{{pct .Pct}}{{end}}</div>{{end}}{{end}}</div><div class="n">n={{.N}}</div></div>{{end}}
 <h3 style="margin-top:22px">…and by what you were doing at the time</h3>
 {{range .ByIntent}}<div class="row"><div class="lab">{{.Label}}</div><div class="stack">{{range .Segs}}{{if gt .N 0}}<div class="k-{{.Key}}" style="flex:{{.N}}" data-tip="{{.Label}}: {{.N}} ({{pct .Pct}})">{{if ge .Pct 9.0}}{{pct .Pct}}{{end}}</div>{{end}}{{end}}</div><div class="n">n={{.N}}</div></div>{{end}}
 <p class="small">During review and verification you follow the agent's lead most. When you're researching or debugging, you steer.</p>
</div>

<div class="grid g2" style="margin-top:16px">
 <div class="card hbar"><h3>Why you pass on an offer</h3><p class="small" style="margin-top:0">Jev's reading of your reply, for every offer you didn't take as-is.</p>
  {{range .Why}}<div class="row"><div class="lab">{{.Label}}</div><div class="track"><div class="fill" style="width:{{.Note}}" data-tip="{{.Label}}: {{.N}}"></div></div><div class="n">{{pct .Pct}}</div></div>{{end}}
 </div>
 <div class="card hbar"><h3>What you ask for instead</h3><p class="small" style="margin-top:0">Your next request after passing on an offer.</p>
  {{range .Instead}}<div class="row"><div class="lab">{{.Label}}</div><div class="track"><div class="fill" style="width:{{.Note}}" data-tip="{{.Label}}: {{.N}}"></div></div><div class="n">{{pct .Pct}}</div></div>{{end}}
 </div>
</div>

<h2>2 · Deep, broad, or none at all</h2>
<p class="sub">Each step is placed in a goal tree. Taking the agent's offer goes one level <b>deeper</b>. A related request opens a <b>sibling</b>. A request matching an earlier thread goes <b>back</b> to it. Anything else starts a <b>new</b> thread.</p>
<div class="grid g2">
 <div class="card hbar"><h3>How each next step moved</h3>
  {{range .Edges}}<div class="row"><div class="lab">{{.Label}}</div><div class="track"><div class="fill" style="width:{{.Note}}" data-tip="{{.N}} steps"></div></div><div class="n">{{pct .Pct}}</div></div>{{end}}</div>
 <div class="card hbar"><h3>Session shapes</h3>
  {{range .Shapes}}<div class="row"><div class="lab">{{.Label}}</div><div class="track"><div class="fill" style="width:{{.Note}}" data-tip="{{.N}} sessions"></div></div><div class="n">{{pct .Pct}}</div></div>{{end}}</div>
</div>
<div class="grid g2" style="margin-top:16px">
 {{range .Trees}}<div class="card"><h3>{{.Title}}</h3><ul class="tree">{{range .Lines}}<li style="padding-left:{{mul .Indent 22}}px"><span class="e">{{.Edge}}</span>{{if .Intent}}<span class="in">{{.Intent}}</span>{{end}}<span>{{.Text}}</span></li>{{end}}</ul></div>{{end}}
</div>

<h2>3 · Top pathways</h2>
<p class="sub">Each session as the sequence of kinds of work you asked for (repeats merged). These sequences recur across sessions; the longest common version of each is shown.</p>
<div class="card">
 {{range .Paths}}<div class="pathrow"><div class="path">{{$n := len .Steps}}{{range $i, $s := .Steps}}<span class="chip">{{$s}}</span>{{if not (last $i $n)}}<span class="arrow">→</span>{{end}}{{end}}<span class="cnt">{{.Sessions}} sessions</span></div>{{if .Example}}<div class="ex">e.g. "{{.Example}}"</div>{{end}}</div>{{end}}
</div>
<div class="card" style="margin-top:16px;overflow-x:auto"><h3>What usually comes next</h3><p class="small" style="margin-top:0">Row: what you just asked for. Column: what you asked for next. Darker means more often. The diagonal is empty because repeats are merged.</p>
 <table class="hm"><tr><th></th>{{range .MatrixCols}}<th>{{.}}</th>{{end}}</tr>
 {{range .Matrix}}<tr>{{range $i, $c := .}}{{if eq $i 0}}<th class="r">{{$c.Label}}</th>{{else}}<td style="background:{{$c.Shade}};color:{{$c.Ink}}" data-tip="{{$c.Tip}}">{{if ge $c.Pct 5.0}}{{pct $c.Pct}}{{end}}</td>{{end}}{{end}}</tr>{{end}}
 </table></div>

<h2>4 · Key whys, in three layers</h2>
<p class="sub">Each why is a hypothesis with evidence: the sentences where you gave a reason (<b>stated</b>), or your choices (<b>revealed</b>). The line shows how a hypothesis gathered support month by month. A product-level why that shows up across many repos is flagged as a candidate for your own habit (L3).</p>
<div class="grid g3">
 <div class="card layer"><h3>L3 · You: how you work everywhere</h3>
 {{range .L3}}<div class="why"><div class="t">{{.Title}}</div><div class="meta"><span>{{printf "%.0f" .Sessions}} sessions</span><span>{{.Scope}}</span><span>{{.First}} → {{.Last}}</span>{{.Spark}}</div>{{range .Quotes}}<p class="q">"{{.Text}}"</p>{{end}}</div>{{end}}
 </div>
 <div class="card layer l2"><h3>L2 · Product and operations</h3>
 {{range .L2}}<div class="why"><div class="t">{{.Title}}</div><div class="meta"><span>{{printf "%.0f" .Sessions}} sessions</span>{{if .Promote}}<span class="tag up">{{.Scope}}</span>{{else}}<span>{{.Scope}}</span>{{end}}{{.Spark}}</div>{{range .Quotes}}<p class="q">"{{.Text}}"</p>{{end}}</div>{{end}}
 </div>
 <div class="card layer l1"><h3>L1 · Module decisions, by repo</h3>
 {{range .L1}}<div class="why"><div class="t">{{.Title}}</div><div class="meta"><span>{{printf "%.0f" .Sessions}} sessions</span><span>{{.First}} → {{.Last}}</span>{{.Spark}}</div>{{range .Quotes}}<p class="q">"{{.Text}}"</p>{{end}}</div>{{end}}
 </div>
</div>

<h3 style="margin-top:28px">Revealed: hypotheses tested against your choices</h3>
<p class="sub">Each predicts your next decision. Every matching decision adds support and every miss counts against it, replayed in time order. The line shows confidence by month (dashed = 50%).</p>
<div class="card">
 {{range $i, $r := .Revealed}}{{if eq $i 8}}<details><summary>{{len $.Revealed}} in all: show the weaker ones</summary>{{end}}{{with $r}}<div class="why"><div class="t">{{.Title}}</div><div class="meta"><span class="conf"><i style="width:{{.ConfPct}}%"></i></span><span>{{.ConfPct}}% of {{printf "%.0f" .Sessions}} decisions fit</span><span class="tag">{{.Status}}</span><span>{{.Scope}}</span>{{.Spark}}</div></div>{{end}}{{end}}{{if gt (len .Revealed) 8}}</details>{{end}}
</div>
<div class="callout"><b>Does any of this predict you?</b> On the latest 30% of decisions ({{.TestN}}), guessing the most common answer is right {{printf "%.0f" .BaseAcc}}% of the time. A table learned from earlier decisions (offer kind × what you were doing) is right {{printf "%.0f" .ModelAcc}}% of the time.{{if gt .ModelAcc .BaseAcc}} What you were doing helps a little.{{else}} So the coarse labels do <b>not</b> predict you better than guessing.{{end}} Whether you take an offer depends on what it says and on your goal at that moment, not on its category. The next version should test the stated whys directly: does an offer that breaks one of them (unverified claim, extra scope, jargon) get passed over more often?</div>

{{with .Engine}}{{if .Ran}}
<h2>5 · The why engine: do your whys predict you?</h2>
<p class="sub">The engine replays your {{.Decisions}} answered offers in time order. At each one it uses only what came before: the whys you had stated in 3+ sessions, plus each why's track record. It predicts, sees what you did, and updates. A broad why that predicts well only in one situation grows a narrower child why. A why that keeps missing is retired.</p>
<h3>Test 1 · Will you take the offer?</h3>
<div class="card" style="overflow-x:auto">
<table class="data" style="width:100%"><tr><th>Predictor</th><th>How it decides</th><th>Right</th><th>on takes</th><th>on passes</th><th>1st qtr</th><th>2nd</th><th>3rd</th><th>4th</th></tr>
{{range .Models}}<tr><td><b>{{.Name}}</b></td><td style="text-align:left">{{.Desc}}</td><td><b>{{printf "%.1f" .Acc}}%</b></td><td>{{printf "%.0f" .Takes}}%</td><td>{{printf "%.0f" .Passes}}%</td><td>{{printf "%.0f" (index .Q 0)}}%</td><td>{{printf "%.0f" (index .Q 1)}}%</td><td>{{printf "%.0f" (index .Q 2)}}%</td><td>{{printf "%.0f" (index .Q 3)}}%</td></tr>{{end}}
</table>
<p class="small">Quarters are your decisions in time order. Coin-flip territory throughout: no predictor gets far past 54%, and adding the whys doesn't move it. Jev with no whys says "take" almost every time. Given the whys, it predicts more passes, but not more correctly.</p></div>
<div class="callout"><b>Reading:</b> your whys don't decide <em>whether</em> you take an offer. That mostly turns on whether you understand it yet and what else is urgent (section 1). So the engine asks the whys a sharper question.</div>
<h3>Test 2 · Which principle will your reply insist on?</h3>
<p class="sub">Before seeing your reply, the engine names the known why the offer goes against, but only once that why has earned it (its past hits beat its base rate by half again). Jev then reads your actual reply. Of {{.Decisions}} replies, {{.Insisted}} insisted on one of the principles.</p>
<div class="grid g2">
<div class="card"><h3>Overall</h3>
<p>The engine named a why {{.EngineNamed}} times and was right {{.EngineHits}} times. By chance (each why's base rate) it would have been right about {{printf "%.0f" .EngineExpected}} times.</p>
<p class="small">Second half of your history: right {{printf "%.1f" .Half2Engine}}% when it named one ({{.Half2EngineN}} cases), against {{printf "%.1f" .Half2Base}}% for always naming your most common principle ({{.Half2BaseN}} cases).</p></div>
<div class="card"><h3>Per why: hits against chance</h3>
<table class="data" style="width:100%"><tr><th>Why the offer went against</th><th>Named</th><th>Hits</th><th>By chance</th><th>Lift</th></tr>
{{range .Lifts}}<tr><td>{{.Title}}</td><td>{{.Named}}</td><td>{{.Hits}}</td><td>{{printf "%.1f" .Expected}}</td><td>{{if gt .Lift 0.0}}<b>{{printf "%.1f" .Lift}}×</b>{{else if lt .Named 8}}too few{{else}}0×{{end}}</td></tr>{{end}}</table></div>
</div>
<h3 style="margin-top:22px">The why ledger at the end of the replay</h3>
<div class="card" style="overflow-x:auto"><p class="small" style="margin-top:0">"Pass when against" = how often you passed when an offer went against it. "Take when it fits" = how often you took an offer that served it. Children are a parent narrowed to one situation, grown when they predicted clearly better than the parent.</p>
<table class="data" style="width:100%"><tr><th>Why</th><th>Situation</th><th>Pass when against</th><th>Take when it fits</th><th>Used</th><th>Status</th></tr>
{{range .Ledger}}<tr><td>{{.Title}}</td><td>{{.Context}}</td><td>{{.Against}}</td><td>{{.Fit}}</td><td>{{.Used}}</td><td>{{.Status}}</td></tr>{{end}}</table>
<p class="small">{{.Grown}} narrower whys grown, {{.Retired}} retired.</p></div>
{{end}}{{end}}

<h2>How this was built</h2>
<div class="card small">
<p>Read-only from <code>selfship.db</code>; sessions split into steps by <code>pkg/skills</code>. Jev (choice calls, secrets redacted) labelled: your intent per message, the agent's closing offer, your response to it, the reason you passed, and which layer and theme each reason sentence belongs to. In total about 12k calls, cached by text hash. The candidate themes were drafted once from a sample of your reason sentences; in the full design a generative model proposes and revises them each pass, and Jev keeps assigning evidence. The goal tree uses rules: taking an offer goes deeper; otherwise steps are matched to open threads by shared files and words.</p>
<p><b>Known limits.</b> Labels were spot-checked, not measured; "Fix 1 and 2" counts as taking an offer even when the agent offered three. Cursor's "Implement the plan as specified" is boilerplate the editor inserts, and it counts as taking an offer. Stated whys have no contradicting evidence yet (they only count support). The step outcome before a decision uses the word lists, so most steps read neutral. The candidate themes were drafted after reading sentences from your whole history, so the engine's time-ordering applies to evidence, not to the theme names. All of this stays on this machine.</p>
<p><b>Next (TODO.md).</b> Update the themes from the data each pass. Build a better goal tree.</p>
</div>
</main></div>
<div id="tip"></div>
<script>
const tip=document.getElementById('tip');
document.addEventListener('pointermove',e=>{const t=e.target.closest('[data-tip]');if(!t){tip.style.display='none';return}
tip.textContent=t.dataset.tip;tip.style.display='block';tip.style.left=Math.min(e.clientX+12,innerWidth-330)+'px';tip.style.top=(e.clientY+14)+'px'});
</script>
</body></html>`
