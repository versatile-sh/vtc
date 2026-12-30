import { KitLink, Part } from '@/kit';
import { prefix, type Lang } from '@/lib/i18n';
import type { Copy } from './copy';

const RUNNERS = [
  { id: 'go', name: 'Go', line: 'split: {by: gotest, shards: 3}', slug: 'split-go' },
  { id: 'playwright', name: 'Playwright', line: 'split: {by: playwright, shards: 3}', slug: 'split-playwright' },
  { id: 'jest', name: 'Jest', line: 'vtc jest run --shard 2/4', slug: 'split-jest' },
  { id: 'cypress', name: 'Cypress', line: 'split: {by: cypress, shards: 3}', slug: 'split-cypress' },
  { id: 'junit', name: 'JUnit', line: 'split: {by: spec, shards: 4, …}', slug: 'spec-runners' },
] as const;

/** One row for each runner, with the line that turns the split on. */
export function Runners({ lang, words }: { lang: Lang; words: Copy['runners'] }) {
  return (
    <Part id="runners" title={words.title} say={words.say}>
      <ul className="vtc-runners">
        {RUNNERS.map(({ id, name, line, slug }) => (
          <li key={id}>
            <KitLink href={`${prefix(lang)}/docs/${slug}`}>
              <b>{id === 'junit' ? words.junit : name}</b>
              <code>{line}</code>
              <span>{words.rows[id]}</span>
            </KitLink>
          </li>
        ))}
      </ul>
    </Part>
  );
}
