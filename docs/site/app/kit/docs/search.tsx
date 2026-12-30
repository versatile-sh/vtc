'use client'

import { createContext, use, useEffect } from 'react'
import {
  SearchDialog,
  SearchDialogClose,
  SearchDialogContent,
  SearchDialogHeader,
  SearchDialogIcon,
  SearchDialogInput,
  SearchDialogList,
  SearchDialogOverlay,
  type SharedProps,
} from 'fumadocs-ui/components/dialog/search'
import { useI18n } from 'fumadocs-ui/contexts/i18n'
import { staticClient, useStaticSearch } from 'fumadocs-core/search/client/orama-static'

type Words = { nothing: string; searching: string }

export type DocsSearchProps = SharedProps & {
  /** What it says when nothing fits and while the index is on its way. Without it the kit says it in the language of the docs. */
  words?: Words
  /** The file of the index, for a site that keeps one for each language. */
  from?: string
}

const WORDS: Record<string, Words> = {
  en: { nothing: 'Nothing found', searching: 'Searching…' },
  pt: { nothing: 'Nada encontrado', searching: 'Buscando…' },
  es: { nothing: 'No se encontró nada', searching: 'Buscando…' },
}

const Said = createContext('')

const Status = () => (
  <p className="k-search-said" role="status">
    {use(Said)}
  </p>
)

/** The search of the docs. Its index is a static file of the site, so there is no search server, and it is fetched while the first word is typed. */
export default function DocsSearch({ words, from, ...props }: DocsSearchProps) {
  const { locale } = useI18n()
  const search = useStaticSearch({ ...(from && { from }), ...(locale && { locale }) })
  const { data, isLoading } = search
  const { nothing, searching } = words ?? WORDS[locale?.slice(0, 2) ?? 'en'] ?? WORDS['en']!
  useEffect(
    function fetchTheIndexAhead() {
      const client = staticClient({ ...(from && { from }), ...(locale && { locale }) })
      void Promise.resolve(client.search('')).catch(() => undefined)
    },
    [from, locale],
  )
  return (
    <SearchDialog {...search} {...props}>
      <SearchDialogOverlay className="k-veil" />
      <SearchDialogContent className="k-search">
        <SearchDialogHeader>
          <SearchDialogIcon />
          <SearchDialogInput />
          <SearchDialogClose />
        </SearchDialogHeader>
        <Said value={data ? nothing : searching}>
          <SearchDialogList items={data?.items ?? (isLoading ? [] : null)} Empty={Status} />
        </Said>
      </SearchDialogContent>
    </SearchDialog>
  )
}
