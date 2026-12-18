import { html, raw, api, post, icon, ago, num, runLink, testLink, promptCard, rememberPrompt, empty } from '../app.js';

const CSS = raw('<link rel="stylesheet" href="css/insights.css">');
const LABEL = { open: 'Open', fixed: 'Fixed', ignored: 'Ignored' };
let filter = 'all';

const pad = n => String(n).padStart(2, '0');

function statusLine(f) {
  if (f.handoff) {
    const to = f.handoff.branch ? html`<code>${f.handoff.branch}</code>` : 'an agent';
    return html`Handed off to ${to} · ${ago(f.handoff.at)}`;
  }
  if (f.state === 'ignored') return html`Ignored · review only`;
  return html`Seen in ${f.runs.length} ${f.runs.length === 1 ? 'run' : 'runs'} · ${f.runs.slice(-3).map(n => html`${runLink(n)} `)}`;
}

function evidence(f) {
  if (['flaky', 'test-failure', 'test-timeout'].includes(f.kind)) {
    const name = f.subject.split(', ')[0];
    return html`${testLink(name, 'Test history and failures')}`;
  }
  if (f.shard) return html`<a href="#/run/${f.last_run}/shard/${encodeURIComponent(f.shard)}">Inspect ${f.shard} in #${f.last_run}</a>`;
  return html`<a href="#/run/${f.last_run}">Evidence in #${f.last_run}</a>`;
}

function pick(f, selected) {
  const on = f.n === selected;
  return html`<a class="pick" id="finding-${f.n}" href="#/insights/${f.n}" data-state="${f.state}" ${on ? raw('aria-current="true"') : ''} ${filter !== 'all' && filter !== f.state && !on ? raw('hidden') : ''}>
<span class="between tiny muted"><span class="num">${pad(f.n)}</span><span>${LABEL[f.state]}</span></span>
<strong>${f.title}</strong>
<span class="small ${on ? 'lime' : 'muted'}">${f.impact}</span></a>`;
}

function actions(f, branch) {
  const ignored = f.state === 'ignored';
  return html`<div class="actions">
${ignored ? '' : html`<button class="btn compact" type="button" data-handoff-open aria-expanded="false" aria-controls="handoff-form">${icon('branch')}${f.handoff ? 'Hand off again' : 'Hand to agent'}</button>`}
<button class="btn compact" type="button" data-ignore="${ignored ? 'false' : 'true'}">${ignored ? 'Reopen' : 'Ignore'}</button>
<a class="btn compact" href="#/agent">Track handoff ${icon('arrow')}</a></div>
<form class="handoff-form" id="handoff-form" hidden>
<label class="lbl" for="handoff-branch">Branch the fix will live on</label>
<div class="row"><input id="handoff-branch" name="branch" value="${branch}" spellcheck="false" autocomplete="off" required><button class="btn pri compact" type="submit">Send handoff</button></div>
<p class="small muted">vtc records the handoff under .vtc/ui and watches this branch for runs. Copy the prompt to your agent too.</p>
<p class="small red" role="alert" data-error></p></form>`;
}

export async function render(route) {
  const n = route.args[0];
  const d = await api('insights' + (n ? `?n=${n}` : ''));
  if (!d.findings.length) {
    return { title: 'Insights', html: html`${CSS}<header><div class="crumb">Insights</div><h1>Prompts for your coding agent</h1></header>${empty('No findings yet', 'Findings appear when run records show a slow, failing or flaky test. Record runs with `vtc run`.')}` };
  }
  const f = d.findings.find(x => x.n === d.selected);
  rememberPrompt(d.prompt);
  const c = d.counts;
  const foot = html`${evidence(f)}${actions(f, d.suggested_branch)}`;
  const head = html`<span class="between"><span class="inline"><span class="num lime">${pad(f.n)}</span><span class="muted">${f.kind}</span></span><span>${statusLine(f)}</span></span>`;
  const page = html`${CSS}
<header><div class="between"><div class="crumb">Insights &nbsp;/&nbsp; Last ${d.window_days} days</div><a class="inline body" href="#/agent">Agent queue ${icon('arrow')}</a></div>
<h1>Prompts for your coding agent</h1><p class="muted">Review a finding, then copy its prompt or hand it to an agent.</p></header>
<div class="workspace"><aside class="stack"><div class="card flush">
<div class="between list-head"><h2>Findings</h2><select id="state" aria-label="Filter findings">${[['all', 'All states', c.all], ['open', 'Open', c.open], ['fixed', 'Fixed', c.fixed], ['ignored', 'Ignored', c.ignored]].map(([v, l, k]) => html`<option value="${v}" ${v === filter ? raw('selected') : ''}>${l} (${num(k)})</option>`)}</select></div>
${d.findings.map(x => pick(x, d.selected))}</div>
<p class="small muted">${c.open} open · ${c.fixed} fixed · ${c.ignored} ignored</p></aside>
<div aria-live="polite">${promptCard(d.prompt, { head, foot })}</div></div>`;
  return { title: 'Insights', html: page, mount: root => mount(root, f) };
}

function refresh() { dispatchEvent(new HashChangeEvent('hashchange')); }

function mount(root, f) {
  const select = root.querySelector('#state');
  select.addEventListener('change', () => {
    filter = select.value;
    root.querySelectorAll('.pick').forEach(p => { p.hidden = filter !== 'all' && p.dataset.state !== filter && p.getAttribute('aria-current') !== 'true'; });
  });
  const form = root.querySelector('#handoff-form');
  const open = root.querySelector('[data-handoff-open]');
  open?.addEventListener('click', () => {
    form.hidden = !form.hidden;
    open.setAttribute('aria-expanded', String(!form.hidden));
    if (!form.hidden) form.elements.branch.select();
  });
  form.addEventListener('submit', async e => {
    e.preventDefault();
    try {
      await post(`insights/${f.n}/handoff`, { branch: form.elements.branch.value.trim() });
      refresh();
    } catch (err) { form.querySelector('[data-error]').textContent = err.message; }
  });
  root.querySelector('[data-ignore]').addEventListener('click', async e => {
    await post(`insights/${f.n}/ignore`, { ignored: e.currentTarget.dataset.ignore === 'true' });
    refresh();
  });
}
