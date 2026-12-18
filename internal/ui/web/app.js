const ESC = { '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' };

export class Safe {
  constructor(s) { this.s = s; }
  toString() { return this.s; }
}

export const raw = s => new Safe(String(s));
export const esc = v => v instanceof Safe ? v.s : String(v ?? '').replace(/[&<>"']/g, c => ESC[c]);

export function html(strings, ...vals) {
  let out = strings[0];
  vals.forEach((v, i) => {
    out += Array.isArray(v) ? v.map(esc).join('') : (v === false || v === null || v === undefined ? '' : esc(v));
    out += strings[i + 1];
  });
  return new Safe(out);
}

const PATHS = {
  overview: '<rect width="7" height="9" x="3" y="3" rx="1"/><rect width="7" height="5" x="14" y="3" rx="1"/><rect width="7" height="9" x="14" y="12" rx="1"/><rect width="7" height="5" x="3" y="16" rx="1"/>',
  runs: '<path d="m3 17 2 2 4-4"/><path d="m3 7 2 2 4-4"/><path d="M13 6h8"/><path d="M13 12h8"/><path d="M13 18h8"/>',
  tests: '<path d="M14 2v6a2 2 0 0 0 .245.96l5.51 10.08A2 2 0 0 1 18 22H6a2 2 0 0 1-1.755-2.96l5.51-10.08A2 2 0 0 0 10 8V2"/><path d="M6.453 15h11.094"/><path d="M8.5 2h7"/>',
  flaky: '<path d="m18 14 4 4-4 4"/><path d="m18 2 4 4-4 4"/><path d="M2 18h1.973a4 4 0 0 0 3.3-1.7l5.454-8.6a4 4 0 0 1 3.3-1.7H22"/><path d="M2 6h1.972a4 4 0 0 1 3.6 2.2"/><path d="M22 18h-6.041a4 4 0 0 1-3.3-1.8l-.359-.45"/>',
  insights: '<path d="M15 14c.2-1 .7-1.7 1.5-2.5 1-.9 1.5-2.2 1.5-3.5A6 6 0 0 0 6 8c0 1 .2 2.2 1.5 3.5.7.7 1.3 1.5 1.5 2.5"/><path d="M9 18h6"/><path d="M10 22h4"/>',
  agent: '<line x1="6" x2="6" y1="3" y2="15"/><circle cx="18" cy="6" r="3"/><circle cx="6" cy="18" r="3"/><path d="M18 9a9 9 0 0 1-9 9"/>',
  prs: '<circle cx="18" cy="18" r="3"/><circle cx="6" cy="6" r="3"/><path d="M13 6h3a2 2 0 0 1 2 2v7"/><line x1="6" x2="6" y1="9" y2="21"/>',
  setup: '<path d="M12.22 2h-.44a2 2 0 0 0-2 2v.18a2 2 0 0 1-1 1.73l-.43.25a2 2 0 0 1-2 0l-.15-.08a2 2 0 0 0-2.73.73l-.22.38a2 2 0 0 0 .73 2.73l.15.1a2 2 0 0 1 1 1.72v.51a2 2 0 0 1-1 1.74l-.15.09a2 2 0 0 0-.73 2.73l.22.38a2 2 0 0 0 2.73.73l.15-.08a2 2 0 0 1 2 0l.43.25a2 2 0 0 1 1 1.73V20a2 2 0 0 0 2 2h.44a2 2 0 0 0 2-2v-.18a2 2 0 0 1 1-1.73l.43-.25a2 2 0 0 1 2 0l.15.08a2 2 0 0 0 2.73-.73l.22-.39a2 2 0 0 0-.73-2.73l-.15-.08a2 2 0 0 1-1-1.74v-.5a2 2 0 0 1 1-1.74l.15-.09a2 2 0 0 0 .73-2.73l-.22-.38a2 2 0 0 0-2.73-.73l-.15.08a2 2 0 0 1-2 0l-.43-.25a2 2 0 0 1-1-1.73V4a2 2 0 0 0-2-2z"/><circle cx="12" cy="12" r="3"/>',
  fail: '<circle cx="12" cy="12" r="10"/><path d="m15 9-6 6"/><path d="m9 9 6 6"/>',
  pass: '<circle cx="12" cy="12" r="10"/><path d="m9 12 2 2 4-4"/>',
  retry: '<path d="M3 12a9 9 0 1 0 9-9 9.75 9.75 0 0 0-6.74 2.74L3 8"/><path d="M3 3v5h5"/>',
  arrow: '<path d="M5 12h14"/><path d="m12 5 7 7-7 7"/>',
  copy: '<rect width="14" height="14" x="8" y="8" rx="2" ry="2"/><path d="M4 16c-1.1 0-2-.9-2-2V4c0-1.1.9-2 2-2h10c1.1 0 2 .9 2 2"/>',
  x: '<path d="M18 6 6 18"/><path d="m6 6 12 12"/>',
  branch: '<line x1="6" x2="6" y1="3" y2="15"/><circle cx="18" cy="6" r="3"/><circle cx="6" cy="18" r="3"/><path d="M18 9a9 9 0 0 1-9 9"/>',
  timer: '<line x1="10" x2="14" y1="2" y2="2"/><line x1="12" x2="15" y1="14" y2="11"/><circle cx="12" cy="14" r="8"/>',
  clock: '<circle cx="12" cy="12" r="10"/><polyline points="12 6 12 12 16 14"/>',
  loader: '<path d="M21 12a9 9 0 1 1-6.219-8.56"/>',
  chevrons: '<path d="m7 15 5 5 5-5"/><path d="m7 9 5-5 5 5"/>',
  cancel: '<circle cx="12" cy="12" r="10"/><path d="M8 12h8"/>',
  download: '<path d="M21 15v4a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2v-4"/><polyline points="7 10 12 15 17 10"/><line x1="12" x2="12" y1="15" y2="3"/>',
};

export const icon = (name, cls = '') => raw(`<svg class="i ${cls}" aria-hidden="true" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round">${PATHS[name] || ''}</svg>`);

export class HTTPError extends Error {
  constructor(status, statusText, path, body) {
    super(body?.error || statusText || 'request failed');
    Object.assign(this, { status, statusText, path, at: new Date() });
  }
}

const requestID = () => 'vtc-' + Math.random().toString(16).slice(2, 7);

export async function api(path, opts = {}) {
  const id = requestID();
  let res;
  try {
    res = await fetch('/api/' + path, { ...opts, headers: { ...(opts.headers || {}), 'X-Request-ID': id } });
  } catch (e) {
    throw Object.assign(new HTTPError(0, 'No response', path, { error: 'The server did not respond: ' + e.message }), { id, method: opts.method || 'GET' });
  }
  const body = await res.json().catch(() => null);
  if (!res.ok) throw Object.assign(new HTTPError(res.status, res.statusText, path, body), { id, method: opts.method || 'GET' });
  return body;
}

export const post = (path, body) => api(path, { method: 'POST', headers: { 'Content-Type': 'application/json', 'X-VTC-UI': '1' }, body: JSON.stringify(body) });

const MONTHS = ['Jan', 'Feb', 'Mar', 'Apr', 'May', 'Jun', 'Jul', 'Aug', 'Sep', 'Oct', 'Nov', 'Dec'];
const pad = n => String(n).padStart(2, '0');

export function min(ms) {
  if (ms == null) return '–';
  if (ms < 1000) return `${Math.round(ms)} ms`;
  if (ms < 60000) return `${(ms / 1000).toFixed(ms < 10000 ? 1 : 0)} s`;
  return `${(ms / 60000).toFixed(1)} min`;
}

export function delta(ms) {
  const sign = ms >= 0 ? '+' : '−';
  return sign + min(Math.abs(ms));
}

export function day(t) {
  const d = new Date(t);
  return `${MONTHS[d.getUTCMonth()]} ${pad(d.getUTCDate())}`;
}

export function when(t) {
  const d = new Date(t);
  return `${day(t)}, ${pad(d.getUTCHours())}:${pad(d.getUTCMinutes())} UTC`;
}

export function clock(t) {
  const d = new Date(t);
  return `${pad(d.getUTCHours())}:${pad(d.getUTCMinutes())}:${pad(d.getUTCSeconds())} UTC`;
}

export function ago(t) {
  const s = Math.max(0, (Date.now() - new Date(t)) / 1000);
  if (s < 60) return 'just now';
  if (s < 3600) return `${Math.round(s / 60)} min ago`;
  if (s < 86400) return `${Math.round(s / 3600)} h ago`;
  return `${Math.round(s / 86400)} days ago`;
}

export const num = n => Number(n ?? 0).toLocaleString('en-US');

export const shell = { project: {}, open_insights: 0, flaky: 0 };

export function runLink(n, text) {
  return html`<a class="num" href="#/run/${n}">${text ?? '#' + n}</a>`;
}

export function commitLink(commit) {
  if (!commit) return html`<span class="num muted">no commit</span>`;
  const remote = shell.project.remote;
  if (remote) return html`<a class="num" href="${remote}/commit/${commit}" target="_blank" rel="noopener">${commit}</a>`;
  return html`<span class="num">${commit}</span>`;
}

export function testLink(name, text) {
  return html`<a class="num" href="#/test?name=${encodeURIComponent(name)}">${text ?? short(name)}</a>`;
}

export function short(name) {
  const m = /\.((?:Test|Fuzz|Example|Benchmark)[^]*)$/.exec(name || '');
  if (m) return m[1];
  return (name || '').split('/').pop();
}

export function status(s) {
  switch (s) {
    case 'passed': return html`<span class="inline lime">${icon('pass')}Passed</span>`;
    case 'failed': return html`<span class="inline red">${icon('fail')}Failed</span>`;
    case 'cancelled': return html`<span class="inline muted">${icon('cancel')}Cancelled</span>`;
    default: return html`<span class="inline muted">${s || 'unknown'}</span>`;
  }
}

export function linkify(text) {
  const parts = String(text ?? '').split(/(`[^`]+`|(?<![\w#])#\d+\b|\b[0-9a-f]{7,12}\b)/g);
  return raw(parts.map(p => {
    if (/^`[^`]+`$/.test(p)) return html`<code>${p.slice(1, -1)}</code>`.s;
    if (/^#\d+$/.test(p)) return runLink(p.slice(1)).s;
    if (/^[0-9a-f]{7,12}$/.test(p) && /[a-f]/.test(p) && /\d/.test(p)) return commitLink(p).s;
    return esc(p);
  }).join(''));
}

export function dialog(id, crumb, title, body) {
  return html`<dialog id="${id}" aria-label="${title}"><div class="between"><span class="crumb">${crumb}</span><button class="btn compact close" type="button" aria-label="Close">${icon('x')}</button></div><h2>${title}</h2>${body}</dialog>`;
}

export function promptCard(p, opts = {}) {
  const sections = p.sections.map(s => html`<section><h3>${s.head}</h3>${(s.lines || []).map(l => html`<p>${linkify(l)}</p>`)}${(s.commands || []).length ? html`<code class="command">${s.commands.join('\n')}</code>` : ''}${s.note ? html`<p class="muted small">${s.note}</p>` : ''}</section>`);
  return html`<article class="card paper" aria-label="Prompt ${p.finding}" data-prompt="${p.finding}">
${opts.head ? html`<div class="headnote">${opts.head}</div>` : ''}
<div class="toolbar"><button class="cli" type="button" title="Copy CLI command" data-copy-text="${p.command}">${p.command}${icon('copy')}</button>
<div class="tools"><a class="btn" href="/api/insights/${p.finding}/prompt.md" download="prompt.md">Download prompt.md</a><button class="btn pri" type="button" data-copy-prompt="${p.finding}" aria-live="polite">${icon('copy')}Copy prompt</button></div></div>
<div class="prompt" id="prompt-${p.finding}">${sections}<p class="provenance muted tiny">${linkify(p.provenance)}</p></div>
${opts.foot ? html`<div class="paperfoot">${opts.foot}</div>` : ''}
</article>`;
}

const prompts = new Map();
export const rememberPrompt = p => prompts.set(String(p.finding), p.markdown);

async function copy(text, button) {
  const before = button.innerHTML;
  button.disabled = true;
  try {
    await navigator.clipboard.writeText(text);
    button.textContent = 'Copied';
  } catch {
    const ta = document.createElement('textarea');
    ta.value = text;
    document.body.append(ta);
    ta.select();
    const ok = document.execCommand('copy');
    ta.remove();
    button.textContent = ok ? 'Copied' : 'Copy manually';
    if (!ok) window.prompt('Copy with Ctrl+C', text);
  }
  setTimeout(() => { button.innerHTML = before; button.disabled = false; }, 1600);
}

document.addEventListener('click', e => {
  const t = e.target.closest('[data-copy-text]');
  if (t) return copy(t.dataset.copyText, t);
  const c = e.target.closest('[data-copy]');
  if (c) return copy(document.getElementById(c.dataset.copy)?.textContent || '', c);
  const p = e.target.closest('[data-copy-prompt]');
  if (p) return copy(prompts.get(p.dataset.copyPrompt) || '', p);
  const o = e.target.closest('[data-open]');
  if (o) {
    e.preventDefault();
    const d = document.getElementById(o.dataset.open);
    if (d instanceof HTMLDialogElement) { d.showModal(); d.scrollTop = 0; }
    return;
  }
  if (e.target.closest('dialog .close')) e.target.closest('dialog').close();
});

const NAV = [
  ['overview', 'Overview', '#/'],
  ['runs', 'Runs', '#/runs'],
  ['tests', 'Tests', '#/test'],
  ['flaky', 'Flaky', '#/flaky'],
  ['insights', 'Insights', '#/insights'],
  ['agent', 'Agent', '#/agent'],
  ['prs', 'Pull requests', '#/prs'],
  ['setup', 'Settings', '#/setup'],
];

function drawNav(active) {
  const count = { flaky: shell.flaky, insights: shell.open_insights };
  document.getElementById('nav').innerHTML = html`<div class="brand"><b>vtc</b><span>local</span></div>
<div class="btn proj" title="${shell.project.dir || ''}"><span class="num" style="font-size: 13px">${shell.project.name || 'project'}</span></div>
${NAV.map(([key, label, href]) => html`<a class="nv${key === active ? ' on' : ''}" ${key === active ? raw('aria-current="page"') : ''} href="${href}"><span class="nl">${icon(key)}${label}</span>${count[key] ? html` <span class="num" style="font-size: 12px">${count[key]}</span>` : ''}</a>`)}`.s;
}

const ROUTES = [
  [/^\/?$/, 'overview', 'overview'],
  [/^\/runs$/, 'runs', 'runs'],
  [/^\/run\/([^/]+)$/, 'run', 'runs'],
  [/^\/run\/([^/]+)\/shard\/(.+)$/, 'diagnose', 'runs'],
  [/^\/test$/, 'test', 'tests'],
  [/^\/flaky$/, 'flaky', 'flaky'],
  [/^\/insights(?:\/(\d+))?$/, 'insights', 'insights'],
  [/^\/agent$/, 'agent', 'agent'],
  [/^\/prs$/, 'prs', 'prs'],
  [/^\/pr\/(.+)$/, 'pr', 'prs'],
  [/^\/setup$/, 'setup', 'setup'],
];

function parse() {
  const [path, query] = location.hash.slice(1).split('?');
  for (const [re, view, nav] of ROUTES) {
    const m = re.exec(path || '/');
    if (m) return { view, nav, args: m.slice(1).map(a => a && decodeURIComponent(a)), query: new URLSearchParams(query || '') };
  }
  return { view: 'overview', nav: 'overview', args: [], query: new URLSearchParams() };
}

const main = () => document.getElementById('main');

export function loading(what) {
  return html`<header><div class="crumb">${what} &nbsp; / &nbsp; Data availability</div></header>
<section class="card" aria-busy="true"><div class="stack"><span class="inline">${icon('loader', 'spin')}Loading</span><h2>Fetching runs</h2>
<p class="body muted">Reading the latest records and 30 days of history for ${shell.project.name || 'this project'}.</p>
<div class="box stack">${[48, 86, 73, 90, 64].map(w => html`<div class="skel" style="width:${w}%"></div>`)}</div>
<p class="small muted divide">Metrics stay blank until the first response arrives.</p>
<div class="row"><a class="btn" href="#/runs">Browse recorded runs</a></div></div></section>`;
}

export function failure(err) {
  const code = err.status ? `${err.status} · ${err.statusText || ''}` : 'No response';
  const req = `${err.method || 'GET'} /api/${err.path || ''} · ${err.id || 'no request id'}`;
  return html`<header><div class="crumb">${err.path || ''} &nbsp; / &nbsp; Data availability</div></header>
<section class="card"><div class="stack"><span class="inline red">${icon('fail')}Load failed</span><h2>This view could not load</h2>
<p class="body muted">${err.status ? 'vtc ui answered with an error. No saved results are available for this view.' : 'vtc ui did not respond. It may have stopped.'}</p>
<div class="box stack"><p class="num red">${code}</p><p class="small muted">${err.message}<br>Request <code>${err.id || '–'}</code> · ${when(err.at || new Date())}</p><code id="req">${req}</code></div>
<p class="small muted divide">${err.status ? 'Retry the request. If it fails again, the terminal running vtc ui shows the cause under the same request ID.' : 'Start it again with vtc ui, then retry.'}</p>
<div class="row"><a class="btn pri" href="${location.hash || '#/'}" data-retry>Try again ${icon('arrow')}</a><button class="btn" type="button" data-copy="req">${icon('copy')}Copy details</button><a class="btn" href="#/setup">Review local setup</a></div></div></section>`;
}

export function empty(title, text) {
  return html`<section class="card"><div class="stack"><h2>${title}</h2><p class="body muted">${linkify(text)}</p><div class="row"><a class="btn" href="#/setup">Set up local runs ${icon('arrow')}</a></div></div></section>`;
}

let seenVersion = null;
let readAt = new Date();
let token = 0;

async function render() {
  const route = parse();
  const mine = ++token;
  drawNav(route.nav);
  const slow = setTimeout(() => { if (mine === token) main().innerHTML = loading(route.view).s; }, 150);
  try {
    const [mod, sh] = await Promise.all([import(`./views/${route.view}.js`), api('shell')]);
    Object.assign(shell, sh);
    seenVersion = sh.version;
    drawNav(route.nav);
    const out = await mod.render(route);
    clearTimeout(slow);
    if (mine !== token) return;
    readAt = new Date();
    main().innerHTML = (out.html ?? out).toString();
    document.title = `${out.title || route.view} · vtc ui`;
    out.mount?.(main());
    const target = route.query.get('open');
    if (target) document.getElementById(target)?.showModal?.();
    window.scrollTo(0, 0);
  } catch (err) {
    clearTimeout(slow);
    if (mine !== token) return;
    main().innerHTML = failure(err instanceof HTTPError ? err : new HTTPError(0, '', route.view, { error: err.message })).s;
  }
}

function staleBanner(text) {
  const last = shell.latest;
  const run = last ? html` · last recorded ${runLink(last.n)} · ${min(last.wall_ms)} · ${status(last.status)}` : '';
  main().insertAdjacentHTML('afterbegin', html`<div class="banner" id="stale" role="status"><span class="inline">${icon('clock')}Stale data</span><span class="small">${text} Last read at ${clock(readAt)}, ${ago(readAt)}${run}</span><button class="btn compact" type="button" data-refresh>${icon('retry')}Refresh results</button></div>`.s);
}

async function poll() {
  if (document.getElementById('stale')) return;
  try {
    const v = await api('version');
    if (seenVersion && v.version !== seenVersion) staleBanner('Showing saved runs: new run records arrived.');
  } catch {
    staleBanner('Showing saved runs: vtc ui stopped responding.');
  }
}

document.addEventListener('click', e => {
  if (e.target.closest('[data-refresh]') || e.target.closest('[data-retry]')) {
    e.preventDefault();
    render();
  }
});

addEventListener('hashchange', render);
render();
setInterval(poll, 4000);
