import { uiTranslations } from 'fumadocs-ui/i18n';
import type { BaseLayoutProps } from 'fumadocs-ui/layouts/shared';
import { Logo } from '@/components/logo';
import { i18n, prefix, type Lang } from './i18n';

export const translations = i18n
  .translations()
  .extend(uiTranslations())
  .add({
    en: { displayName: 'English' },
    pt: {
      displayName: 'Português',
      'Search(search trigger)': 'Buscar',
      'Search(search dialog)': 'Buscar',
      'No results found(search dialog)': 'Nada encontrado',
      'Search failed(search dialog)': 'A busca falhou',
      'On this page(table of contents)': 'Nesta página',
      'No Headings(table of contents)': 'Sem títulos',
      'Table of Contents(inline table of contents)': 'Índice',
      'Choose a language(language switcher)': 'Escolha um idioma',
      'Language(language switcher)': 'Idioma',
      'Next Page(pagination)': 'Próxima',
      'Previous Page(pagination)': 'Anterior',
      'Last updated on(page footer)': 'Atualizado em',
      'Theme(site menu)': 'Tema',
      'Hide Sidebar(sidebar)': 'Esconder o menu',
      'Show Sidebar(sidebar)': 'Mostrar o menu',
      'Page Not Found(404 not found page)': 'Página não encontrada',
      'Back to Home(404 not found page)': 'Voltar para o início',
    },
  });

/** What the docs layout needs from the site: its links, theme and languages live in the site header. */
export const docsOptions = (lang: Lang) =>
  ({
    nav: { title: <Logo />, url: prefix(lang) || '/', mode: 'top' as const },
    themeSwitch: { enabled: false },
    searchToggle: { enabled: false },
    slots: { languageSelect: false as const },
  }) satisfies BaseLayoutProps & { nav: { mode: 'top' } };
