'use client'

import type { ComponentProps, MouseEvent } from 'react'

const skip = (event: MouseEvent) => {
  const main = document.getElementById('main') ?? document.getElementById('nd-page')
  if (!main) return
  event.preventDefault()
  main.tabIndex = -1
  main.focus()
}

/** The first thing the keyboard reaches on a page: it moves the focus past the header, to `#main` or to the text of the docs. */
export const SkipLink = ({ label, ...rest }: { label: string } & Omit<ComponentProps<'a'>, 'children'>) => (
  <a {...rest} className="k-skip" href="#main" onClick={skip}>
    {label}
  </a>
)
