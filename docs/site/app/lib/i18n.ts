import { defineI18n } from 'fumadocs-core/i18n';

export const i18n = defineI18n({
  defaultLanguage: 'en',
  languages: ['en', 'pt'],
  hideLocale: 'default-locale',
});

/** A language of the site. */
export type Lang = (typeof i18n.languages)[number];

/** The language tag of each language, as HTML writes it. */
export const hreflang: Record<Lang, string> = { en: 'en', pt: 'pt-BR' };

/** The language of a route parameter; English has no prefix. */
export function langOf(param: string | undefined): Lang {
  return param === 'pt' ? 'pt' : 'en';
}

/** What an address of this language starts with. */
export function prefix(lang: Lang): string {
  return lang === i18n.defaultLanguage ? '' : `/${lang}`;
}
