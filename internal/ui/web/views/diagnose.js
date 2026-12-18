import { html, raw, api, icon, min, day, runLink, commitLink, testLink, status, promptCard, rememberPrompt } from '../app.js';

const stamp = '<link rel="stylesheet" href="css/diagnose.css">';

function bars(l) {
  const top = Math.max(1, ...l.bars.map(b => b.wall_ms));
  const last = l.bars.length - 1;
  return html`<div class="bars" role="img" aria-label="Wall time of each shard, from 0 to ${min(top)}">${l.bars.map(b => html`<i class="${b.whole ? 'solid' : ''}${b.current ? ' here' : ''}" style="height:${((b.wall_ms / top) * 100).toFixed(1)}%" title="${b.step} · ${min(b.wall_ms)}"></i>`)}</div>
<div class="scale num"><span>0</span><span>Shard</span><span>${min(top)}</span></div>
<p class="bar-note mt4">${last >= 0 ? 'Violet bars are shards that hold one unit. The outlined bar is this shard.' : ''}</p>`;
}

function why(d) {
  const l = d.limit;
  const u = d.unit;
  const sub = l.cannot_move
    ? `${min(l.work_ms)} of shard work divided evenly over ${l.shards} ${l.shards === 1 ? 'shard' : 'shards'} would take ${min(l.mean_ms)}. ${u.test || u.name} needs ${min(u.ms)} on its own.`
    : `${min(l.work_ms)} of shard work divided evenly over ${l.shards} ${l.shards === 1 ? 'shard' : 'shards'} takes ${min(l.mean_ms)}. This unit needs ${min(u.ms)}, less than an even share.`;
  const next = l.next_unit ? html`${testLink(l.next_unit)} becomes the next limit at ${min(l.next_ms)}.` : 'No other unit was recorded.';
  return html`<section class="card" aria-labelledby="why-h"><div class="between"><div><h2 id="why-h">Why moving work cannot help</h2><p class="small muted mt4">${sub}</p></div><span class="inline muted">${icon('timer')}${l.shards} ${l.shards === 1 ? 'step' : 'shards'}</span></div>
<div class="grid three figures mt2">
<div><p class="lbl">Lower bound</p><p class="num big">${min(l.bound_ms)}</p><p class="body">The larger of the longest unit (${min(l.longest_ms)}) and the even share (${min(l.mean_ms)}).</p></div>
<div><p class="lbl">Estimate after splitting ${u.test || u.name}</p><p class="num big">${min(l.split_ms)}</p><p class="body">${next} This is an estimate, not a measured run.</p></div>
<div><p class="lbl">Even share</p><p class="num big">${min(l.mean_ms)}</p><p class="body">${min(l.work_ms)} of shard work over ${l.shards} ${l.shards === 1 ? 'shard' : 'shards'}.</p></div></div>
${bars(l)}
<p class="small muted divide">The lower bound is max(longest unit, shard work / shards). The estimate is max(next longest unit, shard work / shards); it does not simulate the planner.</p></section>`;
}

function whole(d) {
  const { whole: w, unit: u, shard: sh } = d;
  let subtests;
  if (!w.is_test) subtests = html`<span class="muted">Not a single test</span>`;
  else if (!w.known) subtests = html`<span class="muted">Not in the step stream</span>`;
  else if (w.subtests === 0) subtests = html`<span class="amber">0 subtests</span>`;
  else subtests = `${w.subtests} subtests`;
  const verdict = !w.is_test ? 'The limiting unit is a package, so there is no single test to keep whole.'
    : !w.known ? 'The step stream does not hold this test, so its subtests are unknown.'
    : w.subtests === 0 ? 'The test has no subtests, so vtc cannot split it. Make each case a subtest and vtc can place them on different shards.'
    : `The test has ${w.subtests} subtests. vtc can place them on different shards once they are listed separately.`;
  return html`<section class="card flush" aria-labelledby="whole-h"><div class="pad between"><h2 id="whole-h">Why vtc keeps the test whole</h2></div>
<table class="t"><thead><tr><th>Measurement</th><th>Run #${d.run.n}</th></tr></thead><tbody>
<tr><td>Limiting unit</td><td><code>${u.name || '–'}</code></td></tr>
<tr><td>Subtests</td><td class="num">${subtests}</td></tr>
<tr><td>Unit time</td><td class="num">${min(u.ms)}</td></tr>
<tr><td>Shard wall time</td><td class="num">${min(sh.wall_ms)}</td></tr>
<tr><td>Plan for this shard</td><td class="num">${sh.estimate_ms ? min(sh.estimate_ms) : '–'}</td></tr></tbody></table>
<p class="body pad">${verdict}</p></section>`;
}

function confirm(d) {
  const c = d.confirm;
  if (!c) return '';
  const def = d.default_branch || 'the default branch';
  const recent = c.runs.map(n => runLink(n));
  return html`<section class="card" aria-labelledby="await-h"><div class="between"><h2 id="await-h">Awaiting confirmation on ${def}</h2><span class="inline">${icon('clock')}${c.faster} of ${c.of} runs below baseline</span></div>
<p class="body mt">Handed off ${day(c.at)}${c.branch ? ` on ${c.branch}` : ''} with a baseline of ${min(c.baseline_ms)}. vtc counts the runs on ${def} after the handoff whose wall time is below the baseline: ${c.faster} of ${c.of} so far${c.seen < c.of ? `, ${c.seen} seen` : ''}.</p>
<div class="row mt">${c.runs.length ? html`<span class="small muted">Runs counted</span>${recent.map(r => r)}` : html`<span class="small muted">No run on ${def} since the handoff.</span>`}<a href="#/runs">View recent runs</a></div></section>`;
}

function promptPart(d) {
  const p = d.prompt;
  if (!p) {
    return html`<section class="card" aria-labelledby="np-h"><h2 id="np-h">No finding covers this unit yet</h2><p class="body muted mt">Findings read the ${d.default_branch || 'default branch'} runs of the last 30 days. When one names ${d.unit.test || d.unit.name || 'this unit'}, its prompt shows here.</p></section>`;
  }
  rememberPrompt(p);
  const f = d.finding;
  const head = html`<div class="between"><span class="legend">${icon('branch')}Prompt for your coding agent</span><span class="num muted">${min(d.unit.ms)} unit · ${min(d.shard.wall_ms)} shard</span></div>`;
  const foot = html`<span>Finding ${String(f.n).padStart(2, '0')} · ${f.state}</span><a href="#/insights/${f.n}">Open in insights</a>`;
  return promptCard(p, { head, foot });
}

export async function render(route) {
  const [ref, step] = route.args;
  const d = await api(`diagnose/${encodeURIComponent(ref)}/${encodeURIComponent(step)}`);
  const { run, shard: sh, unit: u } = d;
  const sub = u.name ? html`<code>${u.test || u.name}</code> · ${u.package.split('/').pop()} · ${min(u.ms)} on ${sh.step}` : html`No unit stood out on ${sh.step}.`;
  const body = html`${raw(stamp)}<header><div class="between"><div class="crumb"><a href="#/runs">Runs</a> / ${runLink(run.n)} · ${run.branch || 'local'} · ${commitLink(run.commit)} · ${sh.step}</div><span>${status(sh.status)}</span></div>
<h1>${d.title}</h1><p class="muted">${sub}</p></header>
${promptPart(d)}${u.name ? why(d) : ''}${u.name ? whole(d) : ''}${confirm(d)}`;
  return { title: d.title, html: body };
}
