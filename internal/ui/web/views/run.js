import { html, raw, api, icon, min, delta, when, clock, ago, num, runLink, commitLink, testLink, status, linkify, dialog, promptCard, rememberPrompt } from '../app.js';

const stamp = '<link rel="stylesheet" href="css/run.css">';
const MAX_CARDS = 6;

const stepLink = (n, step, text) => html`<a href="#/run/${n}/shard/${encodeURIComponent(step)}">${text ?? step}</a>`;
const time = t => clock(t).replace(' UTC', '');
const leafLabel = f => {
  const [leaf] = f.leaves;
  const more = f.leaves.length > 1 ? ` +${f.leaves.length - 1}` : '';
  return leaf ? `${leaf.name} · ${min(leaf.elapsed_ms)}${more}` : `${f.test} · ${min(f.elapsed_ms)}`;
};

function failureCard(f, i, run) {
  const head = html`<div class="between"><span class="inline red">${icon('fail')}${f.timeout ? 'Timed out · ' : ''}${leafLabel(f)}</span><a class="small" href="#/run/${run.n}?open=fx-${i}" data-open="fx-${i}">Failure excerpt</a></div>`;
  const same = f.runs.length > 1 ? html`<a href="#/run/${run.n}?open=same-${i}" data-open="same-${i}">Same error in ${f.runs.length} runs</a>` : html`<span class="muted">First seen in this run</span>`;
  const foot = html`${same}${stepLink(run.n, f.step, `Diagnose ${f.step}`)}`;
  if (f.prompt) {
    rememberPrompt(f.prompt);
    return promptCard(f.prompt, { head, foot });
  }
  return html`<article class="card paper" aria-label="Failure ${f.test}">
<div class="headnote">${head}</div>
<div class="prompt"><section><h3>No prompt yet</h3><p>${f.test} has no finding. Findings read the runs of the default branch from the last 30 days.</p><p class="muted small">Reproduce it with <code>${f.command}</code>.</p></section></div>
<div class="paperfoot">${foot}</div></article>`;
}

function failureDialog(f, i, run) {
  const out = f.excerpt.length ? f.excerpt.join('\n') : 'No output was kept for this failure.';
  const leaves = f.leaves.length ? html`<ul class="leaves body">${f.leaves.map(l => html`<li><span class="red">${l.name}</span> · ${min(l.elapsed_ms)}${l.timeout ? ' · timed out' : ''}</li>`)}</ul>` : '';
  const same = f.runs.length > 1 ? html`<a href="#/run/${run.n}?open=same-${i}" data-open="same-${i}">Group across ${f.runs.length} runs</a>` : '';
  return dialog(`fx-${i}`, `Run #${run.n} · ${f.step} · ${f.timeout ? 'timed out' : 'failed'} · ${min(f.elapsed_ms)}`, f.test,
    html`<div class="stack">${leaves}<pre>${out}</pre><p class="muted small">Reproduce from the repository root at <code>${run.commit}</code></p><pre id="cmd-${i}">${f.command}</pre>
<div class="row"><button class="btn" type="button" data-copy="cmd-${i}">${icon('copy')}Copy command</button>${same}<a href="#/run/${run.n}" data-log="${f.step}">Shard log</a></div></div>`);
}

function sameDialog(f, i) {
  const runs = f.runs.map(n => runLink(n));
  return dialog(`same-${i}`, `${f.test} · last 30 days`, `Failed in ${f.runs.length} runs`,
    html`<div class="stack"><p class="body">${f.test} failed in ${runs.map((r, k) => html`${k ? ', ' : ''}${r}`)}.</p><p class="muted small">Findings group a failure by its test name, from the default branch runs of the last 30 days.</p></div>`);
}

function compareDialog(cur, prev) {
  const rows = [
    ['Commit', b => commitLink(b.commit)],
    ['Wall time', b => min(b.wall_ms)],
    ['Plan', b => (b.plan_ms ? min(b.plan_ms) : '–')],
    ['Failed tests', b => b.failed],
    ['Timeouts', b => b.timeouts],
    ['Recovered', b => b.recovered],
    ['Final result', b => status(b.status)],
  ];
  const note = cur.wall_ms !== prev.wall_ms ? `Wall time moved ${delta(cur.wall_ms - prev.wall_ms)} since #${prev.n}.` : `Wall time matches #${prev.n}.`;
  return dialog('compare', `${cur.branch || 'local'} · ${cur.shards} ${cur.shards === 1 ? 'step' : 'shards'}`, `Run #${cur.n} against #${prev.n}`,
    html`<table class="t"><thead><tr><th>Measure</th><th>Run #${cur.n}</th><th>Run #${prev.n}</th></tr></thead><tbody>
${rows.map(([label, fn]) => html`<tr><td>${label}</td><td class="num">${fn(cur)}</td><td class="num">${fn(prev)}</td></tr>`)}</tbody></table><p class="body muted mt">${note}</p>`);
}

