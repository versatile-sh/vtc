import { createRequire } from "node:module";
import { readFileSync, writeFileSync } from "node:fs";
import { dirname, resolve } from "node:path";
import { fileURLToPath } from "node:url";

const require = createRequire(import.meta.url);
const opentype = require("opentype.js");
const here = dirname(fileURLToPath(import.meta.url));
const specPath = resolve(here, process.argv[2] ?? "architecture.json");
const outDir = resolve(here, process.argv[3] ?? "..");
const spec = JSON.parse(readFileSync(specPath, "utf8"));

const fontFile = require.resolve("@fontsource/jetbrains-mono/files/jetbrains-mono-latin-500-normal.woff");
const fb = readFileSync(fontFile);
const font = opentype.parse(fb.buffer.slice(fb.byteOffset, fb.byteOffset + fb.byteLength));
const UPM = font.unitsPerEm;
const ADV = font.charToGlyph("m").advanceWidth;

const THEMES = {
  dark: {
    bg: "#0e1116", card: "#131922", ink: "#f5f5f2", muted: "#9aa3b0", frame: "#2a3342", grid: "#ffffff", gridOp: 0.035,
    cat: { input: "#5cc8dc", plan: "#c6f432", run: "#f2b04a", store: "#a98bfa", proof: "#f4768f", out: "#9aa3b0" },
  },
  light: {
    bg: "#f5f5f2", card: "#ffffff", ink: "#0e1116", muted: "#505968", frame: "#c9ccd2", grid: "#0e1116", gridOp: 0.05,
    cat: { input: "#0a6a7e", plan: "#506b05", run: "#955700", store: "#6a45d3", proof: "#bf2e4b", out: "#505968" },
  },
};
const CAT_LABEL = { input: "Input", plan: "Plan", run: "Run", store: "Store", proof: "Proof", out: "Output", ...(spec.catLabels ?? {}) };

const lum = (hex) => {
  const c = [1, 3, 5].map((i) => parseInt(hex.slice(i, i + 2), 16) / 255).map((v) => (v <= 0.03928 ? v / 12.92 : ((v + 0.055) / 1.055) ** 2.4));
  return 0.2126 * c[0] + 0.7152 * c[1] + 0.0722 * c[2];
};
const contrast = (a, b) => {
  const [x, y] = [lum(a), lum(b)].sort((p, q) => q - p);
  return (x + 0.05) / (y + 0.05);
};
const need = (name, a, b, min) => {
  const c = contrast(a, b);
  if (c < min) throw new Error(`contrast ${name} ${a} on ${b} is ${c.toFixed(2)}, needs ${min}`);
  return c;
};

const glyphs = new Map();
const glyphId = (ch) => {
  const code = ch.codePointAt(0);
  if (!glyphs.has(code)) {
    const g = font.charToGlyph(ch);
    if (g.index === 0) throw new Error(`font has no glyph for ${JSON.stringify(ch)}`);
    glyphs.set(code, g.getPath(0, 0, UPM).toPathData(0));
  }
  return `g${code.toString(16)}`;
};
const textWidth = (s, size) => ([...s].length * ADV * size) / UPM;
const fit = (s, size, max, what) => {
  const w = textWidth(s, size);
  if (w > max) throw new Error(`${what} "${s}" is ${w.toFixed(0)}px, box allows ${max.toFixed(0)}px`);
  return s;
};
const r = (n) => Math.round(n * 10) / 10;
const text = (s, x, y, size, fill, anchor = "start") => {
  const w = textWidth(s, size);
  const x0 = anchor === "middle" ? x - w / 2 : anchor === "end" ? x - w : x;
  const uses = [...s].map((ch, i) => (ch === " " ? "" : `<use href="#${glyphId(ch)}" x="${i * ADV}"/>`)).join("");
  return `<g transform="translate(${r(x0)} ${r(y)}) scale(${r(size / UPM * 1000) / 1000})" fill="${fill}">${uses}</g>`;
};

