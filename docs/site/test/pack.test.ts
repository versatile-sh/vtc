import { expect, test } from 'bun:test';
import { NAMES, pack, split, TESTS, TOTAL } from '../app/home/pack';

test('the example has the 20 tests and 18 s of the README', () => {
  expect([TESTS, TOTAL]).toEqual([20, 18]);
});

test('three machines wait 9 s with whole packages and 6 s cut by test', () => {
  expect([pack(3, false).wait, pack(3, true).wait]).toEqual([9, 6]);
});

test('three machines cut by test hold the shards of the README table', () => {
  const shards = pack(3, true).lanes.map((lane) => lane.units.map((unit) => unit.id).sort());
  expect(shards).toContainEqual(['billing', 'ledger.TestPost']);
  expect(shards).toContainEqual(['accounts', 'ledger.TestReconcile']);
  expect(shards).toContainEqual(['catalog', 'ledger.TestClose', 'rates']);
});

test('every test is in exactly one part and accounts is never cut', () => {
  for (const machines of [1, 2, 3, 4]) {
    for (const cut of [false, true]) {
      const units = pack(machines, cut).lanes.flatMap((lane) => lane.units);
      expect(units.reduce((total, unit) => total + unit.tests, 0)).toBe(20);
      expect(new Set(units.map((unit) => unit.id)).size).toBe(units.length);
      expect(units.filter((unit) => unit.pack === 'accounts').map((unit) => unit.id)).toEqual(['accounts']);
    }
  }
});

test('the parts of the roll lie end to end, the first is the longest and together they are the whole step', () => {
  for (const count of [1, 2, 3, 4]) {
    const { parts, wait } = split(count);
    expect(parts.map(({ from }) => from)).toEqual(parts.map((_, at) => Math.round(parts.slice(0, at).reduce((total, { seconds }) => total + seconds, 0) * 10) / 10));
    expect([parts.length, parts[0]!.seconds]).toEqual([count, wait]);
    expect(Math.round(parts.reduce((total, { seconds }) => total + seconds, 0) * 10) / 10).toBe(TOTAL);
  }
});

test('two and three parts end together, and four wait for the longest test', () => {
  expect(split(2).parts.map(({ seconds }) => seconds)).toEqual([9, 9]);
  expect(split(3).parts.map(({ seconds }) => seconds)).toEqual([6, 6, 6]);
  expect([split(4).wait, split(4).parts[0]!.names]).toEqual([5, ['TestClose']]);
});

test('every one of the 20 tests has exactly one part that ran it', () => {
  expect(NAMES.length).toBe(TESTS);
  for (const count of [1, 2, 3, 4]) {
    const { owner, parts } = split(count);
    expect([owner.length, owner.every((part) => part >= 0 && part < parts.length), new Set(owner).size]).toEqual([TESTS, true, count]);
    parts.forEach((_, at) => {
      const units = pack(count, true).lanes[at]!.units;
      expect(owner.filter((part) => part === at).length).toBe(units.reduce((total, unit) => total + unit.tests, 0));
    });
  }
});