function recoveredStrip(r) {
  return html`<div class="recovered"><span class="inline amber">${icon('retry')}Recovered</span>${testLink(r.name)}<span class="muted">${r.step ? r.step + ' · ' : ''}passed on attempt ${r.attempts}</span>${r.finding ? html`<a href="#/insights/${r.finding}">Flaky prompt ${icon('arrow')}</a>` : ''}</div>`;
}

function metrics(d) {
  const m = d.metrics;
  const over = m.plan_ms ? `${delta(m.wall_ms - m.plan_ms)} vs ${min(m.plan_ms)} plan` : 'No plan estimate';
  const work = m.estimate_ms ? `${m.shards} ${m.shards === 1 ? 'step' : 'shards'} · ${min(m.estimate_ms)} planned` : `${m.shards} ${m.shards === 1 ? 'step' : 'shards'}`;
  const tests = m.failed ? `${m.failed} failed · ${num(m.packages)} packages` : `${num(m.packages)} packages · none failed`;
  const attempts = m.retries ? `${m.retries} ${m.retries === 1 ? 'retry kept' : 'retries kept'} the original test` : 'No retries';
  return html`<section class="card flush" aria-label="Metrics"><div class="metrics">
<div><p class="lbl">Wall time</p><p class="num big">${min(m.wall_ms)}</p><p class="small muted">${over}</p></div>
<div><p class="lbl">Shard work</p><p class="num big">${min(m.work_ms)}</p><p class="small muted">${work}</p></div>
<div><p class="lbl">Tests</p><p class="num big">${num(m.tests)}</p><p class="small muted">${tests}</p></div>
<div><p class="lbl">Attempts</p><p class="num big">${num(m.attempts)}</p><p class="small muted">${attempts}</p></div></div></section>`;
}

function outcome(sh) {
  const parts = [];
  if (sh.failed.length) parts.push(html`<span class="red">${sh.failed.length} failed</span>`);
  else if (sh.status === 'failed') parts.push(html`<span class="red">Failed</span>`);
  if (sh.retried.length) parts.push(html`<span class="inline amber">${icon('retry')}${sh.retried.length} retried</span>`);
  if (sh.whole && !parts.length) parts.push(html`<span class="unit">One unit sets it</span>`);
  return parts.length ? parts : html`<span class="muted">–</span>`;
}

function timeline(d) {
  const { run, rows, metrics: m } = d;
  if (!rows.length) return '';
  const scale = Math.max(1, ...rows.map(r => Math.max(r.wall_ms, r.estimate_ms)), run.plan_ms) * 1.04;
  const pct = ms => `${Math.min(100, (ms / scale) * 100).toFixed(2)}%`;
  const slow = rows.find(r => r.step === d.slowest);
  const local = run.kind !== 'shard';
  const label = local ? '96px' : '42px';
  const line = r => html`<div class="shard" role="row"><span class="num name" title="${r.step}">${local ? r.step : r.index}</span>
<div class="meter" style="--limit:${pct(run.plan_ms)}" aria-hidden="true"><div class="track"><span class="bar${r.whole ? ' whole' : ''}" style="display:block;width:${pct(r.wall_ms)}"></span>${r.estimate_ms ? html`<span class="tick" style="--plan:${pct(r.estimate_ms)}"></span>` : ''}</div></div>
<span class="num small">${min(r.wall_ms)}${r.estimate_ms ? html` <span class="muted">/ ${min(r.estimate_ms)}</span>` : ''}</span>
<span class="name small">${r.workload ? stepLink(run.n, r.step, r.workload) : html`<span class="muted">–</span>`}</span><span class="small">${outcome(r)}</span></div>`;
  const note = `${slow.step} finished last at ${min(slow.wall_ms)}.${run.plan_ms ? ` The dashed line marks the ${min(run.plan_ms)} plan limit.` : ''}${m.retries ? ' Retries count as attempts on one selected test.' : ''}`;
  return html`<section class="card" aria-labelledby="tl-h"><div class="between"><div><h2 id="tl-h">${slow.step} set the wait</h2><p class="small muted mt4">Actual time in bars${run.plan_ms ? ' · white ticks show the plan · dashed line marks the plan limit' : ''}</p></div>
${d.limiting ? html`<a class="btn" href="#/run/${run.n}/shard/${encodeURIComponent(d.slowest)}">${icon('timer')}Review split prompt</a>` : ''}</div>
<div class="timeline mt2"><div class="rows" role="table" aria-label="Shards" style="--label:${label}"><div class="shard head lbl" role="row"><span>${local ? 'Step' : 'Shard'}</span><span>0–${min(scale)}</span><span>Actual / planned</span><span>Workload</span><span>Reason or outcome</span></div>
${rows.map(line)}</div></div><p class="small muted divide">${note}</p></section>`;
}

