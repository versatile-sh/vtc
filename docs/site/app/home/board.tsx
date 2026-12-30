import { useCallback, useRef, useState } from 'react';
import { Clay, Count, vars } from '@/kit';
import { clay } from '@/kit/clay-pieces';
import { Segmented } from '@/kit/segmented';
import type { Copy } from './copy';
import { cutAgain } from './cut';
import { NAMES, pack, split, TESTS, TOTAL } from './pack';

const CHOICES = ['1', '2', '3', '4'].map((value) => ({ value, label: value }));
const SPLITS = CHOICES.map(({ value }) => ({ value, ...split(Number(value)), uncut: pack(Number(value), false).wait }));
const SLOWEST_UNCUT = pack(CHOICES.length, false).wait;
const FIRST = '3';

/** The Go example in clay: one long roll is the step, the knife cuts it, each part slides into a lane, and every test gets the number of the one part that ran it. */
export function Board({ words }: { words: Copy['hero']['board'] }) {
  const [parts, setParts] = useState('1');
  const stage = useRef<HTMLDivElement>(null);
  const chosen = useRef(false);
  const cutInto = useCallback((next: string) => {
    if (stage.current) cutAgain(stage.current, next);
    setParts(next);
  }, []);
  const startsWhenSeen = useCallback(
    (node: HTMLDivElement) => {
      let soon: ReturnType<typeof setTimeout> | undefined;
      const begin = () => {
        if (!chosen.current) cutInto(FIRST);
      };
      const observer = new IntersectionObserver(
        ([entry]) => {
          if (!entry?.isIntersecting) return;
          observer.disconnect();
          soon = setTimeout(begin, matchMedia('(prefers-reduced-motion: reduce)').matches ? 0 : 700);
        },
        { threshold: 0.35 },
      );
      observer.observe(node);
      return () => {
        observer.disconnect();
        clearTimeout(soon);
      };
    },
    [cutInto],
  );
  const pick = (next: string) => {
    chosen.current = true;
    cutInto(next);
  };
  const now = SPLITS.find(({ value }) => value === parts)!;
  const seconds = (value: number) => `${value.toLocaleString(words.locale)} s`;
  return (
    <div className="k-stage vtc-stage" ref={stage} style={vars({ '--wait': now.wait / TOTAL, '--uncut': SLOWEST_UNCUT / TOTAL })}>
      <div className="vtc-say">
        <p className="vtc-wait" role="status">
          <span>{words.wait}</span>
          <b>
            <Count>{seconds(now.wait)}</Count>
          </b>
          <span>{words.of(seconds(TOTAL))}</span>
        </p>
        <div className="vtc-pick">
          <span aria-hidden="true">{words.parts}</span>
          <Segmented label={words.parts} value={parts} onChange={pick} choices={CHOICES} />
        </div>
      </div>
      <div className="vtc-time" aria-hidden="true">
        <div className="vtc-lanes" ref={startsWhenSeen}>
          {CHOICES.map(({ value }) => (
            <span key={value} className="k-groove" />
          ))}
          <span className="vtc-uncut" data-on={now.uncut > now.wait || undefined} />
          {SPLITS.map((one) => (
            <div key={one.value} className="vtc-set" data-on={one.value === parts || undefined}>
              <div className="vtc-parts">
                {one.parts.map(({ from, seconds: long }, at) => (
                  <span key={at} className="vtc-part" data-of={one.value} data-part={at} style={vars({ '--from': from / TOTAL, '--long': long / TOTAL, '--lane': at })}>
                    <span className="k-roll" data-tone="pigment" />
                  </span>
                ))}
              </div>
              {one.parts.map(({ names, seconds: long }, at) => (
                <span key={at} className="vtc-label" data-of={one.value} data-part={at} style={vars({ '--long': long / TOTAL, '--lane': at, '--end': one.wait / TOTAL })}>
                  <span className="vtc-holds">
                    <b>{at + 1}</b>
                    <code>{names.join(' · ')}</code>
                  </span>
                  {one.parts.length > 1 ? <span className="vtc-ends">{seconds(long)}</span> : null}
                </span>
              ))}
            </div>
          ))}
          <span className="vtc-knife" data-whole={parts === '1' || undefined}>
            <span className="vtc-line" />
            <span className="vtc-blade">
              <Clay piece={clay.knife} size="100%" first lies />
            </span>
          </span>
        </div>
        <p className="vtc-axis">
          <span>{seconds(0)}</span>
          <span className="vtc-uncut-say" data-on={now.uncut > now.wait || undefined}>
            {words.uncut(seconds(SLOWEST_UNCUT))}
          </span>
          <span>{seconds(TOTAL)}</span>
        </p>
      </div>
      <p className="vtc-count">{words.count(now.owner.filter((part) => part >= 0).length, TESTS)}</p>
      <div className="vtc-tests" aria-hidden="true">
        {NAMES.map(({ pack: name, test }, at) => (
          <span key={at} className="k-bead" title={test ? `${name}.${test}` : name}>
            <span className="k-bead vtc-mark" data-tone="pigment" {...Object.fromEntries(SPLITS.map(({ value, owner }) => [`data-in${value}`, owner[at]]))}>
              {now.owner[at]! + 1}
            </span>
          </span>
        ))}
      </div>
      <ul className="k-hidden">
        {now.parts.map(({ units, seconds: long }, at) => (
          <li key={at}>{words.part(at + 1, seconds(long), units.join(', '))}</li>
        ))}
      </ul>
    </div>
  );
}
