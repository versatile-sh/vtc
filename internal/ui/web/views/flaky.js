import { html, raw, icon, api, min, day, runLink, commitLink, dialog, promptCard, rememberPrompt } from '../app.js';

const runs = list => list.length ? list.map(n => runLink(n)) : 'none';

function pick(it, i, on) {
  const retry = it.retry_passed + it.retry_failed ? `${it.retry_passed} / ${it.retry_failed}` : '–';
  return html`<a class="pick" id="pick-${i}" data-pick="${i}" href="#/flaky?name=${encodeURIComponent(it.name)}" ${on ? html`aria-current="true"` : ''}><strong class="num">${it.test}</strong><span class="num amber">${it.failed} / ${it.runs}</span><span class="num">${retry}</span></a>`;
}

function evidence(it, i) {
  const same = it.same_commit.map(c => html`<li>${commitLink(c.commit)}: ${c.failed.length ? html`failed in ${runs(c.failed)}` : ''}${c.retried.length ? html`${c.failed.length ? ', ' : ''}retried in ${runs(c.retried)}` : ''}${c.passed.length ? html`, passed in ${runs(c.passed)}` : ''}</li>`);
  return dialog(`ev-${i}`, html`Go · ${it.package}`, it.test, html`<p>Failed in ${it.failed} of ${it.runs} runs of one tree${it.source ? ` (${it.source})` : ''}${it.label ? ` · ${it.label}` : ''}.</p>
<p class="mt">Seen in ${it.seen} saved ${it.seen === 1 ? 'run' : 'runs'}. Failed in ${runs(it.failed_runs)}. Passed after a retry in ${runs(it.retried_runs)}.</p>
<p class="mt">Reruns alone: ${it.retry_passed} passed, ${it.retry_failed} failed.</p>
${same.length ? html`<p class="mt">Same commit, different result</p><ul class="small">${same}</ul>` : html`<p class="mt small muted">No commit has both a failing and a passing run in the saved records.</p>`}
<div class="row mt"><a class="btn" href="#/test?name=${encodeURIComponent(it.name)}">Test history</a></div>`);
}

function head(it) {
  return html`<div class="between"><h2 class="num">${it.test}</h2>${it.finding ? html`<a class="inline" href="#/insights/${it.finding}">Finding ${it.finding}</a>` : ''}</div>
<div class="between mt4 muted"><span>${it.package}${it.label ? ' · ' + it.label : ''}</span><span>${it.first_run ? html`First seen ${day(it.first_seen)} · ${runLink(it.first_run)}` : 'Not in the saved runs'}</span></div>`;
}

function foot(it, i) {
  return html`<a href="#" data-open="ev-${i}">Test evidence</a><span class="muted">${it.retry_ms ? `${min(it.retry_ms)} of test time in runs that failed or retried` : 'No retry time recorded'}</span><a href="#/test?name=${encodeURIComponent(it.name)}">Test history</a>`;
}

function pane(it, i, on) {
  let body;
  if (it.prompt) {
    rememberPrompt(it.prompt);
    body = promptCard(it.prompt, { head: head(it), foot: foot(it, i) });
  } else {
    body = html`<article class="card paper"><div class="headnote">${head(it)}</div><div class="pad stack"><p class="body">No open finding for this test yet. vtc names it flaky from its history, and the prompt appears when a saved run shows it failing.</p><p class="small muted">Failed in ${runs(it.failed_runs)}. Retried in ${runs(it.retried_runs)}.</p></div><div class="paperfoot">${foot(it, i)}</div></article>`;
  }
  return html`<div data-pane="${i}" ${on ? '' : html`hidden`}>${body}</div>`;
}

export async function render(route) {
  const doc = await api('flaky');
  const link = '<link rel="stylesheet" href="css/flaky.css">';
  const header = html`<header><div class="between"><div class="crumb">Tests &nbsp;/&nbsp; All branches</div>${doc.new_7d ? html`<span class="inline amber">${icon('flaky')}${doc.new_7d} new in 7 days</span>` : ''}</div>
<h1>${doc.count} flaky ${doc.count === 1 ? 'test' : 'tests'}</h1><p class="muted">Select a test for its prompt. Counts come from vtc flaky: runs of one tree that failed and passed.</p></header>`;
  if (!doc.items.length) {
    return { title: 'Flaky', html: html`${raw(link)}${header}<section class="card"><div class="stack"><h2>No flaky tests</h2><p class="body muted">No test failed and passed on the same tree in the saved runs.</p></div></section>` };
  }
  const want = doc.items.findIndex(it => it.name === route.query.get('name'));
  const sel = Math.max(0, want);
  return {
    title: 'Flaky',
    html: html`${raw(link)}${header}<div class="workspace tasklist"><div class="stack"><div class="card flush"><div class="pick labels muted" aria-hidden="true"><span style="text-align:left">Test</span><span>First try<br>Failed / ran</span><span>Retry<br>Pass / fail</span></div>
<nav aria-label="Flaky tests">${doc.items.map((it, i) => pick(it, i, i === sel))}</nav></div></div>
<div aria-live="polite">${doc.items.map((it, i) => pane(it, i, i === sel))}</div></div>${doc.items.map(evidence)}`,
    mount(root) {
      root.querySelector('nav')?.addEventListener('click', e => {
        const a = e.target.closest('.pick');
        if (!a) return;
        e.preventDefault();
        root.querySelectorAll('.pick[data-pick]').forEach(p => p === a ? p.setAttribute('aria-current', 'true') : p.removeAttribute('aria-current'));
        root.querySelectorAll('[data-pane]').forEach(p => { p.hidden = p.dataset.pane !== a.dataset.pick; });
        history.replaceState(null, '', a.getAttribute('href'));
      });
    },
  };
}
