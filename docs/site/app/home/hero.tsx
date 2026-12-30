import { Button, Command, FirstWords, KitLink, Lines } from '@/kit';
import { prefix, type Lang } from '@/lib/i18n';
import { site } from '@/lib/site';
import { Board } from './board';
import type { Copy } from './copy';

/** The first screen: what vtc does, how to install it, and the slow step that is cut into parts in clay. */
export function Hero({ lang, words }: { lang: Lang; words: Copy['hero'] }) {
  return (
    <section className="vtc-hero k-wide">
      <FirstWords>{words.first}</FirstWords>
      <h1 className="k-hero-title">
        <Lines of={words.title} stroke />
      </h1>
      <p className="k-lead">{words.lead}</p>
      <div className="vtc-ways">
        <Button main size="large" href={`${prefix(lang)}/docs`} icon="book-open">
          {words.start}
        </Button>
        <Command text={site.install} copy={words.copy} copied={words.copied} />
      </div>
      <Board words={words.board} />
      <p className="vtc-note">
        {words.board.example} <a href="https://github.com/versatile-sh/vtc/tree/main/examples/go">examples/go</a>
        {words.board.note} <KitLink href={`${prefix(lang)}/docs/limits`}>{words.new}</KitLink>
      </p>
    </section>
  );
}