const L = {
  W: 1280, nodeW: 226, nodeH: 64, colGap: 78, groupTop: 28, groupBot: 14, rowGap: 46, top: 132,
  titleSize: 17, subSize: 12.5, labelSize: 12, groupSize: 11,
};
const cols = spec.cols ?? 4;
const rows = spec.rows;
L.x0 = (L.W - (cols * L.nodeW + (cols - 1) * L.colGap)) / 2;
L.pitch = L.groupTop + L.nodeH + L.groupBot + L.rowGap;
const gapHalf = (L.pitch - L.nodeH) / 2;

const segHitsRectEarly = (a, b) => a.x < b.x + b.w && b.x < a.x + a.w && a.y < b.y + b.h && b.y < a.y + a.h;
const nodes = new Map();
for (const n of spec.nodes) {
  if (nodes.has(n.id)) throw new Error(`duplicate node ${n.id}`);
  const [c, rw] = n.at;
  const span = n.span ?? 1;
  nodes.set(n.id, { ...n, x: L.x0 + c * (L.nodeW + L.colGap), y: L.top + rw * L.pitch + L.groupTop, w: span * L.nodeW + (span - 1) * L.colGap, h: L.nodeH });
}
for (const a of nodes.values()) for (const b of nodes.values()) if (a !== b && segHitsRectEarly(a, b)) throw new Error(`nodes ${a.id} and ${b.id} overlap`);

const port = (n, side, d = 0) => {
  if (side === "right") return { x: n.x + n.w, y: n.y + n.h / 2 + d, dir: [1, 0] };
  if (side === "left") return { x: n.x, y: n.y + n.h / 2 + d, dir: [-1, 0] };
  if (side === "top") return { x: n.x + n.w / 2 + d, y: n.y, dir: [0, -1] };
  if (side === "bottom") return { x: n.x + n.w / 2 + d, y: n.y + n.h, dir: [0, 1] };
  throw new Error(`bad side ${side}`);
};
const autoSide = (a, b) => {
  if (a.at[1] === b.at[1]) return a.at[0] < b.at[0] ? ["right", "left"] : ["left", "right"];
  if (a.at[0] === b.at[0]) return a.at[1] < b.at[1] ? ["bottom", "top"] : ["top", "bottom"];
  throw new Error(`edge ${a.id} to ${b.id} needs explicit sides`);
};

const route = (e) => {
  const a = nodes.get(e.from);
  const b = nodes.get(e.to);
  if (!a || !b) throw new Error(`edge ${e.from}->${e.to} names an unknown node`);
  const [sa, sb] = e.sides ?? autoSide(a, b);
  const S = port(a, sa, e.dx0 ?? e.dy0 ?? 0);
  const E = port(b, sb, e.dx1 ?? e.dy1 ?? 0);
  const hS = S.dir[0] !== 0;
  const hE = E.dir[0] !== 0;
  const pts = [[S.x, S.y]];
  if (hS && hE) {
    if (Math.abs(S.y - E.y) > 0.01) {
      const mx = e.mid ?? (S.dir[0] === E.dir[0] ? (S.dir[0] > 0 ? Math.max(S.x, E.x) + gapHalf : Math.min(S.x, E.x) - gapHalf) : (S.x + E.x) / 2);
      pts.push([mx, S.y], [mx, E.y]);
    }
  } else if (!hS && !hE) {
    if (Math.abs(S.x - E.x) > 0.01) {
      const my = e.mid ?? (S.dir[1] === E.dir[1] ? (S.dir[1] > 0 ? Math.max(S.y, E.y) + gapHalf : Math.min(S.y, E.y) - gapHalf) : (S.y + E.y) / 2);
      pts.push([S.x, my], [E.x, my]);
    }
  } else if (hS) pts.push([E.x, S.y]);
  else pts.push([S.x, E.y]);
  pts.push([E.x, E.y]);
  return { a, b, pts };
};

