import { html, raw, api, icon, min, delta, day, when, num, runLink, testLink, short, empty } from '../app.js';

const stamp = '<link rel="stylesheet" href="css/overview.css">';

function badge(p, branch) {
  const ok = p.status === 'passed';
  return html`<a class="chip" href="#/run/${p.n}"><span class="${ok ? 'lime' : 'red'} inline">${icon(ok ? 'pass' : 'fail')}${branch} ${ok ? 'passed' : p.status === 'failed' ? 'failed' : p.status} · #${p.n}</span></a>`;
}

function bars(plan) {
  const top = Math.max(plan.current_ms, 1);
  const row = (label, ms, whole) => html`<div class="stack tight"><div class="between"><span class="small">${label}</span><span class="num small">${min(ms)}</span></div><div class="track"><span class="bar${whole ? ' whole' : ''}" style="width:${Math.max(2, ms / top * 100).toFixed(1)}%"></span></div></div>`;
  return html`<div class="stack">${row('Current plan', plan.current_ms, plan.whole)}${plan.estimate_ms < plan.current_ms ? html`${row("Estimated after split", plan.estimate_ms, false)}<p class="tiny muted">An estimate, not a measurement: the larger of the second longest unit and total work divided by the shards.</p>` : html`<p class="small muted">Splitting would not shorten this run: the shards are already as even as the units allow.</p>`}</div>`;
}

function planCard(plan) {
  if (!plan) return '';
  const review = plan.finding ? html`<a class="btn pri" href="#/insights/${plan.finding}">Review split prompt ${icon('arrow')}</a>` : '';
  return html`<section class="card ov-plan" aria-label="Full suite plan"><div class="ov-split">
<div class="stack"><p class="lbl">Full suite · ${plan.shards} ${plan.shards === 1 ? 'shard' : 'shards'} · plan for #${plan.run}</p>
<h2 class="num">${plan.unit ? short(plan.unit) : 'Shard ' + plan.step}</h2><p class="body muted">${plan.sentence}</p>
<div class="row">${review}<a class="btn" href="#/run/${plan.run}/shard/${encodeURIComponent(plan.step)}">Diagnose slowest shard</a></div></div>
${bars(plan)}</div></section>`;
}

function niceMax(ms) {
  const step = [1000, 2000, 5000, 10000, 30000, 60000, 120000, 300000, 600000, 1800000, 3600000].find(s => s * 3 >= ms) || 3600000;
  return Math.ceil(ms / step) * step;
}

function chart(series, branch) {
  if (!series.length) return '';
  const last = series[series.length - 1];
  const ymax = niceMax(Math.max(...series.map(p => Math.max(p.wall_ms, p.plan_ms))) * 1.05);
  const x = i => series.length > 1 ? i / (series.length - 1) * 100 : 50;
  const y = ms => 100 - ms / ymax * 100;
  const pts = series.map((p, i) => `${x(i).toFixed(2)},${y(p.wall_ms).toFixed(2)}`).join(' ');
  const axes = [0, 64, 128, 176].map(px => html`<span class="axis num" style="top:${px}px">${(px === 176 ? '0 s' : min(ymax * (1 - px / 176)))}</span>`);
  const dots = series.map((p, i) => html`<a class="point${p.status === 'failed' ? ' fail' : ''}" href="#/run/${p.n}" style="left:${x(i).toFixed(2)}%;top:${y(p.wall_ms).toFixed(2)}%" data-i="${i}" aria-label="Run ${p.n}, ${min(p.wall_ms)}, ${p.status}"></a>`);
  const dates = [0, Math.floor((series.length - 1) / 2), series.length - 1].filter((v, i, a) => a.indexOf(v) === i)
    .map(i => html`<span style="left:${x(i)}%">${day(series[i].start)}</span>`);
  return html`<section class="card" aria-label="Wall time"><div class="between"><h2>Wall time on ${branch}</h2><span class="small muted">last ${series.length} ${series.length === 1 ? 'run' : 'runs'}</span></div>
<div class="plot ov-plot"><svg viewBox="0 0 100 100" preserveAspectRatio="none" aria-hidden="true"><polyline points="${pts}" fill="none" stroke="var(--lime)" stroke-width="2" vector-effect="non-scaling-stroke"/></svg>
${last.plan_ms ? html`<div class="ref" style="top:${y(last.plan_ms).toFixed(2)}%"><span class="num">plan ${min(last.plan_ms)}</span></div>` : ''}${axes}${dots}<div class="dates">${dates}</div></div>
<div class="box small" id="readout" role="status" aria-live="polite"></div></section>`;
}

function readout(p) {
  const d = p.plan_ms ? ` · plan ${min(p.plan_ms)} · ${delta(p.wall_ms - p.plan_ms)}` : '';
  return html`<span class="num">#${p.n}</span> · <span class="num">${p.commit || 'no commit'}</span> · ${when(p.start)} · <span class="num">${min(p.wall_ms)}</span> measured${d}`;
}

function slower(items) {
  return html`<section class="card stack"><h2>What slowed down</h2>${items.length ? items.map(f => html`<div><a href="#/insights/${f.n}">${f.title}</a><p class="small muted">${f.impact}</p></div>`) : html`<p class="body muted">No open timing findings.</p>`}<a class="small" href="#/insights">All insights</a></section>`;
}

function failed(d) {
  const body = d.failed_runs ? html`<p class="body"><span class="num red">${d.failed_runs}</span> of <span class="num">${d.runs}</span> runs failed.</p>${d.failed_tests.map(t => html`<div class="between"><span>${testLink(t.name)}</span><span class="small muted">${t.runs} ${t.runs === 1 ? 'run' : 'runs'}</span></div>`)}` : html`<p class="body muted">No failed runs in the last 30 days (${num(d.runs)} ${d.runs === 1 ? 'run' : 'runs'}).</p>`;
  return html`<section class="card stack"><h2>What failed</h2>${body}<a class="small" href="#/flaky">${num(d.flaky)} flaky ${d.flaky === 1 ? 'test' : 'tests'}</a></section>`;
}

export async function render() {
  const d = await api('overview');
  if (d.empty) return { title: "Overview", html: html`${raw(stamp)}<header><div class="crumb">Overview</div><h1>No runs yet</h1></header>${empty('No run records found', 'Run `vtc run` and the first record lands in `.vtc/runs`.')}` };
  const body = html`${raw(stamp)}<header><div class="between"><div class="crumb">Overview / ${when(d.latest.start)}</div>${badge(d.latest, d.branch)}</div><h1>${d.headline}</h1></header>
${planCard(d.plan)}${chart(d.series, d.branch)}<div class="grid">${slower(d.slower)}${failed(d)}</div>`;
  return {
    title: 'Overview', html: body,
    mount(root) {
      const out = root.querySelector('#readout');
      if (!out) return;
      const show = i => { out.innerHTML = readout(d.series[i]).toString(); root.querySelectorAll('.point').forEach(p => p.classList.toggle('active', p.dataset.i === String(i))); };
      show(d.series.length - 1);
      root.querySelectorAll('.point').forEach(p => ['mouseenter', 'focus'].forEach(ev => p.addEventListener(ev, () => show(Number(p.dataset.i)))));
    },
  };
}
