import { html, raw, api, icon } from '../app.js';

const CSS = raw('<link rel="stylesheet" href="css/setup.css">');
const MARK = { ok: ['pass', 'lime'], warn: ['retry', 'amber'], fail: ['fail', 'red'] };

const command = text => html`<div class="box between cmd"><code>${text}</code><button class="btn compact" type="button" data-copy-text="${text}" aria-label="Copy ${text}">${icon('copy')}Copy</button></div>`;

export async function render() {
  const d = await api('setup');
  const port = location.port || '80';
  const gates = d.gates.length ? d.gates.map(g => `vtc run --gate ${g}`) : ['vtc run'];
  const agent = ['vtc insight', 'vtc insight 1 --prompt', 'vtc runs --json', 'vtc flaky --json', `curl http://127.0.0.1:${port}/api/insights`];
  const page = html`${CSS}
<header><div class="between"><div class="crumb">Settings &nbsp;/&nbsp; ${d.project.name}</div><a class="inline body" href="#/agent">Agent queue ${icon('arrow')}</a></div>
<h1>Set up local runs</h1><p class="muted">vtc ui reads the run records in <code>${d.runs_dir}</code>. Nothing is uploaded: every number here comes from your own machine.</p></header>
<section class="card flush"><div class="pad"><h2>Checks</h2></div><ul class="checks">${d.checks.map(c => html`<li class="${MARK[c.state][1]}"><span class="inline">${icon(MARK[c.state][0])}<strong>${c.label}</strong></span><span class="body ink">${c.text}</span></li>`)}</ul></section>
<div class="grid">
<section class="card stack"><h2>Record runs</h2><p class="small muted">Each command writes one run record. Run them from a branch so pull requests and handoffs find the runs.</p>${gates.map(command)}</section>
<section class="card stack"><h2>CI shards</h2><p class="small muted">Keep <code>.vtc/runs</code> and the shard folders as CI artifacts. <code>vtc test --shard i</code> writes one record per shard; download the artifacts into the project and vtc ui groups them into one run.</p>${command('vtc test --shard 0')}</section></div>
<section class="card stack" id="agent-access"><h2>Agent access</h2><p class="small muted">Your coding agent reads the same findings and prompts from the command line or from this server. It needs no token: both are local.</p>${agent.map(command)}</section>
<section class="card stack"><h2>What stays local</h2><div class="grid three body"><div><h3>Run records</h3><p class="muted">Outcomes, times, CPU, memory, cache and flaky labels in <code>${d.runs_dir}</code>. Never a command or an environment value.</p></div>
<div><h3>Ledgers</h3><p class="muted">Finding numbers, ignored findings and handoffs live in <code>${d.state_dir}</code>.</p></div>
<div><h3>The server</h3><p class="muted">vtc ui answers loopback addresses only and sends nothing to a network.</p></div></div></section>`;
  return { title: 'Settings', html: page };
}
