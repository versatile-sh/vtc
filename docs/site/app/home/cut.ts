type Moment = [at: number, look: Keyframe, easing?: string];

const MARK = 'vtc-cut';
const LEAD = 260;
const BEAT = 400;
const SLIDE = 560;
const POP = 420;

const ROLL = { translate: '0px 0px' };
const LANE = { translate: '0px calc(var(--lane) * var(--pitch))' };
const PLACE = { transform: 'translateX(calc(var(--from) * var(--span)))' };
const START = { transform: 'translateX(0px)' };
const STILL = { scale: '1 1' };
const WHOLE = { clipPath: 'inset(0px round 0px)' };
const CUT_RIGHT = { clipPath: 'inset(0px round 0px var(--soft) var(--soft) 0px)' };
const CUT = { clipPath: 'inset(0px round var(--soft))' };
const DRAWN = { clipPath: 'inset(0px -4px 0px -4px)' };
const UNDRAWN = { clipPath: 'inset(0px -4px 100% -4px)' };
const FRONT = { transform: 'perspective(40rem) rotateY(0deg)' };
const TURNED = { transform: 'perspective(40rem) rotateY(64deg)' };
const REST = { translate: '0px 0px' };
const UP = { translate: '0px calc(var(--groove) * -0.35)' };
const DOWN = { translate: '0px calc(var(--groove) - 0.25rem)' };
const GONE = { opacity: 0 };
const SHOWN = { opacity: 1 };

const when = (is: boolean, moments: Moment[]) => (is ? moments : []);

const lookOf = (node: Element, pseudo?: string) => {
  const { translate, transform, scale, clipPath, opacity, visibility } = getComputedStyle(node, pseudo);
  return { translate, transform, scale, clipPath, opacity, visibility };
};

const play = (node: Element, moments: Moment[], pseudoElement?: string) => {
  const last = moments.at(-1)![0];
  node.animate(
    moments.map(([at, look, easing = 'linear']) => ({ ...look, easing, offset: at / last })),
    { duration: last, id: MARK, ...(pseudoElement && { pseudoElement }) },
  );
};