const segHitsRect = (p, q, rc, pad = 0) => {
  const x1 = Math.min(p[0], q[0]), x2 = Math.max(p[0], q[0]), y1 = Math.min(p[1], q[1]), y2 = Math.max(p[1], q[1]);
  return x2 > rc.x + pad && x1 < rc.x + rc.w - pad && y2 > rc.y + pad && y1 < rc.y + rc.h - pad;
};

const edges = spec.edges.map((e) => {
  const rt = route(e);
  const cat = e.cat ?? rt.a.cat;
  for (let i = 0; i < rt.pts.length - 1; i++)
    for (const n of nodes.values()) if (segHitsRect(rt.pts[i], rt.pts[i + 1], n, 1.5)) throw new Error(`edge ${e.from}->${e.to} crosses node ${n.id}`);
  let best = 0, bl = -1;
  for (let i = 0; i < rt.pts.length - 1; i++) {
    const len = Math.abs(rt.pts[i][0] - rt.pts[i + 1][0]) + Math.abs(rt.pts[i][1] - rt.pts[i + 1][1]);
    if (len > bl) { bl = len; best = i; }
  }
  if (e.seg !== undefined) best = e.seg;
  const p = rt.pts[best], q = rt.pts[best + 1];
  const t = e.t ?? 0.5;
  const horiz = Math.abs(q[1] - p[1]) < 0.01;
  const lx = p[0] + (q[0] - p[0]) * t + (horiz ? 0 : e.lofs ?? 0), ly = p[1] + (q[1] - p[1]) * t + (horiz ? e.lofs ?? 0 : 0);
  const lw = e.label ? textWidth(e.label, L.labelSize) + 14 : 0;
  const lbox = e.label ? { x: lx - lw / 2, y: ly - 9.5, w: lw, h: 19 } : null;
  return { ...e, cat, pts: rt.pts, lbox, lx, ly };
});
for (const e of edges) {
  if (!e.lbox) continue;
  for (const n of nodes.values()) if (segHitsRect([e.lbox.x, e.lbox.y], [e.lbox.x + e.lbox.w, e.lbox.y + e.lbox.h], n, 0)) throw new Error(`label "${e.label}" covers node ${n.id}`);
  for (const f of edges) if (f !== e && f.lbox && segHitsRect([e.lbox.x, e.lbox.y], [e.lbox.x + e.lbox.w, e.lbox.y + e.lbox.h], f.lbox, -2)) throw new Error(`label "${e.label}" overlaps "${f.label}"`);
}

const groups = (spec.groups ?? []).map((g) => {
  const [c0, r0] = g.from, [c1, r1] = g.to;
  const x = L.x0 + c0 * (L.nodeW + L.colGap) - 14;
  const y = L.top + r0 * L.pitch;
  const w = (c1 - c0) * (L.nodeW + L.colGap) + L.nodeW + 28;
  const h = (r1 - r0) * L.pitch + L.groupTop + L.nodeH + L.groupBot;
  return { ...g, x, y, w, h };
});

for (const g of groups) {
  const lb = { x: g.x + 14, y: g.y + 8, w: textWidth(g.label, L.groupSize) + 6, h: 16 };
  for (const e of edges) for (let i = 0; i < e.pts.length - 1; i++) if (segHitsRect(e.pts[i], e.pts[i + 1], lb, 0)) throw new Error(`group label "${g.label}" is crossed by edge ${e.from}->${e.to}`);
}

const counts = {};
for (const n of spec.nodes) counts[n.cat] = (counts[n.cat] ?? 0) + 1;

const cardsY = L.top + rows * L.pitch - L.rowGap + 78;
const cardH = 128;
const H = cardsY + cardH + 40;

