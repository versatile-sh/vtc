import { useState } from 'react';
import { Button, Clay, Icon, Part, Swap } from '@/kit';
import { clay } from '@/kit/clay-pieces';
import { Segmented } from '@/kit/segmented';
import { prefix, type Lang } from '@/lib/i18n';
import type { Copy } from './copy';
import { NAMES, split, TESTS } from './pack';
import { Terminal } from './terminal';
import { Tray } from './tray';

const AGREE = 6;
const TWINS = Array.from({ length: AGREE * 2 }, (_, at) => (at < AGREE ? null : <Icon name="check" />));
const RAN = split(3).owner.map((part) => part + 1);
const LOST = { at: NAMES.findIndex(({ test }) => test === 'TestPost'), name: 'TestPost' };

const SAME = [
  'SAME  vet',
  'SAME  test  (passed, 1 part vs 3 parts, 6 tests agree)',
  'SAME  done',
  'SAME: 3 steps agree between 20261207T202901Z-nogit-serial-reference and 20261207T202903Z-nogit-parallel',
];

const HEAD = 'check    test: 3 planned shards, 3 records';

const CHECKS = {
  all: { exit: 0, lines: [HEAD, '…', 'PASS: every planned unit ran exactly once and passed'] },
  drop: { exit: 1, lines: [HEAD, '…', 'problem  incomplete split: missing example.com/shop/ledger TestPost', 'FAIL: the shards did not run the plan exactly once'] },
};

const WAYS = ['all', 'drop'] as const;

function Check({ words }: { words: Copy['proof'] }) {
  const [ran, setRan] = useState<keyof typeof CHECKS>('all');
  const said = { all: words.checkPass, drop: words.checkFail };
  return (
    <div className="vtc-proof-run">
      <div className="vtc-proof-head">
        <h3>{words.check}</h3>
        <Segmented
          label={words.choose}
          value={ran}
          onChange={setRan}
          choices={WAYS.map((value) => ({ value, label: words[value] }))}
        />
      </div>
      <Tray across={10} beads={RAN} ran={ran === 'all' ? TESTS : TESTS - 1} say={words.ran(TESTS)} lost={LOST} dropped={ran === 'drop'} />
      <Swap value={ran} of={WAYS.map((value) => ({ value, show: <Terminal command="vtc check .vtc/plan.json .vtc/shards/*" {...CHECKS[value]} /> }))} />
      <div>
        <p className="k-hidden" role="status">
          {said[ran]}
        </p>
        <div aria-hidden="true">
          <Swap value={ran} of={WAYS.map((value) => ({ value, show: <p>{said[value]}</p> }))} />
        </div>
      </div>
    </div>
  );
}

/** What vtc prints when a faster run is checked, with one control that loses a test. */
export function Proof({ lang, words }: { lang: Lang; words: Copy['proof'] }) {
  return (
    <Part id="proof" title={words.title} say={words.say}>
      <div className="vtc-proof">
        <div className="vtc-proof-run">
          <div className="vtc-proof-head">
            <h3>{words.compare}</h3>
          </div>
          <Tray across={AGREE} beads={TWINS} rows={words.rows} ran={AGREE} say={words.agree} />
          <Terminal command="vtc compare" lines={SAME} exit={0} />
          <p>{words.compareNote}</p>
        </div>
        <Check words={words} />
      </div>
      <div className="vtc-limit">
        <Clay piece={clay.stampTiny} size="4.5rem" />
        <p>{words.limit}</p>
        <Button href={`${prefix(lang)}/docs/proof`} icon="arrow-right">
          {words.more}
        </Button>
      </div>
    </Part>
  );
}