/** Joins the parts that lie in the lanes into one roll, and lets the knife cut it into `to` parts. The style sheet says where everything stands in the end; this takes it there from where it is now, so another choice may come at any moment. */
export function cutAgain(stage: HTMLElement, to: string) {
  if (matchMedia('(prefers-reduced-motion: reduce)').matches) return;
  const look = getComputedStyle(stage);
  const [spring, glide, settle] = ['--spring', '--glide', '--settle'].map((name) => {
    const curve = look.getPropertyValue(name).trim();
    return CSS.supports('animation-timing-function', curve) ? curve : 'ease-out';
  });
  const nodes = (selector: string) =>
    [...stage.querySelectorAll<HTMLElement>(selector)].map((node) => ({ node, mine: node.dataset['of'] === to, part: Number(node.dataset['part']), was: lookOf(node) }));
  const pieces = nodes('.vtc-part').map((piece) => ({ ...piece, seen: piece.was.visibility === 'visible', shade: lookOf(piece.node, '::after').opacity }));
  const labels = nodes('.vtc-label');
  const marks = nodes('.vtc-mark');
  const [knife, line, blade] = nodes('.vtc-knife, .vtc-line, .vtc-blade');
  for (const one of stage.getAnimations({ subtree: true })) if (one.id === MARK) one.cancel();

  const count = Number(to);
  const cuts = count > 1;
  const joined = pieces.filter(({ seen }) => seen).length > 1 ? 440 : 120;
  const strikes = Array.from({ length: count - 1 }, (_, cut) => joined + LEAD + cut * BEAT);
  const last = strikes.at(-1) ?? joined;
  const freed = (part: number) => strikes[count - 1 - part] ?? last;
  const lands = (part: number) => freed(part) + (part > 0 ? SLIDE : 120);

  for (const { node, mine, part, was, seen, shade } of pieces.filter((piece) => piece.mine || piece.seen)) {
    const { visibility, translate, transform, clipPath, scale } = was;
    const free = freed(part);
    const slides = mine && part > 0;
    const opens = strikes[count - 2 - part] ?? joined;
    const alone = Math.max(free, opens + 1);
    const pulses = mine ? (cuts ? strikes.slice(0, count - Math.max(part, 1)) : [joined]) : [];
    play(node, [[0, { visibility }], [joined, { visibility }]]);
    play(node, [[0, seen ? { translate } : ROLL, glide], [joined, ROLL], ...when(slides, [[free, ROLL, glide], [free + 300, LANE]])]);
    play(node, [[0, seen ? { transform } : PLACE, glide], [joined, PLACE], ...when(slides, [[free + 70, PLACE, glide], [lands(part), START]])]);
    play(node, [[0, seen ? { clipPath } : WHOLE], [joined, WHOLE], ...when(mine && cuts, [[opens, WHOLE], [opens + 1, CUT_RIGHT], [alone, CUT_RIGHT], [alone + 90, CUT]])]);
    play(node, [[0, { opacity: seen ? shade : 0 }], [joined, GONE], ...when(mine && cuts, [[alone, GONE], [alone + 90, SHOWN]])], '::after');
    play(node, [
      [0, seen ? { scale } : STILL],
      [joined, STILL],
      ...pulses.flatMap((hit): Moment[] => [[hit, STILL, 'ease-out'], [hit + 55, { scale: '1 0.91' }, spring], [hit + 355, STILL]]),
      ...when(slides, [[lands(part) - 30, STILL, 'ease-out'], [lands(part) + 50, { scale: '0.97 1.04' }, spring], [lands(part) + 50 + POP, STILL]]),
    ]);
  }

  if (knife && line && blade) {
    const over = (share: string) => ({ translate: `calc(0.25rem + ${share} * var(--span)) 0px` });
    const waits = { translate: 'calc(0.25rem + var(--span) - var(--wide) / 2) 0px' };
    const places = pieces.filter(({ mine, part }) => mine && part > 0).map(({ node }) => over(node.style.getPropertyValue('--from'))).reverse();
    play(knife.node, [
      [0, { translate: knife.was.translate }, glide],
      ...strikes.flatMap((hit, cut): Moment[] => [[hit - 130, places[cut]!], [hit + 130, places[cut]!, glide]]),
      ...when(!cuts, [[joined + 240, waits]]),
    ]);
    play(line.node, [[0, { clipPath: line.was.clipPath }, settle], [110, UNDRAWN], ...when(cuts, [[last + 60, UNDRAWN, glide], [last + 520, DRAWN]])]);
    play(blade.node, [[0, { translate: blade.was.translate }, settle], [100, UP], ...strikes.flatMap((hit): Moment[] => [[hit - 110, UP, 'ease-in'], [hit, DOWN], [hit + 60, DOWN, settle], [hit + 230, UP]]), [last + 240, UP, spring], [last + 240 + POP, REST]]);
    play(blade.node, [[0, { transform: blade.was.transform }, glide], ...when(cuts, [[strikes[0]! - 110, TURNED], [last + 200, TURNED, settle]]), [last + 240 + POP, FRONT]]);
  }

  for (const { node, mine, part, was } of labels) {
    if (mine || Number(was.opacity) > 0) play(node, [[0, { opacity: was.opacity }], [110, GONE], ...when(mine, [[lands(part), GONE], [lands(part) + 200, SHOWN]])]);
  }

  const before = new Map<string, number>();
  for (const { node, was } of marks) {
    const part = node.dataset[`in${to}`] ?? '0';
    const turn = before.get(part) ?? 0;
    before.set(part, turn + 1);
    const at = lands(Number(part)) + turn * 32;
    const away = { opacity: 0, scale: '0.5' };
    play(node, [[0, { opacity: was.opacity, scale: was.scale }], [120, away], [at, away, spring], [at + POP, { opacity: 1, scale: '1' }]]);
  }
}
