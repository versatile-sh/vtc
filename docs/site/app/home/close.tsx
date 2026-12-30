import { Button, Clay, Command, Lines } from '@/kit';
import { clay } from '@/kit/clay-pieces';
import { prefix, type Lang } from '@/lib/i18n';
import { site } from '@/lib/site';
import type { Copy } from './copy';

/** The end of the page: the cutter that splits, the install command and the way into the docs. */
export function Close({ lang, words }: { lang: Lang; words: Copy['close'] }) {
  return (
    <section className="vtc-close">
      <Clay piece={clay.cutter} size="clamp(10rem, 22vw, 15rem)" />
      <h2>
        <Lines of={words.title} />
      </h2>
      <Command text={site.install} copy={words.copy} copied={words.copied} />
      <p>
        {words.needs} {words.release}
      </p>
      <Button main size="large" href={`${prefix(lang)}/docs`}>
        {words.start}
      </Button>
    </section>
  );
}
