import { html, raw, icon, api, min, day, when, num, runLink, commitLink, testLink, short, linkify, dialog, promptCard, rememberPrompt } from '../app.js';

const LABEL = { pass: 'passed', retried: 'recovered', fail: 'failed', absent: 'did not run' };
const TONE = { pass: 'lime', retried: 'amber', fail: 'red', absent: 'muted' };
const STATE = {
  failing: html`<span class="inline red">${icon('fail')}Failing</span>`,
  flaky: html`<span class="inline amber">${icon('flaky')}Flaky</span>`,
  passing: html`<span class="inline lime">${icon('pass')}Passing</span>`,
};
const SCALES = [100, 200, 500, 1000, 2000, 5000, 10000, 20000, 30000, 60000, 120000, 300000, 600000, 1800000, 3600000];
const scaleOf = ms => SCALES.find(s => s >= ms) || ms;
const commits = sha => sha ? sha.slice(0, 7) : '';

function picker(doc) {
  if (!doc.picks.length) {
    return html`<section class="card"><div class="stack"><h2>No tests recorded yet</h2><p class="body muted">Run the gate once and its tests appear here, slowest first.</p></div></section>`;
  }
  const rows = doc.picks.map(p => html`<tr><td><a class="num" href="#/test?name=${encodeURIComponent(p.name)}">${p.test}</a><div class="tiny muted num">${p.package}</div></td>
<td>${STATE[p.state]}</td><td class="num">${num(p.runs)}</td><td class="num ${p.failed ? 'red' : ''}">${num(p.failed)}</td><td class="num ${p.retried ? 'amber' : ''}">${num(p.retried)}</td><td class="num">${min(p.median_ms)}</td><td class="num muted">${day(p.last)}</td></tr>`);
  return html`<section class="card flush"><div class="pad"><h2>Tests</h2><p class="small muted mt4">Failing first, then flaky, then the slowest by median time. Select one for its history.</p></div>
<div class="scroll"><table class="t"><thead><tr><th>Test</th><th>State</th><th>Runs</th><th>Failed</th><th>Retried</th><th>Median</th><th>Last run</th></tr></thead><tbody>${rows}</tbody></table></div></section>`;
}

function metrics(doc) {
  const m = doc.metrics;
  const still = m.failed;
  return html`<section class="card flush"><div class="metrics">
<div><p class="lbl">Failed first try</p><p class="big num ${m.failed + m.recovered ? 'amber' : ''}">${m.failed + m.recovered} of ${m.runs}</p><p class="small muted">runs${m.cancelled_early ? html` · ${m.cancelled_early} cancelled early` : ''}</p></div>
<div><p class="lbl">After retry</p><p class="big num">${m.recovered} recovered</p><p class="small muted">${still} still failed</p></div>
<div><p class="lbl">Run time</p><p class="big num">${min(m.median_ms)}</p><p class="small muted">Median · last ${min(m.last_ms)} in ${runLink(m.last_run)}</p></div>
<div><p class="lbl">Retries</p><p class="big num">${num(m.retries)}</p><p class="small muted">reruns recorded in these runs</p></div>
</div></section>`;
}

function timeline(doc) {
  const marks = doc.timeline;
  const n = marks.length;
  const scale = scaleOf(Math.max(1, ...marks.map(m => m.ms)));
  const cells = marks.map(m => {
    const msg = `#${m.run} · ${LABEL[m.outcome]}${m.outcome === 'absent' ? '' : ` · ${min(m.ms)} total`}`;
    const glyph = m.outcome === 'retried' ? icon('retry') : m.outcome === 'fail' ? icon('x') : '';
    return html`<a class="cell ${TONE[m.outcome]}" href="#/run/${m.run}" aria-label="${msg}" data-msg="${msg}"><span class="outcome">${glyph}</span><span class="duration"><i style="height:${Math.min(100, m.ms / scale * 100).toFixed(1)}%"></i></span>${m.run === doc.marker ? raw('<span class="marker" aria-hidden="true"></span>') : ''}</a>`;
  });
  const at = marks.findIndex(m => m.run === doc.marker);
  const axis = [html`<span style="grid-column:1/3">#${marks[0].run}</span>`];
  if (at > 1 && at < n - 2) axis.push(html`<span class="change" style="grid-column:${at + 1}">#${doc.marker}</span>`);
  if (n > 2) axis.push(html`<span class="end" style="grid-column:${Math.max(1, n - 1)}/${n + 1}">#${marks[n - 1].run}</span>`);
  const before = marks[at];
  const first = marks.find(m => m.outcome === 'fail' || m.outcome === 'retried');
  const lastMark = marks[n - 1];
  const lastMsg = `#${lastMark.run} · ${LABEL[lastMark.outcome]}${lastMark.outcome === 'absent' ? '' : ` · ${min(lastMark.ms)} total`}`;
  return html`<section class="card"><div class="between"><div><h2>Last ${n} runs · all branches</h2><p class="small muted mt4">Bar height is the time of the test in that run. Select a run to open it.</p></div>
<div class="row small"><span class="lime"><span class="dot"></span> Passed</span><span class="amber"><span class="dot"></span> Recovered</span><span class="red"><span class="dot"></span> Failed</span><span class="muted"><span class="dot"></span> Did not run</span></div></div>
<div class="timeline"><div class="labels tiny muted" aria-hidden="true"><span>Result</span><span>${min(scale)}</span><span>${min(scale / 2)}</span><span>0</span></div>
<div class="strip" style="grid-template-columns:repeat(${n},minmax(0,1fr))">${cells}${axis}</div></div>
<div class="between small"><span>${before && first ? html`${runLink(before.run)} · ${day(before.start)} · ${commits(before.commit)} · passed` : ''}</span><span>${first ? html`${runLink(first.run)} · first ${LABEL[first.outcome] === 'failed' ? 'failure' : 'retry'}, ${day(first.start)}` : 'No failure or retry in these runs'}</span><span id="readout" class="num tiny muted" aria-live="polite">${lastMsg}</span></div></section>`;
}

