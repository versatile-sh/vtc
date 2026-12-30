/** One thing a machine runs without cutting: a whole package or one top-level test of it. */
export type Unit = { id: string; pack: string; test?: string; seconds: number; tests: number };

type Package = { name: string; tests: [name: string, seconds: number][]; setup?: number; count?: number; seconds?: number };

/** The five packages of examples/go, with the test time each one waits. */
export const PACKAGES: Package[] = [
  { name: 'catalog', tests: [], count: 10, seconds: 0.6 },
  { name: 'rates', tests: [], count: 1, seconds: 0.4 },
  { name: 'billing', tests: [['TestInvoice', 1], ['TestDiscount', 1], ['TestRefund', 1], ['TestEmpty', 1]] },
  { name: 'ledger', tests: [['TestPost', 2], ['TestReconcile', 2], ['TestClose', 5]] },
  { name: 'accounts', tests: [['TestOpen', 1], ['TestFreeze', 1]], setup: 2 },
];

const tenths = (seconds: number) => Math.round(seconds * 10);
const sum = (values: number[]) => values.reduce((total, value) => total + tenths(value), 0) / 10;

const secondsOf = (pack: Package) => pack.seconds ?? sum([pack.setup ?? 0, ...pack.tests.map(([, seconds]) => seconds)]);

export const TOTAL = sum(PACKAGES.map(secondsOf));
export const TESTS = PACKAGES.reduce((total, pack) => total + (pack.count ?? pack.tests.length), 0);

function unitsOf(machines: number, cut: boolean): Unit[] {
  const share = TOTAL / machines;
  return PACKAGES.flatMap((pack) => {
    const seconds = secondsOf(pack);
    if (cut && pack.setup === undefined && pack.tests.length > 0 && seconds > share) {
      return pack.tests.map(([test, time]) => ({ id: `${pack.name}.${test}`, pack: pack.name, test, seconds: time, tests: 1 }));
    }
    return [{ id: pack.name, pack: pack.name, seconds, tests: pack.count ?? pack.tests.length }];
  });
}

/** Longest first onto the machine that ends first. A package with a TestMain is never cut. */
export function pack(machines: number, cut: boolean) {
  const lanes = Array.from({ length: machines }, () => ({ units: [] as (Unit & { start: number })[], end: 0 }));
  for (const unit of unitsOf(machines, cut).sort((a, b) => b.seconds - a.seconds)) {
    const lane = lanes.reduce((best, next) => (next.end < best.end ? next : best));
    lane.units.push({ ...unit, start: lane.end });
    lane.end = sum([lane.end, unit.seconds]);
  }
  return { lanes, wait: Math.max(...lanes.map((lane) => lane.end)) };
}

/** Every test of the example, package by package. The short ones have no name of their own here. */
export const NAMES = PACKAGES.flatMap(({ name, tests, count }) =>
  tests.length > 0 ? tests.map(([test]) => ({ pack: name, test: test as string | undefined })) : Array.from({ length: count ?? 0 }, () => ({ pack: name, test: undefined })),
);

/** The step cut by test into parts, the longest first: what each one holds, how long it is and where it lay on the roll before the cut. `owner` is the part that runs each test. */
export function split(count: number) {
  const { lanes, wait } = pack(count, true);
  const parts = lanes.map(({ units, end }, at) => ({
    units: units.map(({ id }) => id),
    names: units.map((unit) => unit.test ?? unit.pack),
    seconds: end,
    from: sum(lanes.slice(0, at).map((lane) => lane.end)),
  }));
  const owner = NAMES.map(({ pack: name, test }) => lanes.findIndex(({ units }) => units.some((unit) => unit.pack === name && (unit.test ?? test) === test)));
  return { parts, wait, owner };
}
