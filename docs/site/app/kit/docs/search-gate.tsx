'use client'

import { useSearchContext } from 'fumadocs-ui/contexts/search'
import { RoundButton } from '../button'
import { Later, reach } from '../reach'
import type { DocsSearchProps } from './search'

const loadSearch = () => import('./search')

/** Stands for the search of the docs until somebody opens it, so that a page fetches its code and its index only then. */
export const SearchGate = (props: DocsSearchProps) => (
  <Later load={loadSearch} lost={() => props.onOpenChange(false)} part={props} />
)

/** Opens the search of the docs, and fetches it when somebody reaches for it. It alone follows the dialog, so the header around it stays still. */
export function SearchButton({ label }: { label: string }) {
  const { setOpenSearch } = useSearchContext()
  return (
    <RoundButton
      icon="magnifying-glass"
      label={label}
      aria-haspopup="dialog"
      {...reach({}, loadSearch)}
      onClick={() => setOpenSearch(true)}
    />
  )
}