const build = (name) => {
  const t = THEMES[name];
  glyphs.clear();
  const out = [];
  const cats = Object.keys(counts);
  for (const c of cats) need(`${name} ${c} stroke`, t.cat[c], t.bg, 3);
  need(`${name} ink`, t.ink, t.card, 7);
  need(`${name} muted on card`, t.muted, t.card, 4.5);
  need(`${name} muted on bg`, t.muted, t.bg, 4.5);
  for (const c of cats) need(`${name} ${c} on card`, t.cat[c], t.card, 3);

  out.push(`<rect width="${L.W}" height="${H}" rx="14" fill="${t.bg}"/>`);
  out.push(`<rect width="${L.W}" height="${H}" rx="14" fill="url(#grid)"/>`);
  out.push(`<rect x="16" y="16" width="${L.W - 32}" height="${H - 32}" rx="12" fill="none" stroke="${t.frame}" stroke-width="1.2"/>`);
  const br = (x, y, sx, sy) => `<path d="M${x} ${y + sy * 22}V${y}H${x + sx * 22}" fill="none" stroke="${t.cat.plan}" stroke-width="2" stroke-linecap="round"/>`;
  out.push(br(32, 32, 1, 1), br(L.W - 32, 32, -1, 1), br(32, H - 32, 1, -1), br(L.W - 32, H - 32, -1, -1));

  out.push(`<path d="M52 53l7-7 7 7-7 7z" fill="none" stroke="${t.cat.plan}" stroke-width="1.8" stroke-linejoin="round"/>`);
  const title = fit(spec.title, 24, 700, "title");
  out.push(text(title, 78, 61, 24, t.ink));
  const tagW = textWidth(spec.tag, 11) + 22;
  const tagX = 78 + textWidth(title, 24) + 22;
  out.push(`<rect x="${r(tagX)}" y="43" width="${r(tagW)}" height="24" rx="5" fill="none" stroke="${t.cat.plan}" stroke-width="1.2"/>`);
  out.push(text(spec.tag, tagX + 11, 59, 11, t.cat.plan));
  out.push(text(fit(spec.subtitle, 13, L.W - 140, "subtitle"), 52, 96, 13, t.muted));

  for (const g of groups) {
    out.push(`<rect x="${g.x}" y="${g.y}" width="${g.w}" height="${g.h}" rx="12" fill="${t.cat[g.cat]}" fill-opacity="0.04" stroke="${t.cat[g.cat]}" stroke-opacity="0.7" stroke-width="1.3" stroke-dasharray="7 5"/>`);
    out.push(text(g.label.toUpperCase(), g.x + 14, g.y + 19, L.groupSize, t.cat[g.cat]));
  }
  for (const c of cats) {
    out.push(`<marker id="m-${c}" viewBox="0 0 10 10" refX="9" refY="5" markerWidth="9" markerHeight="9" markerUnits="userSpaceOnUse" orient="auto-start-reverse"><path d="M0 1L10 5L0 9z" fill="${t.cat[c]}"/></marker>`);
  }
  for (const e of edges) {
    const d = e.pts.map((p, i) => `${i ? "L" : "M"}${r(p[0])} ${r(p[1])}`).join("");
    out.push(`<path d="${d}" fill="none" stroke="${t.cat[e.cat]}" stroke-width="1.7" ${e.dashed ? 'stroke-dasharray="6 5"' : ""} stroke-linejoin="round" marker-end="url(#m-${e.cat})" ${e.both ? `marker-start="url(#m-${e.cat})"` : ""}/>`);
  }
  for (const n of nodes.values()) {
    out.push(`<rect x="${r(n.x)}" y="${r(n.y)}" width="${n.w}" height="${n.h}" rx="10" fill="${t.card}" stroke="${t.cat[n.cat]}" stroke-width="1.7" ${n.dashed ? 'stroke-dasharray="6 4"' : ""}/>`);
    out.push(`<rect x="${r(n.x + 14)}" y="${r(n.y + 15)}" width="8" height="8" rx="2" fill="${t.cat[n.cat]}"/>`);
    out.push(text(fit(n.title, L.titleSize, n.w - 54, "node title"), n.x + 30, n.y + 25, L.titleSize, t.ink));
    out.push(text(fit(n.sub, L.subSize, n.w - 28, "node sub"), n.x + 14, n.y + 49, L.subSize, t.muted));
  }
  for (const e of edges) {
    if (!e.lbox) continue;
    need(`${name} edge label ${e.label}`, t.cat[e.cat], t.bg, 4.5);
    out.push(`<rect x="${r(e.lbox.x)}" y="${r(e.lbox.y)}" width="${r(e.lbox.w)}" height="${e.lbox.h}" rx="5" fill="${t.bg}" stroke="${t.cat[e.cat]}" stroke-width="1"/>`);
    out.push(text(e.label, e.lx, e.ly + 4.2, L.labelSize, t.cat[e.cat], "middle"));
  }

  const ly = cardsY - 54;
  out.push(text("LEGEND", 52, ly + 4, 11, t.muted));
  let lx = 130;
  for (const c of cats) {
    const lab = `${CAT_LABEL[c]}  ${counts[c]}`;
    const w = textWidth(lab, 12) + 40;
    out.push(`<rect x="${lx}" y="${ly - 14}" width="${r(w)}" height="26" rx="6" fill="${t.card}" stroke="${t.cat[c]}" stroke-width="1.4"/>`);
    out.push(`<rect x="${lx + 11}" y="${ly - 5}" width="8" height="8" rx="2" fill="${t.cat[c]}"/>`);
    out.push(text(lab, lx + 28, ly + 4, 12, t.ink));
    lx += w + 12;
  }
  out.push(text("solid: data flow    dashed: optional or replayed", L.W - 52, ly + 4, 11, t.muted, "end"));

  const cw = (L.W - 104 - 2 * 20) / 3;
  spec.cards.forEach((cd, i) => {
    const x = 52 + i * (cw + 20);
    out.push(`<rect x="${r(x)}" y="${cardsY}" width="${r(cw)}" height="${cardH}" rx="10" fill="${t.card}" stroke="${t.frame}" stroke-width="1.2"/>`);
    out.push(`<rect x="${r(x + 18)}" y="${cardsY}" width="46" height="3" rx="1.5" fill="${t.cat[cd.cat]}"/>`);
    out.push(`<rect x="${r(x + 18)}" y="${cardsY + 24}" width="8" height="8" rx="2" fill="${t.cat[cd.cat]}"/>`);
    out.push(text(fit(cd.title, 15, cw - 70, "card title"), x + 34, cardsY + 33, 15, t.ink));
    cd.lines.forEach((ln, j) => {
      out.push(`<rect x="${r(x + 20)}" y="${cardsY + 56 + j * 24}" width="4" height="4" rx="1" fill="${t.cat[cd.cat]}"/>`);
      out.push(text(fit(ln, 12, cw - 56, "card line"), x + 34, cardsY + 62 + j * 24, 12, t.muted));
    });
  });

  const defs = [...glyphs].map(([code, d]) => `<path id="g${code.toString(16)}" d="${d}"/>`).join("");
  const pattern = `<pattern id="grid" width="28" height="28" patternUnits="userSpaceOnUse"><path d="M28 0H0V28" fill="none" stroke="${t.grid}" stroke-opacity="${t.gridOp}" stroke-width="1"/></pattern>`;
  return `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 ${L.W} ${H}" width="${L.W}" height="${H}" role="img" aria-label="${spec.alt.replace(/"/g, "&quot;")}"><title>${spec.alt.replace(/&/g, "&amp;").replace(/</g, "&lt;")}</title><defs>${pattern}${defs}</defs>${out.join("")}</svg>\n`;
};

for (const name of ["dark", "light"]) {
  const svg = build(name);
  writeFileSync(resolve(outDir, `diagram-architecture-${name}.svg`), svg);
  console.log(`diagram-architecture-${name}.svg ${(svg.length / 1024).toFixed(1)} KB, ${spec.nodes.length} nodes, ${spec.edges.length} edges`);
}