function logDialog(run) {
  return html`<dialog id="shard-log" aria-label="Shard log"><div class="between"><span class="crumb" id="log-crumb"></span><button class="btn compact close" type="button" aria-label="Close">${icon('x')}</button></div><h2 id="log-title">Shard log</h2><div id="log-body"><pre>Loading…</pre></div></dialog>`;
}

function mount(d) {
  return root => {
    root.addEventListener('click', async e => {
      const link = e.target.closest('[data-log]');
      if (!link) return;
      e.preventDefault();
      const step = link.dataset.log;
      const dlg = root.querySelector('#shard-log');
      if (!dlg.open) dlg.showModal();
      dlg.querySelector('#log-title').textContent = `${step} log`;
      dlg.querySelector('#log-crumb').textContent = `#${d.run.n} · ${d.run.branch || 'local'} · ${d.run.commit}`;
      const body = dlg.querySelector('#log-body');
      try {
        const s = await api(`runs/${d.run.n}/steps/${encodeURIComponent(step)}`);
        const story = s.story.map(l => `${time(l.at)}  ${l.action.padEnd(5)} ${l.test}`).join('\n');
        const log = s.log ? `${s.log_truncated ? '… log truncated to its last part\n' : ''}${s.log}` : '';
        body.replaceChildren();
        for (const [head, text] of [['Story', story], ['Log tail', log]]) {
          const h = document.createElement('p');
          h.className = 'lbl mt';
          h.textContent = head;
          const pre = document.createElement('pre');
          pre.textContent = text || 'Nothing was recorded.';
          body.append(h, pre);
        }
      } catch (err) {
        body.textContent = err.message;
      }
    });
  };
}

export async function render(route) {
  const d = await api(`runs/${encodeURIComponent(route.args[0])}`);
  const { run, current } = d;
  const prev = d.previous;
  const logs = [...new Set(d.failures.map(f => f.step))];
  if (!logs.length && d.slowest) logs.push(d.slowest);
  const links = [
    ...(prev ? [html`<a href="#/run/${run.n}?open=compare" data-open="compare">Compare with #${prev.n}</a>`] : []),
    ...logs.map(s => html`<a href="#/run/${run.n}" data-log="${s}">${s} log</a>`),
  ];
  const cards = d.failures.slice(0, MAX_CARDS);
  const hidden = d.failures.slice(MAX_CARDS);
  const strip = d.failures.length || links.length ? html`<div class="between" style="margin-top:-8px"><span class="legend">${d.failures.length ? html`${icon('branch')}Prompts for your coding agent` : ''}</span><span class="row small">${links}</span></div>` : '';
  const body = html`${raw(stamp)}<header><div class="between"><div class="crumb"><a href="#/runs">Runs</a> / ${runLink(run.n)} · ${run.branch || 'local'} · ${commitLink(run.commit)}${run.dirty ? ' · dirty' : ''} · <span class="tip" tabindex="0" data-tip="${when(run.start)} – ${clock(run.end)}">finished ${ago(run.end)}</span></div>
<span>${status(run.status)}</span></div><h1>${d.title}</h1></header>
${strip}
${cards.length ? html`<div class="grid pair">${cards.map((f, i) => failureCard(f, i, run))}</div>` : ''}
${hidden.length ? html`<p class="more muted">${hidden.length} more failed ${hidden.length === 1 ? 'test' : 'tests'}: ${hidden.map(f => f.test).join(', ')}.</p>` : ''}
${d.recovered.length ? html`<section class="card" aria-label="Recovered tests">${d.recovered.slice(0, 5).map(recoveredStrip)}</section>` : ''}
${metrics(d)}
${timeline(d)}
${cards.map((f, i) => failureDialog(f, i, run))}${cards.map((f, i) => (f.runs.length > 1 ? sameDialog(f, i) : ''))}
${prev ? compareDialog(current, prev) : ''}${logDialog(run)}`;
  return { title: `Run #${run.n}`, html: body, mount: mount(d) };
}
