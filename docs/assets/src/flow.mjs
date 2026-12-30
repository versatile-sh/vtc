const DESK = { w: 1200, m: 48, says: 46, lede: 18, title: 20, sub: 16, zone: 17, pad: 16, gap: 44, rows: 48, lane: 52 };
const PHONE = { w: 640, m: 28, says: 46, lede: 25, title: 28, sub: 23, zone: 21, pad: 22, gap: 0, rows: 44, lane: 24 };

const corners = (x, y, w, h, round) =>
  `M${x + round} ${y}H${x + w - round}A${round} ${round} 0 0 1 ${x + w} ${y + round}V${y + h - round}A${round} ${round} 0 0 1 ${x + w - round} ${y + h}H${x + round * 0.3}A${round * 0.3} ${round * 0.3} 0 0 1 ${x} ${y + h - round * 0.3}V${y + round}A${round} ${round} 0 0 1 ${x + round} ${y}Z`;

/**
 * Draws the system of a project as rows of boxes, with one bar for the thing that everything passes, dashed zones for
 * who owns what, and arrows that only go straight or turn once.
 */
export const flow = (kit, t, d, phone) => {
  const { F, text, width, wrap, fit, r, icon } = kit;
  const g = phone ? PHONE : DESK;
  const bad = (message) => {
    throw new Error(`diagram "${d.slug}": ${message}`);
  };
  const [lead, last] = Array.isArray(d.says) ? d.says : bad('"says" is [lead, last words]; the last words get the stroke');
  const all = d.rows.flatMap((row) => row.nodes ?? [row.bar]);
  if (d.rows.filter((row) => row.bar).length !== 1) bad("a flow has exactly one bar: the thing that everything passes");
  if (all.length < 5 || all.length > 13 || d.rows.length > 5) bad(`${all.length} boxes in ${d.rows.length} rows; 5 to 13 boxes and at most 5 rows`);
  if (d.rows.some((row) => row.nodes?.length > 4)) bad("a row has at most 4 boxes");
  const ids = new Set(all.map((n) => n.id));
  if (ids.size !== all.length) bad("every box needs an id of its own");
  for (const e of d.edges) for (const end of [e.from, e.to]) if (!ids.has(end)) bad(`an edge names "${end}", which is no box`);
  const zones = (d.zones ?? []).map((z) => ({ ...z, rows: z.rows ?? null }));
  const zoneOfRow = (i) => zones.find((z) => z.rows && i >= z.rows[0] && i <= z.rows[1]);
  const zoneOfNode = (id) => zones.find((z) => z.nodes?.includes(id));
  const rowOf = new Map(d.rows.flatMap((row, i) => (row.nodes ?? [row.bar]).map((n, k) => [n.id, { i, k }])));

  const under = [];
  const lines = [];
  const boxes = [];
  const at = new Map();
  const path = (dd, color, dash, w = 1.8) => `<path d="${dd}" fill="none" stroke="${color}" stroke-width="${w}" stroke-linejoin="round"${dash ? ' stroke-dasharray="5 4"' : ""}/>`;
  const region = (x, y, w, h, label) => {
    under.push(`<path d="${corners(r(x), r(y), r(w), r(h), 22)}" fill="none" stroke="${t.muted}" stroke-dasharray="5 5"/>`);
    under.push(text(F.strong, fit(F.strong, label, g.zone, w - 40, "zone"), x + 20, y + g.zone * 1.75, g.zone, t.muted));
  };
  const arrow = (points, dash) => {
    const [x2, y2] = points.at(-1);
    const [x1, y1] = points.at(-2);
    const a = Math.atan2(y2 - y1, x2 - x1);
    const [bx, by] = [x2 - Math.cos(a) * 9, y2 - Math.sin(a) * 9];
    const [px, py] = [Math.sin(a) * 5, -Math.cos(a) * 5];
    lines.push(path([...points.slice(0, -1), [bx, by]].map(([x, y], i) => `${i ? "L" : "M"}${r(x)} ${r(y)}`).join(""), t.muted, dash));
    lines.push(`<path d="M${r(x2)} ${r(y2)}L${r(bx + px)} ${r(by + py)}L${r(bx - px)} ${r(by - py)}Z" fill="${t.muted}"/>`);
  };

  const subLines = (n, w) => (n.sub ? wrap(F.words, n.sub, g.sub, w - 2 * g.pad, `box "${n.id}"`) : []);
  const heightOf = (n, w) => {
    const count = subLines(n, w).length;
    if (count > 3) bad(`box "${n.id}": its sentence needs ${count} lines; at most 3`);
    return Math.round(count ? g.title * 2.6 + count * g.sub * 1.42 + 4 : g.title * 2.8);
  };
  const node = (n, x, y, w, h) => {
    const tone = { plain: [t.box, t.edge ?? t.line, t.muted, t.ink, t.soft ?? t.ink], accent: [t.wash ?? t.box, t.stroke ?? t.accent, t.ink, t.ink, t.soft ?? t.ink], strong: [t.block ?? t.ink, t.block ?? t.ink, t.onBlock ?? t.bg, t.onBlock ?? t.bg, t.onBlock ?? t.bg] }[n.tone ?? "plain"];
    if (!tone) bad(`box "${n.id}": tone is plain, accent or strong`);
    const [fill, stroke, mark, ink, ink2] = tone;
    at.set(n.id, { x, y, w, h });
    const sub = subLines(n, w);
    const base = sub.length ? y + g.title * 1.65 : y + h / 2 + g.title * 0.35;
    const size = g.title * 1.15;
    boxes.push(`<path d="${corners(r(x), r(y), r(w), r(h), 14)}" fill="${fill}" stroke="${stroke}"/>`);
    boxes.push(icon(n.icon ?? bad(`box "${n.id}" needs an icon`), x + g.pad, base - size * 0.8, size, mark));
    const face = n.code ? F.code : F.strong;
    boxes.push(text(face, fit(face, n.title, g.title, w - g.pad * 2 - size - 10, `title of "${n.id}"`), x + g.pad + size + 10, base, g.title, ink));
    sub.forEach((line, i) => boxes.push(text(F.words, line, x + g.pad, base + g.sub * 1.7 + i * g.sub * 1.42, g.sub, ink2)));
  };
  const bar = (n, x, y, w) => {
    const [fill, ink] = [t.fill ?? t.accent, t.onFill ?? "#111113"];
    const big = g.title * 1.2;
    const rows = [];
    const notes = n.notes ?? [];
    const joined = notes.join("  ·  ");
    const name = width(F.code, n.title, big) + (n.sub ? 18 + width(F.strong, n.sub, g.title) : 0);
    const wide = 66 + name + 40 + width(F.words, joined, g.sub + 1) + 20 <= w;
    if (!wide) rows.push(...(phone ? notes : wrap(F.words, joined, g.sub + 1, w - 86, `bar "${n.id}"`)));
    const h = Math.round(64 * (phone ? 1.15 : 1) + rows.length * g.sub * 1.5);
    const base = y + (phone ? 48 : 41);
    boxes.push(`<path d="${corners(r(x), r(y), r(w), h, 18)}" fill="${fill}"/>`, icon(n.icon ?? bad("the bar needs an icon"), x + 18, base - big * 1.05, big * 1.4, ink));
    const tx = x + 28 + big * 1.4;
    boxes.push(text(F.code, fit(F.code, n.title, big, w - 86, "bar title"), tx, base, big, ink));
    if (n.sub) {
      if (phone && tx + name > x + w - 16) rows.unshift(n.sub);
      else boxes.push(text(F.strong, n.sub, tx + width(F.code, n.title, big) + 18, base - 1, g.title, ink));
    }
    if (wide && joined) boxes.push(text(F.words, joined, x + w - 20 - width(F.words, joined, g.sub + 1), base - 2, g.sub + 1, ink));
    rows.forEach((line, i) => boxes.push(text(F.words, fit(F.words, line, g.sub, w - 60, "bar note"), tx, base + g.sub * 1.6 + i * g.sub * 1.5, g.sub, ink)));
    const full = Math.round(h + (phone && n.sub && rows[0] === n.sub ? g.sub * 1.5 : 0));
    if (full !== h) boxes[boxes.findLastIndex((b) => b.includes(`fill="${fill}"`))] = `<path d="${corners(r(x), r(y), r(w), full, 18)}" fill="${fill}"/>`;
    at.set(n.id, { x, y, w, h: full, bar: true });
    return full;
  };

  let y = phone ? 66 : 78;
  const strokeAt = (x, yy, w) => under.push(`<rect x="${r(x)}" y="${r(yy + 14)}" width="${r(w)}" height="6" fill="${t.stroke ?? t.accent}"/>`);
  if (width(F.title, lead + last, g.says) <= g.w - 2 * g.m) {
    const lw = width(F.title, lead, g.says);
    under.push(text(F.title, lead, g.m, y, g.says, t.ink), text(F.title, last, g.m + lw, y, g.says, t.ink));
    strokeAt(g.m + lw, y, width(F.title, last, g.says));
  } else {
    for (const line of wrap(F.title, lead.trim(), g.says, g.w - 2 * g.m, "says")) {
      under.push(text(F.title, line, g.m, y, g.says, t.ink));
      y += g.says * 1.16;
    }
    under.push(text(F.title, fit(F.title, last, g.says, g.w - 2 * g.m, "the last words"), g.m, y, g.says, t.ink));
    strokeAt(g.m, y, width(F.title, last, g.says));
  }
  y += 60;
  for (const line of wrap(F.words, d.lede ?? bad('"lede" is required, one or two sentences'), g.lede, phone ? g.w - 2 * g.m : 860, "lede")) {
    under.push(text(F.words, line, g.m, y, g.lede, t.soft ?? t.ink));
    y += g.lede * 1.55;
  }
  y += 4;

  const backs = d.edges.filter((e) => rowOf.get(e.to).i < rowOf.get(e.from).i && rowOf.get(e.from).i - rowOf.get(e.to).i > 1);
  if (backs.length > 1) bad("one way back at most");
  if (backs[0] && (rowOf.get(backs[0].from).k || rowOf.get(backs[0].to).k)) bad("the way back runs at the left: it starts and ends at the first box of a row");
  const zoneTop = new Map();
  const bands = [];
  d.rows.forEach((row, i) => {
    const zone = zoneOfRow(i);
    const opens = zone && zone.rows[0] === i;
    const inner = row.nodes?.some((n) => zoneOfNode(n.id));
    if (opens) {
      zoneTop.set(zone, y);
      y += g.zone * 2.8;
    }
    if (inner) y += g.zone * 2.3;
    const lane = zone ? (backs.length && !phone ? g.lane : 24) : 0;
    const [x0, x1] = [g.m + lane, g.w - g.m - (zone ? 24 : 0)];
    const top = y;
    if (row.bar) y += bar(row.bar, x0, y, x1 - x0);
    else if (phone) {
      row.nodes.forEach((n, k) => {
        const own = zoneOfNode(n.id);
        const shift = own ? 20 : 0;
        const h = heightOf(n, x1 - x0 - 2 * shift);
        node(n, x0 + shift, y, x1 - x0 - 2 * shift, h);
        const next = row.nodes[k + 1];
        const joined = next && d.edges.some((e) => e.from === n.id && e.to === next.id);
        y += h + (next ? (joined ? g.rows : 14) : 0);
        if (next && own !== zoneOfNode(next.id)) y += 24;
      });
    } else {
      const gap = row.nodes.some((n, k) => row.nodes[k + 1] && d.edges.some((e) => [e.from, e.to].includes(n.id) && [e.from, e.to].includes(row.nodes[k + 1].id))) ? g.gap + (inner ? 10 : 0) : 18;
      const total = row.nodes.reduce((a, n) => a + (n.weight ?? 1), 0);
      const unit = (x1 - x0 - gap * (row.nodes.length - 1)) / total;
      const h = Math.max(...row.nodes.map((n) => heightOf(n, unit * (n.weight ?? 1))));
      let x = x0;
      for (const n of row.nodes) {
        const w = unit * (n.weight ?? 1);
        node(n, x, y, w, h);
        x += w + gap;
      }
      y += h;
    }
    const band = { top, bottom: y, out: y };
    if (inner) band.out = y += 20;
    if (zone && zone.rows[1] === i) {
      if (zone.note) {
        const [head, ...rest] = wrap(F.words, zone.note, g.sub, x1 - x0, "zone note");
        [head, ...rest].forEach((line, k) => under.push(text(F.words, line, x0, y + g.sub * 1.9 + k * g.sub * 1.4, g.sub, t.muted)));
        y += g.sub * (1.6 + rest.length * 1.4);
      }
      y += 24;
      region(g.m, zoneTop.get(zone), g.w - 2 * g.m, y - zoneTop.get(zone), zone.label);
      band.out = y;
    }
    band.start = opens ? zoneTop.get(zone) : inner ? top - g.zone * 2.3 : top;
    bands.push(band);
    y += zone && zone.rows[1] !== i ? g.rows : d.rows[i + 1] ? g.rows + 4 : 0;
  });
  for (const z of zones.filter((z) => z.nodes)) {
    const inside = z.nodes.map((id) => at.get(id) ?? bad(`zone "${z.label}" names "${id}", which is no box`));
    const left = Math.min(...inside.map((b) => b.x)) - 14;
    const top = Math.min(...inside.map((b) => b.y)) - g.zone * 2.3;
    region(left, top, Math.max(...inside.map((b) => b.x + b.w)) + 14 - left, Math.max(...inside.map((b) => b.y + b.h)) + 14 - top, z.label);
  }

  if (phone) {
    const order = all.map((n) => n.id);
    order.slice(1).forEach((id, k) => {
      const prev = order[k];
      const crosses = rowOf.get(prev).i !== rowOf.get(id).i;
      if (!crosses && !d.edges.some((e) => e.from === prev && e.to === id)) return;
      const [a, b] = [at.get(prev), at.get(id)];
      const left = zoneOfRow(rowOf.get(prev).i);
      const from = left?.note && crosses && left !== zoneOfRow(rowOf.get(id).i) ? bands[rowOf.get(prev).i].out : a.y + a.h;
      arrow([[g.w / 2, from], [g.w / 2, b.y - 4]]);
    });
    return kit.card(t, g.w, Math.round(y + 40), d.label, [...under, ...lines, ...boxes].join(""), d.kind);
  }

  const ports = new Map();
  const port = (id, side, other) => {
    const key = `${id}:${side}`;
    const list = ports.get(key) ?? ports.set(key, []).get(key);
    if (!list.includes(other)) list.push(other);
    return () => {
      const box = at.get(id);
      const sorted = [...list].sort((a, b) => at.get(a).x + at.get(a).w / 2 - at.get(b).x - at.get(b).w / 2);
      return box.x + (box.w * (sorted.indexOf(other) + 1)) / (sorted.length + 1);
    };
  };
  const turns = new Map();
  const later = [];
  for (const e of d.edges) {
    const [a, b] = [at.get(e.from), at.get(e.to)];
    const [ra, rb] = [rowOf.get(e.from), rowOf.get(e.to)];
    if (backs.includes(e)) {
      const lane = g.m + g.lane / 2;
      arrow([[a.x, a.y + a.h / 2], [lane, a.y + a.h / 2], [lane, b.y + b.h / 2], [b.x - 3, b.y + b.h / 2]], true);
    } else if (ra.i === rb.i) {
      if (Math.abs(ra.k - rb.k) !== 1) bad(`edge ${e.from} to ${e.to}: in one row only neighbours are joined`);
      const right = rb.k > ra.k;
      const mid = a.y + a.h / 2 + (d.edges.some((o) => o.from === e.to && o.to === e.from) ? (right ? -10 : 10) : 0);
      arrow([[right ? a.x + a.w : a.x, mid], [right ? b.x - 3 : b.x + b.w + 3, mid]], e.dash);
      if (e.label) bad(`edge ${e.from} to ${e.to}: a label only fits on an arrow between two rows`);
    } else {
      if (Math.abs(ra.i - rb.i) !== 1) bad(`edge ${e.from} to ${e.to} jumps over a row; only a dashed way back at the left may`);
      const down = rb.i > ra.i;
      const pa = port(e.from, down ? "bottom" : "top", e.to);
      const pb = port(e.to, down ? "top" : "bottom", e.from);
      later.push(() => {
        const both = d.edges.some((o) => o.from === e.to && o.to === e.from);
        const shift = both ? (down ? -24 : 24) : 0;
        const y1 = down ? a.y + a.h : a.y;
        const y2 = down ? b.y - 3 : b.y + b.h + 3;
        let [xa, xb] = [pa() + shift, pb() + shift];
        if (a.bar) xa = xb;
        else if (b.bar) xb = xa;
        else if (xa > b.x + 16 && xa < b.x + b.w - 16 && ports.get(`${e.to}:${down ? "top" : "bottom"}`).length === 1) xb = xa;
        if (Math.abs(xa - xb) < 1) arrow([[xa, y1], [xb, y2]], e.dash);
        else {
          const gap = Math.min(ra.i, rb.i);
          const n = turns.get(gap) ?? 0;
          turns.set(gap, n + 1);
          if (n > 1) bad(`too many arrows turn between rows ${gap + 1} and ${gap + 2}; put the boxes under what they follow`);
          const mid = (bands[gap].out + bands[gap + 1].start) / 2 + (n ? 10 : -2);
          arrow([[xa, y1], [xa, mid], [xb, mid], [xb, y2]], e.dash);
        }
        if (e.label) {
          const lw = width(F.words, e.label, g.sub);
          const right = xa + 14 + lw < g.w - g.m;
          lines.push(text(F.words, e.label, right ? xa + 14 : xa - 14 - lw, (y1 + y2) / 2 + g.sub * 0.35, g.sub, t.muted));
        }
      });
    }
  }
  later.forEach((draw) => draw());
  return kit.card(t, g.w, Math.round(y + 44), d.label, [...under, ...lines, ...boxes].join(""), d.kind);
};
