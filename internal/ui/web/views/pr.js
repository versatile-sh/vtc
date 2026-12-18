import { html, raw, api, icon, min, delta, num, ago, runLink, commitLink, testLink, status } from '../app.js';

const CSS = raw('<link rel="stylesheet" href="css/prs.css">');
const TONE = { 'Newly failing': 'red', 'Outcome changed': 'amber', Fixed: 'lime', New: 'unit', Removed: 'muted' };

export async function render(route) {
  const branch = route.args[0];
  const d = await api('prs/' + branch.split('/').map(encodeURIComponent).join('/'));
  const m = d.metrics;
  const base = d.base;
  const diff = base ? m.wall_ms - m.base_median_ms : 0;
  const headline = base
    ? html`<span class="num">${d.branch}</span> finished ${min(Math.abs(diff))} ${diff <= 0 ? 'sooner' : 'later'} than ${d.default_branch} ${m.new_failures ? `with ${m.new_failures} new failure${m.new_failures === 1 ? '' : 's'}` : 'with no new failures'}`
    : html`<span class="num">${d.branch}</span> ran in ${min(m.wall_ms)}`;
  const tone = d.verdict === 'passed' ? 'lime' : 'red';
  const names = (label, list) => list.length ? html`<details><summary>${label} (${num(list.length)})</summary><ul class="names">${list.slice(0, 100).map(n => html`<li>${testLink(n)}</li>`)}${list.length > 100 ? html`<li class="muted">and ${num(list.length - 100)} more</li>` : ''}</ul></details>` : '';
  const metric = (l, v, sub, cls = '') => html`<div><p class="lbl">${l}</p><div class="big num ${cls}">${v}</div><div class="small muted">${sub}</div></div>`;
  const acc = d.accounting;
  const body = html`${CSS}
<header><div class="between"><div class="crumb"><a href="#/prs">Pull requests</a> &nbsp;/&nbsp; ${d.branch} · ${commitLink(d.run.commit)}</div><span class="inline ${tone}">${icon(d.verdict === 'passed' ? 'pass' : 'fail')}${d.verdict === 'passed' ? 'Passed' : 'Failed'}</span></div>
<h1>${headline}</h1>
<p class="muted">${d.subject ? html`${d.subject} · ` : ''}${runLink(d.run.n)} ${base ? html`compared with ${runLink(base.n)} on ${d.default_branch}` : `has no run on ${d.default_branch} to compare with`}</p></header>
<section class="card flush"><div class="metrics">
${metric('Wall time', min(m.wall_ms), base ? `${d.default_branch} median · ${min(m.base_median_ms)}` : 'No base run')}
${metric('Tests', num(m.tests), base ? `${d.default_branch} · ${num(m.base_tests)}` : '')}
${metric('Failures', num(m.failures), base ? `${m.new_failures} new · ${d.default_branch} ${num(m.base_failures)}` : '', m.new_failures || m.failures ? 'red' : 'lime')}
${metric('Retries', num(m.retries), base ? `${d.default_branch} · ${num(m.base_retries)}` : '')}</div></section>
${base ? html`<section class="card flush" id="proof"><div class="pad"><h2>ID accounting</h2><p class="small muted mt4">Test names on the branch run against the ${d.default_branch} run ${runLink(base.n)}.</p></div>
<table class="t"><thead><tr><th>Names on branch</th><th>Names on ${d.default_branch}</th><th>Added</th><th>Removed</th><th>Same</th></tr></thead>
<tbody><tr><td class="num">${num(m.tests)}</td><td class="num">${num(m.base_tests)}</td><td class="num ${acc.added.length ? 'unit' : ''}">${num(acc.added.length)}</td><td class="num ${acc.removed.length ? 'amber' : ''}">${num(acc.removed.length)}</td><td class="num">${num(acc.same)}</td></tr></tbody></table>
${acc.added.length || acc.removed.length ? html`<div class="pad stack">${names('Added', acc.added)}${names('Removed', acc.removed)}</div>` : ''}</section>` : ''}
<section class="card flush"><div class="pad"><h2>What changed</h2><p class="small muted mt4">Tests whose outcome differs from ${d.default_branch}, or that exist on one side only.</p></div>
${d.changes.length ? html`<table class="t"><thead><tr><th>Test</th><th>${d.default_branch}</th><th>Branch</th><th>Change</th></tr></thead><tbody>${d.changes.map(c => html`<tr><td>${testLink(c.name)}</td><td>${c.base ? html`${c.base} · ${min(c.base_ms)}` : html`<span class="muted">No such test</span>`}</td><td>${c.branch ? html`${c.branch} · ${min(c.ms)}` : html`<span class="muted">No such test</span>`}</td><td class="${TONE[c.change] || ''}">${c.change}</td></tr>`)}</tbody></table>${d.more_changes ? html`<p class="pad small muted">and ${num(d.more_changes)} more.</p>` : ''}` : html`<p class="pad body muted">No test differs from ${d.default_branch}.</p>`}</section>
<section class="card"><div class="between"><h2>Check preview</h2><span class="inline ${tone}">${icon(d.verdict === 'passed' ? 'pass' : 'fail')}${d.verdict === 'passed' ? 'Passed' : 'Failed'}</span></div>
<p class="small muted mt4">The verdict vtc would post on this branch. Nothing is posted from here.</p>
<pre class="mt" id="check-text">${d.check}</pre>
<div class="row mt"><button class="btn" type="button" data-copy="check-text">${icon('copy')}Copy check text</button></div></section>
<section class="card flush"><div class="pad"><h2>Runs on this branch</h2></div><table class="t"><thead><tr><th>Run</th><th>Status</th><th>Wall</th><th>Started</th></tr></thead><tbody>${d.runs.map(r => html`<tr><td>${runLink(r.n)}</td><td>${status(r.status)}</td><td class="num">${min(r.wall_ms)}</td><td class="muted">${ago(r.start)}</td></tr>`)}</tbody></table></section>`;
  return { title: d.branch, html: body };
}
