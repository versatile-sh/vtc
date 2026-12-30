import { Button, Part } from '@/kit';
import { prefix, type Lang } from '@/lib/i18n';
import type { Copy } from './copy';
import { Terminal } from './terminal';

const PLAN = [
  'since main: 1 file changed from merge base eb0fa2e91f17',
  'affected   vet  inputs: "**/*.go" matched c/c.go',
  'narrowed   test  gotest: 1 of 3 packages reached',
  'unaffected docs  inputs: no changed file matches',
];

/** How a selection earns trust before it may narrow a run. */
export function Reach({ lang, words }: { lang: Lang; words: Copy['reach'] }) {
  return (
    <Part id="reach" title={words.title} say={words.say} at="start">
      <ol className="vtc-steps">
        {words.steps.map(([command, say]) => (
          <li key={command}>
            <code>{command}</code>
            <p>{say}</p>
          </li>
        ))}
      </ol>
      <div className="vtc-reach">
        <div>
          <h3>{words.plan}</h3>
          <Terminal command="vtc plan --affected" lines={PLAN} />
        </div>
        <div>
          <p>{words.limit}</p>
          <Button href={`${prefix(lang)}/docs/select-and-trust`} icon="arrow-right">
            {words.more}
          </Button>
        </div>
      </div>
    </Part>
  );
}
