import { html, raw, api, icon, min, delta, ago, runLink, status, empty } from '../app.js';

const CSS = raw('<link rel="stylesheet" href="css/prs.css">');
export const branchHref = b => '#/pr/' + b.split('/').map(encodeURIComponent).join('/');

export async function render() {
  const d = await api('prs');
  const head = html`<header><div class="crumb">Pull requests</div><h1>Branches against ${d.default_branch}</h1>
<p class="muted">No GitHub here: a branch other than ${d.default_branch} that has runs stands in for a pull request.</p></header>`;
  if (!d.branches.length) {
    return { title: 'Pull requests', html: html`${CSS}${head}${empty('No branch runs yet', `Run vtc from a branch other than \`${d.default_branch}\` and it appears here with its runs compared to ${d.default_branch}.`)}` };
  }
  const row = b => html`<tr>
<td><a class="num" href="${branchHref(b.branch)}">${b.branch}</a>${b.subject ? html`<p class="small muted subject">${b.subject}</p>` : ''}</td>
<td>${runLink(b.run)} <span class="muted small">${ago(b.start)}</span></td>
<td>${status(b.status)}</td>
<td class="num nowrap">${min(b.wall_ms)}${b.base_median_ms ? html` <span class="muted small">${delta(b.wall_ms - b.base_median_ms)} vs ${min(b.base_median_ms)}</span>` : ''}</td>
<td class="num nowrap">${b.base_run ? html`<span class="lime">+${b.added}</span> <span class="red">−${b.removed}</span>` : html`<span class="muted">${b.tests}</span>`}</td>
<td class="num">${b.runs}</td></tr>`;
  return { title: 'Pull requests', html: html`${CSS}${head}<section class="card flush"><table class="t prs"><thead><tr><th>Branch</th><th>Latest run</th><th>Status</th><th>Wall vs ${d.default_branch} median</th><th>Tests vs ${d.default_branch}</th><th>Runs</th></tr></thead><tbody>${d.branches.map(row)}</tbody></table></section>
<p class="small muted">Tests compare names on the branch's latest run with the latest run on ${d.default_branch} of the same gate.</p>` };
}
