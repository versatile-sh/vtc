import { readFileSync } from "node:fs";

const ACCENTS = {
  lime: { fill: "#c6f432", stroke: "#a9dc12", wash: "#f8fde6", night: "#12160a", text: "#4a6a00", glow: "#c6f432", bar: "#c6f432" },
  violet: { fill: "#d9ccff", stroke: "#7044e0", wash: "#f8f5ff", night: "#110d1c", text: "#5b32c4", glow: "#b9a1ff", bar: "#cdbbff" },
  pink: { fill: "#ffc4d4", stroke: "#ff6d9b", wash: "#fff6f8", night: "#1b0d12", text: "#b3265a", glow: "#ff9dbb", bar: "#ff9dbb" },
};
const read = (path) => readFileSync(new URL(path, import.meta.url));
const spec = JSON.parse(read("readme.assets.json"));
const own = spec.clay ?? {};
const accent = ACCENTS[own.accent ?? "lime"];
if (!accent) throw new Error(`clay.accent must be one of ${Object.keys(ACCENTS).join(", ")}`);

/** The clay piece of a section, by a word of its slug. `clay.pieces` of readme.assets.json and the mascot of a section come first. */
const PIECES = [
  [/licen[sc]e/, "stamp"],
  [/hotplug|wired/, "plug"],
  [/agent|mcp|shard|split|join|ai-setup/, "chain"],
  [/card|see|picture/, "camera"],
  [/conduct|wrong|word/, "envelope"],
  [/add-a|modes|icon|features/, "toolbox"],
  [/contribut|adding|propos/, "pencil"],
  [/secur|public-safety|isolat|trust|rely/, "padlock"],
  [/install|first-minute|take-it/, "plug"],
  [/quick|start|clone|run-it|minute/, "key"],
  [/config|auth|policy|rule/, "dial"],
  [/develop|check|test/, "toolbox"],
  [/result|proof|proving|compar|differ|status|benchmark/, "scale"],
  [/how|architecture|parts|engine|mechan/, "gears"],
  [/usage|use|coming|deploy|other-ways/, "signpost"],
  [/release|time|speed/, "stopwatch"],
  [/doc|read|record|log|design/, "book"],
  [/sponsor|cost|price/, "coins"],
  [/what|overview|scope/, "magnifier"],
];
const mascotOf = (slug) => {
  const mascot = spec.sections?.find(([name]) => name === slug)?.[4];
  return mascot?.src ?? mascot;
};
const pieceOf = (slug) => mascotOf(slug) ?? `${own.pieces?.[slug] ?? PIECES.find(([word]) => word.test(slug))?.[1] ?? "box"}-${own.accent ?? "lime"}`;

/** Every clay picture that this README needs. */
export const piecesOf = () => [...new Set([own.scene, ...(spec.sections ?? []).map(([slug]) => pieceOf(slug))])];

const pictures = new Map();
const picture = (name) => {
  if (!pictures.has(name) && name.endsWith(".png")) {
    const file = read(name);
    pictures.set(name, { w: file.readUInt32BE(16), h: file.readUInt32BE(20), data: file.toString("base64"), type: "png" });
  }
  if (!pictures.has(name)) {
    const file = read(`clay/${name}.webp`);
    if (file.toString("latin1", 8, 16) !== "WEBPVP8X") throw new Error(`clay/${name}.webp must be a WebP with transparency`);
    pictures.set(name, { w: file.readUIntLE(24, 3) + 1, h: file.readUIntLE(27, 3) + 1, data: file.toString("base64") });
  }
  return pictures.get(name);
};

/** A box of the UI kit: large round corners, and one small one. */
const shape = (x, y, w, h, [a, b, c, d]) =>
  `M${x + a} ${y}H${x + w - b}A${b} ${b} 0 0 1 ${x + w} ${y + b}V${y + h - c}A${c} ${c} 0 0 1 ${x + w - c} ${y + h}H${x + d}A${d} ${d} 0 0 1 ${x} ${y + h - d}V${y + a}A${a} ${a} 0 0 1 ${x + a} ${y}Z`;

/** Draws a clay picture inside a square around a point, with its shadow. */
const clay = (t, name, cx, cy, side) => {
  const p = picture(name);
  const k = side / Math.max(p.w, p.h);
  const [w, h] = [Math.round(p.w * k), Math.round(p.h * k)];
  return (
    `<defs><filter id="soft" x="-50%" y="-150%" width="200%" height="400%"><feGaussianBlur stdDeviation="${side / 26}"/></filter></defs>` +
    `<ellipse cx="${cx}" cy="${Math.round(cy + h / 2 - side * 0.03)}" rx="${Math.round(w * 0.36)}" ry="${Math.round(side * 0.05)}" fill="#1a1810" opacity="${t.cast}" filter="url(#soft)"/>` +
    `<image x="${Math.round(cx - w / 2)}" y="${Math.round(cy - h / 2)}" width="${w}" height="${h}" href="data:image/${p.type ?? "webp"};base64,${p.data}"/>`
  );
};

const ground = (t, w, h, round) =>
  `<defs><linearGradient id="ground" gradientUnits="userSpaceOnUse" x1="${w * 0.3}" y1="0" x2="${w}" y2="${h}"><stop stop-color="${t.bg}"/><stop offset="1" stop-color="${t.wash}"/></linearGradient></defs>` +
  `<path d="${shape(0.5, 0.5, w - 1, h - 1, [round, round, round, 8])}" fill="url(#ground)" stroke="${t.edge}"/>`;

