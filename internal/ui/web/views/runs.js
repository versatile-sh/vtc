import { html, raw, api, icon, min, delta, when, clock, day, ago, num, runLink, commitLink, status, empty } from '../app.js';

const PAGE = 8;
const stamp = '<link rel="stylesheet" href="css/runs.css">';

function results(r) {
  const parts = [];
  if (r.failed) parts.push(html`<div class="small red">${r.failed} failed</div>`);
  if (r.retried) parts.push(html`<div class="inline amber small">${icon('retry')}${r.retried} retried</div>`);
  if (r.partial) parts.push(html`<div class="small muted">${r.partial}</div>`);
  return parts.length ? parts : html`<span class="small">${r.status === 'passed' ? 'All passed' : '–'}</span>`;
}

function span(r) {
  return `${day(r.start)} · ${clock(r.start).replace(' UTC', '')} – ${clock(r.end)}`;
}

function row(r, def) {
  const over = r.plan_ms ? `${delta(r.wall_ms - r.plan_ms)} vs plan` : 'no plan';
  const branch = !r.branch ? html`<span class="muted">–</span>` : r.branch === def ? r.branch : html`<a href="#/pr/${encodeURIComponent(r.branch)}">${r.branch}</a>`;
  const ratio = r.max_mean ? html`<a class="num" href="#/run/${r.n}/shard/${encodeURIComponent(r.limit_step)}" title="${r.limit_test || 'Slowest shard'}">${r.max_mean.toFixed(1)}×</a>` : html`<span class="muted">—</span>`;
  return html`<tr><td>${status(r.status)}</td><td>${runLink(r.n)}</td><td>${branch}</td><td><code>${commitLink(r.commit)}</code>${r.dirty ? html` <span class="tiny muted">dirty</span>` : ''}</td>
<td><span class="num">${min(r.wall_ms)}</span><div class="tiny muted num" data-over="${r.plan_ms ? (r.wall_ms / r.plan_ms).toFixed(2) : ''}">${over}</div></td>
<td>${ratio}</td><td>${results(r)}</td>
<td><span class="tip nowrap small" tabindex="0" data-tip="${span(r)} UTC">${ago(r.end)}</span></td></tr>`;
}

export async function render() {
  const d = await api('runs');
  if (!d.total) return { title: 'Runs', html: html`${raw(stamp)}<header><div class="crumb">Runs</div><h1>Runs</h1></header>${empty('No run records found', 'Run `vtc run` and the first record lands in `.vtc/runs`.')}` };
  const body = html`${raw(stamp)}<header><div class="between"><div class="crumb">${d.now ? when(d.now) : ''}</div><a class="btn" href="#/insights">${icon('insights')}View insights</a></div>
<h1>Runs</h1><p class="muted">${num(d.total)} ${d.total === 1 ? 'run' : 'runs'} across all branches. Shards of one CI run are joined by commit, task and shard count.</p></header>
<div class="between wrap"><div class="row body">
<select id="branch" aria-label="Branch"><option value="">All branches</option>${d.branches.map(b => html`<option value="${b}">${b}</option>`)}</select>
<select id="outcome" aria-label="Outcome"><option value="">All outcomes</option><option value="failed">Failed</option><option value="passed">Passed</option><option value="cancelled">Cancelled</option></select>
<label class="inline"><input type="checkbox" id="retry">Had retries</label><label class="inline"><input type="checkbox" id="slow">≥10% over plan</label></div>
<div><input id="search" type="search" placeholder="Search runs" aria-label="Search runs" aria-describedby="hint"><p id="hint" class="tiny muted">Run number, branch or commit</p></div></div>
<section class="card flush"><table class="t listing"><thead><tr><th>Outcome</th><th>Run</th><th>Branch</th><th>Commit</th><th>Wall time</th><th>Max / mean</th><th>Test results</th><th>Finished</th></tr></thead><tbody id="rows"></tbody></table>
<div id="empty" class="pad" hidden>No matching runs.</div>
<div class="between foot small muted"><span id="showing" role="status"></span><span class="row"><button id="prev" class="btn compact" type="button">Newer</button><button id="next" class="btn compact" type="button">Older</button></span></div></section>
<p class="small muted">Max / mean compares the slowest shard with the average. 1× means even shards. Select a ratio to inspect the slowest shard. Times are UTC.</p>`;
  return {
    title: 'Runs', html: body,
    mount(root) {
      const $ = id => root.querySelector('#' + id);
      let page = 0;
      const draw = () => {
        const q = $('search').value.trim().toLowerCase().replace(/^#/, '');
        const list = d.runs.filter(r => (!$('branch').value || r.branch === $('branch').value) && (!$('outcome').value || r.status === $('outcome').value)
          && (!$('retry').checked || r.retried > 0) && (!$('slow').checked || (r.plan_ms && r.wall_ms >= r.plan_ms * 1.1))
          && (!q || [String(r.n), r.id, r.branch, r.commit].some(v => (v || '').toLowerCase().includes(q))));
        page = Math.min(page, Math.max(0, Math.ceil(list.length / PAGE) - 1));
        const from = page * PAGE;
        $('rows').innerHTML = list.slice(from, from + PAGE).map(r => row(r, d.default_branch).toString()).join('');
        $('empty').hidden = list.length > 0;
        $('showing').textContent = list.length ? `${from + 1}–${Math.min(list.length, from + PAGE)} of ${list.length} runs` : '0 runs';
        $('prev').disabled = page === 0;
        $('next').disabled = from + PAGE >= list.length;
      };
      ['branch', 'outcome', 'retry', 'slow'].forEach(id => $(id).addEventListener('change', () => { page = 0; draw(); }));
      $('search').addEventListener('input', () => { page = 0; draw(); });
      $('prev').addEventListener('click', () => { page--; draw(); });
      $('next').addEventListener('click', () => { page++; draw(); });
      draw();
    },
  };
}
