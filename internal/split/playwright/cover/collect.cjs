'use strict';
const dir = process.env.SHINSOKU_PW_COVERAGE;
if (dir) {
  try {
    install();
  } catch (e) {
    note('install: ' + e.message);
  }
}

function install() {
  const fs = require('fs');
  const path = require('path');
  const state = new Map();
  const watched = new WeakSet();
  const appOrigins = new Set((process.env.SHINSOKU_PW_ORIGINS || '').split(',').filter(Boolean));
  const visited = new Set();

  function local(origin) {
    const host = new URL(origin).hostname.replace(/^\[|\]$/g, '').toLowerCase();
    if (!host.includes('.') && !host.includes(':')) return true;
    if (/(^|\.)(localhost|test|local|internal|lan|home|corp|intranet|invalid)$/.test(host)) return true;
    const v4 = host.match(/^(\d+)\.(\d+)\.(\d+)\.(\d+)$/);
    if (v4) {
      const [a, b] = [Number(v4[1]), Number(v4[2])];
      return a === 0 || a === 10 || a === 127 || (a === 169 && b === 254) || (a === 172 && b >= 16 && b <= 31) || (a === 192 && b === 168) || (a === 100 && b >= 64 && b <= 127);
    }
    if (host.includes(':')) return host === '::1' || host === '::' || /^f[cd]/.test(host) || /^fe[89ab]/.test(host);
    return false;
  }
  let seq = 0;

  function note(msg) {
    try {
      fs.mkdirSync(dir, { recursive: true });
      fs.appendFileSync(path.join(dir, 'notes.log'), msg + '\n');
    } catch (e) {
      return;
    }
  }

  function testApi() {
    try {
      return require(require.resolve('@playwright/test', { paths: [process.cwd()] }));
    } catch (e) {
      return null;
    }
  }

  function specFile() {
    try {
      const t = testApi();
      const info = t && t.test.info();
      return info && info.file ? info.file : '';
    } catch (e) {
      return '';
    }
  }

  function write(rec) {
    fs.mkdirSync(dir, { recursive: true });
    fs.writeFileSync(path.join(dir, process.pid + '-' + ++seq + '.json'), JSON.stringify(rec));
  }

  function resolveSources(map, base) {
    const root = map.sourceRoot || '';
    return (map.sources || []).map((s) => {
      try {
        return new URL(root && !/^[a-z][a-z0-9+.-]*:/i.test(s) && !s.startsWith('/') ? root.replace(/\/?$/, '/') + s : s, base).href;
      } catch (e) {
        return s;
      }
    });
  }

  function liveCounts(entry, length) {
    const ranges = [];
    for (const fn of entry.functions || []) for (const r of fn.ranges || []) ranges.push(r);
    ranges.sort((a, b) => b.endOffset - b.startOffset - (a.endOffset - a.startOffset));
    const counts = new Int32Array(length);
    for (const r of ranges) counts.fill(r.count, Math.max(0, r.startOffset), Math.min(length, r.endOffset));
    return counts;
  }

  function ran(src, counts, from, to) {
    for (let i = from; i < to; ) {
      let end = src.indexOf('\n', i);
      if (end < 0 || end > to) end = to;
      let s = i;
      while (s < end && src.charCodeAt(s) <= 32) s++;
      const head = src.slice(s, s + 2);
      if (s < end && head !== '//' && head !== '/*' && src[s] !== '*') {
        for (let k = s; k < end; k++) if (counts[k] > 0 && src.charCodeAt(k) > 32) return true;
      }
      i = end + 1;
    }
    return false;
  }

  function regionSources(entry) {
    const src = entry.source || '';
    const marks = [];
    const re = /^\/\/#region (.+)$/gm;
    let m;
    while ((m = re.exec(src))) marks.push({ path: m[1].trim(), from: m.index + m[0].length });
    if (!marks.length) return null;
    const counts = liveCounts(entry, src.length);
    const out = [];
    marks.forEach((mark, i) => {
      if (mark.path.includes('\0') || !ran(src, counts, mark.from, i + 1 < marks.length ? marks[i + 1].from : src.length)) return;
      out.push(mark.path);
    });
    return out;
  }

  const fetched = new Map();

  async function mapOf(entry) {
    const m = /\/\/[#@] sourceMappingURL=(\S+)\s*$/.exec(entry.source || '');
    if (!m) return null;
    if (m[1].startsWith('data:')) {
      const comma = m[1].indexOf(',');
      const body = m[1].slice(comma + 1);
      const text = /;base64$/.test(m[1].slice(0, comma)) ? Buffer.from(body, 'base64').toString('utf8') : decodeURIComponent(body);
      return resolveSources(JSON.parse(text), entry.url);
    }
    const url = new URL(m[1], entry.url).href;
    if (!fetched.has(url)) {
      fetched.set(
        url,
        fetch(url, { signal: AbortSignal.timeout(3000) }).then((res) => {
          if (!res.ok) throw new Error('source map ' + res.status);
          return res.json();
        }),
      );
    }
    return resolveSources(await fetched.get(url), url);
  }

  async function flush(page) {
    const st = state.get(page);
    if (!st || st.done) return;
    st.done = true;
    let entries = [];
    const t0 = process.hrtime.bigint();
    try {
      entries = await Promise.race([
        page.coverage.stopJSCoverage(),
        new Promise((_, rej) => setTimeout(() => rej(new Error('timeout')), 5000).unref()),
      ]);
    } catch (e) {
      st.partial = true;
    }
    const t1 = process.hrtime.bigint();
    if (specFile() !== st.spec) {
      st.partial = true;
      write({ spec: '', partial: true, scripts: [] });
    }
    for (const origin of st.frames) {
      if (appOrigins.size === 0 || appOrigins.has(origin) || visited.has(origin) || local(origin)) st.partial = true;
    }
    const scripts = [];
    const real = entries.filter((e) => e.url && !/^(blob|data):/.test(e.url));
    if (real.length !== entries.filter((e) => e.url).length) st.partial = true;
    const t2 = process.hrtime.bigint();
    const maps = await Promise.allSettled(real.map((e) => mapOf(e)));
    const t3 = process.hrtime.bigint();
    real.forEach((e, i) => {
      if (maps[i].status === 'rejected') st.partial = true;
      const mapped = maps[i].status === 'fulfilled' ? maps[i].value : null;
      scripts.push({ url: e.url, sources: mapped || regionSources(e) });
    });
    const t4 = process.hrtime.bigint();
    write({ spec: st.spec, partial: st.partial, scripts });
    let bytes = 0;
    for (const e of entries) bytes += (e.source || '').length;
    note('timing stop=' + Number(t1 - t0) / 1e6 + ' map=' + Number(t3 - t2) / 1e6 + ' regions=' + Number(t4 - t3) / 1e6 + ' bytes=' + bytes + ' scripts=' + entries.length);
  }

  function track(page) {
    if (state.has(page) || !page.coverage) return;
    const st = { spec: specFile(), partial: false, done: false, frames: new Set() };
    state.set(page, st);
    page.on('worker', () => (st.partial = true));
    page.on('framenavigated', (frame) => {
      try {
        const top = page.mainFrame();
        const origin = /^https?:/.test(frame.url()) ? new URL(frame.url()).origin : '';
        if (frame === top) {
          if (origin) visited.add(origin);
        } else if (origin && origin !== new URL(top.url()).origin) {
          st.frames.add(origin);
        }
      } catch (e) {
        st.partial = true;
      }
    });
    page.on('close', () => {
      if (!st.done) st.partial = true;
    });
    page.coverage.startJSCoverage({ resetOnNavigation: false }).catch(() => (st.partial = true));
    const close = page.close.bind(page);
    page.close = async (...a) => {
      await flush(page).catch(() => {});
      return close(...a);
    };
  }

  function context(ctx) {
    if (!ctx || watched.has(ctx) || typeof ctx.on !== 'function') return;
    watched.add(ctx);
    ctx.on('page', track);
    ctx.on('serviceworker', () => state.forEach((st) => (st.partial = true)));
    for (const p of ctx.pages()) track(p);
    const close = ctx.close.bind(ctx);
    ctx.close = async (...a) => {
      await Promise.all(ctx.pages().map((p) => flush(p).catch(() => {})));
      return close(...a);
    };
  }

  function watch(x) {
    if (!x) return x;
    if (typeof x.newContext === 'function') {
      const nc = x.newContext.bind(x);
      x.newContext = async (...a) => {
        const c = await nc(...a);
        context(c);
        return c;
      };
      const close = x.close.bind(x);
      x.close = async (...a) => {
        await Promise.all(x.contexts().flatMap((c) => c.pages()).map((p) => flush(p).catch(() => {})));
        return close(...a);
      };
      for (const c of x.contexts()) context(c);
    } else {
      context(x);
    }
    return x;
  }

  function patch(core) {
    if (!core || !core.chromium || patchedCore.has(core)) return;
    patchedCore.add(core);
    for (const method of ['launch', 'launchPersistentContext', 'connectOverCDP', 'connect']) {
      const orig = core.chromium[method];
      if (typeof orig !== 'function') continue;
      core.chromium[method] = async function (...a) {
        return watch(await orig.apply(this, a));
      };
    }
    note('patched playwright-core in ' + process.pid + ' ' + (process.argv[1] || ''));
  }

  const Module = require('module');
  const patchedCore = new WeakSet();
  const load = Module.prototype.require;
  Module.prototype.require = function (id) {
    const exported = load.apply(this, arguments);
    if (id === 'playwright-core') {
      try {
        patch(exported);
      } catch (e) {
        note('patch: ' + e.message);
      }
    }
    return exported;
  };
  process.on('exit', () => {
    for (const st of state.values()) {
      if (!st.done) {
        st.done = true;
        try {
          write({ spec: st.spec, partial: true, scripts: [] });
        } catch (e) {
          continue;
        }
      }
    }
  });
}

function note() {}
