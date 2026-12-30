import { prefix, type Lang } from './i18n';
import { words } from './site';

/** The four doors of the docs, for the header and the footer. */
export function waysOf(lang: Lang) {
  const w = words[lang];
  return (
    [
      ['', w.start],
      ['/split-go', w.split],
      ['/proof', w.proof],
      ['/commands', w.commands],
    ] as const
  ).map(([slug, label]) => ({ href: `${prefix(lang)}/docs${slug}`, label }));
}