const slab = (t, x, y, w, h) =>
  `<path d="${shape(x, y + 10, w, h, [h * 0.22, 36, h * 0.22, 36])}" fill="${accent.stroke}"/><path d="${shape(x, y, w, h, [h * 0.22, 36, h * 0.22, 36])}" fill="${t.slab}"/>`;

const leaf = (x, y, s) =>
  `<path d="${shape(x, y + 3, s, s, [s / 2, s * 0.18, s / 2, s * 0.18])}" fill="${accent.stroke}"/><path d="${shape(x, y, s, s, [s / 2, s * 0.18, s / 2, s * 0.18])}" fill="${accent.fill}"/>`;

export default {
  ground: (t, w, h) => ground(t, w, h, 28),
  why: "The UI kit of the Versatile sites: a quiet card, one large thin sentence with a stroke below its last words, and clay.",
  faces: {
    title: ["space-grotesk", "space-grotesk-latin-300-normal.woff"],
    strong: ["space-grotesk", "space-grotesk-latin-500-normal.woff"],
    words: ["noto-sans", "noto-sans-latin-400-normal.woff"],
    code: ["jetbrains-mono", "jetbrains-mono-latin-500-normal.woff"],
  },
  tokens: {
    dark: { bg: "#010101", ink: "#fafafb", muted: "#a6a7ae", accent: accent.glow, accentText: accent.glow, box: "#101012", line: "#fafafb", grid: 0, glow: 0, wash: accent.night, edge: "#27272a", slab: "#3b3a3f", cast: 0.6, soft: "#c6c7cd", stroke: accent.glow, fill: accent.bar, onFill: "#111113", block: "#efe8dc", onBlock: "#1b1a1e" },
    light: { bg: "#ffffff", ink: "#111113", muted: "#575860", accent: accent.stroke, accentText: accent.text, box: "#ffffff", line: "#111113", grid: 0, glow: 0, wash: accent.wash, edge: "#e6e6ea", slab: "#f1eadf", cast: 0.24, soft: "#3f4046", stroke: accent.stroke, fill: accent.bar, onFill: "#111113", block: "#353438", onBlock: "#faf7f0" },
  },
  hero(kit, t, phone) {
    kit.reset();
    const { F, text, width, wrap, r } = kit;
    const lines = [...(own.lines ?? []), own.last];
    if (!own.last || !own.say || !own.scene) throw new Error('readme.assets.json: "clay" needs "scene", "last" and "say"');
    const g = phone
      ? { w: 640, h: 990, x: 44, name: [84, 34], first: 176, size: 62, max: 552, say: 24, slab: [70, 530, 500, 390], art: [320, 712, 460] }
      : { w: 1200, h: 560, x: 64, name: [90, 34], first: lines.length > 2 ? 212 : 246, size: 68, max: 580, say: 23, slab: [680, 40, 460, 460], art: [910, 270, 520] };
    let size = g.size;
    while (Math.max(...lines.map((line) => width(F.title, line, size))) > g.max && size > 40) size -= 2;
    lines.forEach((line) => kit.fit(F.title, line, size, g.max, "hero line"));
    const step = Math.round(size * 1.1);
    const under = g.first + (lines.length - 1) * step;
    const mark = Math.round(g.name[1] * 0.64);
    const body = [
      ground(t, g.w, g.h, 28),
      slab(t, ...g.slab),
      clay(t, own.scene, ...g.art),
      leaf(g.x, g.name[0] - mark, mark),
      text(F.strong, own.name ?? spec.name, g.x + mark + 14, g.name[0], g.name[1], t.ink),
      ...lines.map((line, i) => text(F.title, line, g.x - 3, g.first + i * step, size, t.ink)),
      `<path d="M${g.x} ${under + 24}h${r(width(F.title, own.last, size) - 4)}" stroke="${accent.stroke}" stroke-width="9"/>`,
      ...wrap(F.words, own.say, g.say, phone ? 552 : 560, "hero say").map((line, i) => text(F.words, line, g.x, under + 84 + i * g.say * 1.4, g.say, t.muted)),
    ].join("");
    return kit.frame(t, g.w, g.h, spec.heroLabel ?? `${spec.name}: ${lines.join(" ")} ${own.say}`, body, undefined, null, true);
  },
  section(kit, t, { slug, kicker, title }) {
    kit.reset();
    const { F, text } = kit;
    const [w, h] = [960, 168];
    const size = kit.shrink(F.title, title, 58, 28, 730, "section title");
    const body = [
      ground(t, w, h, 20),
      text(F.title, title, 44, 90, size, t.ink),
      text(F.code, [own.name ?? spec.name, kicker === "sub" ? "" : kicker].filter(Boolean).join("  /  "), 48, 130, 17, t.muted),
      pieceOf(slug).endsWith(".png") ? `<path d="${shape(w - 196, 14, 168, h - 28, [36, 14, 36, 14])}" fill="${t.slab}"/>` : "",
      clay(t, pieceOf(slug), w - 112, h / 2, 128),
    ].join("");
    return kit.frame(t, w, h, title, body, undefined, null, true);
  },
};
