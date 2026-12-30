import { Button, Part, vars } from '@/kit';
import { prefix, type Lang } from '@/lib/i18n';
import type { Copy } from './copy';

const RUN = 'https://github.com/versatile-labs/orchestrator-bench/actions/runs/48407015619';
const SLOWEST = 65.1;

/** The status table of the README: what is proven, what is not, and the one published benchmark. */
export function Status({ lang, words }: { lang: Lang; words: Copy['status'] }) {
  const seconds = (value: number) => `${value.toLocaleString(lang === 'en' ? 'en' : 'pt-BR')} s`;
  const lists = [
    { tone: 'good', title: words.proven, items: words.provenList },
    { tone: 'wait', title: words.open, items: words.openList },
  ];
  return (
    <Part id="status" title={words.title} at="start">
      <div className="vtc-status">
        {lists.map(({ tone, title, items }) => (
          <div key={tone}>
            <h3>{title}</h3>
            <ul data-tone={tone}>
              {items.map((item) => (
                <li key={item}>{item}</li>
              ))}
            </ul>
          </div>
        ))}
      </div>
      <figure className="vtc-bench">
        <figcaption>
          <h3>{words.bench}</h3>
          <p>{words.benchSay}</p>
        </figcaption>
        <dl>
          <div data-ours="">
            <dt>{words.ours}</dt>
            <dd style={vars({ '--share': 27.9 / SLOWEST })}>
              <b>{seconds(27.9)}</b>
            </dd>
          </div>
          <div>
            <dt>{words.theirs}</dt>
            <dd style={vars({ '--share': 1 })}>
              <b>{seconds(SLOWEST)}</b>
            </dd>
          </div>
        </dl>
        <p>{words.warm}</p>
        <p className="vtc-on">
          {words.on} <a href={RUN}>{words.run}</a>
        </p>
      </figure>
      <Button href={`${prefix(lang)}/docs/limits`} icon="arrow-right">
        {words.more}
      </Button>
    </Part>
  );
}
