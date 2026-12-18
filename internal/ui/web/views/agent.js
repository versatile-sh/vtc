import { html, raw, api, icon, ago, num, runLink, empty } from '../app.js';

const CSS = raw('<link rel="stylesheet" href="css/agent.css">');
const STATES = {
  sent: ['Sent', 'arrow', 'neutral'],
  checking: ['Checking', 'clock', 'neutral'],
  merged: ['Merged', 'branch', 'neutral'],
  confirmed: ['Confirmed', 'pass', 'lime'],
  failed: ['Failed', 'fail', 'red'],
};
const STEPS = [
  ['Prompt copied', 'vtc writes a prompt from the evidence in your runs.'],
  ['Branch', 'Hand it to an agent and name the branch.'],
  ['Check run', 'Run vtc on that branch; its run is the check.'],
  ['Merged', 'The branch head lands on the default branch.'],
  ['5 runs on main', 'vtc confirms the result on five later runs.'],
];
let filter = 'all';

function progress(row, needed) {
  const done = row.confirming.length;
  return html`<span class="progress" aria-hidden="true">${Array.from({ length: needed }, (_, i) => html`<i class="${i < done ? 'done' : ''}"></i>`)}</span>
<span class="num tiny"> ${done} / ${needed}</span>
${done ? html`<div class="tiny mt4">${row.confirming.map(n => html`${runLink(n)}&nbsp; `)}</div>` : ''}`;
}

function rowHtml(r, d) {
  const [label, ic, tone] = STATES[r.state];
  return html`<tr id="task-${r.finding}" data-state="${r.state}"${filter !== 'all' && filter !== r.state ? raw(' hidden') : ''}>
<td><span class="inline ${tone}">${icon(ic)}${label}</span></td>
<td><span class="inline"><span class="num tiny muted">${String(r.finding).padStart(2, '0')}</span><a href="#/insights/${r.finding}">${r.title}</a></span><p class="muted small">${r.note}</p></td>
<td>${r.branch ? html`<a class="num" href="#/pr/${r.branch.split('/').map(encodeURIComponent).join('/')}">${r.branch}</a>` : html`<span class="muted">—</span>`}</td>
<td>${r.check_run ? html`${runLink(r.check_run)} <span class="${r.check === 'passed' ? 'lime' : 'red'}">${r.check}</span>` : html`<span class="muted">—</span>`}</td>
<td>${r.merged && r.state !== 'failed' ? progress(r, d.needed) : html`<span class="muted">${r.state === 'failed' ? 'Blocked by the branch run' : r.merged ? '—' : 'Awaiting merge'}</span>`}</td></tr>`;
}

export async function render() {
  const d = await api('agent');
  const filters = [['all', 'All'], ['sent', 'Sent'], ['checking', 'Checking'], ['merged', 'Merged'], ['confirmed', 'Confirmed'], ['failed', 'Failed']];
  const steps = html`<section class="card steps" aria-label="How a handoff runs">${STEPS.map(([h, p], i) => html`<div><h3><span class="num">0${i + 1}</span>${h}</h3><p class="small mt4">${p}</p></div>`)}</section>`;
  if (!d.handoffs.length) {
    return { title: 'Agent', html: html`${CSS}<header><div class="crumb">Agent</div><h1>Agent handoff</h1></header>${steps}
${empty('No handoffs yet', 'Open a finding on Insights, choose `Hand to agent` and name the branch. The queue then follows that branch to a merge on the default branch.')}` };
  }
  const queue = html`<section class="card flush"><div class="filters" role="group" aria-label="Filter by handoff state">${filters.map(([k, l]) => html`<button type="button" data-filter="${k}" aria-pressed="${k === filter}">${l}<span class="num">${num(d.counts[k])}</span></button>`)}</div>
<table class="t handoffs"><thead><tr><th>State</th><th>Insight</th><th>Branch</th><th>Check run</th><th>Confirmation on ${d.default_branch}</th></tr></thead>
<tbody>${d.handoffs.map(r => rowHtml(r, d))}</tbody></table></section>
<p class="muted small">If a branch run fails, fix it on the same branch and run vtc again. Copying a prompt leaves its state unchanged. Merge is read from git: a branch squashed into ${d.default_branch} shows as not merged.</p>`;
  return { title: 'Agent', html: html`${CSS}<header><div class="crumb">Agent</div><h1>Agent handoff</h1></header>${steps}${queue}`, mount };
}

function mount(root) {
  root.querySelectorAll('[data-filter]').forEach(b => b.addEventListener('click', () => {
    filter = b.dataset.filter;
    root.querySelectorAll('[data-filter]').forEach(x => x.setAttribute('aria-pressed', String(x === b)));
    root.querySelectorAll('tbody tr').forEach(tr => { tr.hidden = filter !== 'all' && tr.dataset.state !== filter; });
  }));
}