function signatures(doc) {
  if (!doc.signatures.length) return '';
  const rows = doc.signatures.map(s => html`<tr><td><code>${s.signature}</code></td><td class="num">${s.count}</td><td class="nowrap">${day(s.first)}${s.branch ? html` · ${s.branch}` : ''}</td>
<td>${s.runs.map(n => html`<a class="num" href="#" data-open="fail-${n}">#${n}</a> `)}</td></tr>`);
  const cpus = doc.host_cpus.length ? `Failed runs used ${doc.host_cpus.join(', ')} ${doc.host_cpus.length === 1 && doc.host_cpus[0] === 1 ? 'CPU' : 'CPUs'}. ` : '';
  return html`<section class="card flush"><div class="pad"><h2>Failures by first error line</h2><p class="small muted mt4">${doc.failures.length} failed ${doc.failures.length === 1 ? 'run' : 'runs'} read · numbers and times in a line are shown as <code>&lt;N&gt;</code></p></div>
<div class="scroll"><table class="t"><thead><tr><th>Signature</th><th>Runs</th><th>First seen</th><th>Affected runs</th></tr></thead><tbody>${rows}</tbody></table></div>
<p class="pad small muted">${cpus}Excerpts come from the saved go test output of each run, the newest 30 failures at most.</p></section>`;
}

function failureDialog(doc, f) {
  const lines = f.excerpt.length ? f.excerpt.join('\n') : 'No output was kept for this failure.';
  return dialog(`fail-${f.run}`, html`Run #${f.run} · ${f.commit} · ${f.step}`, doc.test, html`<div class="box"><div class="between small"><span class="inline red">${icon('fail')}Failed${f.timeout ? ' · timed out' : ''}</span><span class="muted">${day(f.start)}${f.branch ? ' · ' + f.branch : ''}</span></div>
<pre class="mt">${lines}</pre></div>
<p class="mt small">Reproduce at ${commitLink(f.commit)} · ${doc.package}</p><pre id="cmd-fail-${f.run}">${doc.reproduce}</pre>
<div class="row mt"><button class="btn" type="button" data-copy="cmd-fail-${f.run}">${icon('copy')}Copy command</button><a class="btn" href="#/run/${f.run}">View run #${f.run}</a></div>`);
}

function header(doc) {
  const first = doc.first_failure;
  return html`<header><div class="between"><div class="crumb"><a href="#/test">Tests</a> &nbsp;/&nbsp; ${doc.package} · ${doc.language}</div>${STATE[doc.state]}</div>
<h1>${doc.test}</h1>
<p class="muted">${first ? html`First observed failure or retry ${day(first.start)} in ${runLink(first.run)}` : html`No failure or retry in ${doc.metrics.runs} ${doc.metrics.runs === 1 ? 'run' : 'runs'}`}</p></header>`;
}

export async function render(route) {
  const name = route.query.get('name') || '';
  const doc = await api('test' + (name ? '?name=' + encodeURIComponent(name) : ''));
  if (!name) {
    return { title: 'Tests', html: html`<link rel="stylesheet" href="css/test.css"><header><div class="crumb">Tests</div><h1>Test history</h1><p class="muted">Every test seen in the saved runs.</p></header>${picker(doc)}` };
  }
  let prompt = '';
  if (doc.prompt) {
    rememberPrompt(doc.prompt);
    const latest = doc.failures[0];
    prompt = promptCard(doc.prompt, {
      head: html`<div class="between"><span class="legend">${icon('branch')}Prompt for your coding agent</span><a class="inline" href="#/insights/${doc.prompt.finding}">Finding ${doc.prompt.finding}</a></div>`,
      foot: latest ? html`<a href="#" data-open="fail-${latest.run}">Inspect latest failure · #${latest.run}</a><a href="#/run/${doc.metrics.last_run}">Open latest run</a>` : '',
    });
  }
  return {
    title: doc.test,
    html: html`<link rel="stylesheet" href="css/test.css">${header(doc)}${prompt}${metrics(doc)}${timeline(doc)}${signatures(doc)}${doc.failures.map(f => failureDialog(doc, f))}`,
    mount(root) {
      const readout = root.querySelector('#readout');
      if (!readout) return;
      const show = e => { const c = e.target.closest?.('.cell'); if (c) readout.textContent = c.dataset.msg; };
      root.querySelector('.strip')?.addEventListener('mouseover', show);
      root.querySelector('.strip')?.addEventListener('focusin', show);
    },
  };
}
