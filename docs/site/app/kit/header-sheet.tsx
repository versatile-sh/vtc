'use client'

import { useEffect, type ReactNode } from 'react'
import { Dialog, DialogBackdrop, DialogClose, DialogContent, DialogTitle } from '@ui-sdk/react/dialog'
import { Icon } from './icon'
import { KitLink } from './link'
import type { Way } from './header'

/** The menu of a phone. It is a file of its own, so that a page fetches it only when somebody reaches for the menu. */
export default function HeaderSheet({
  open,
  onOpenChange,
  until,
  brand,
  ways,
  words,
  children,
}: {
  open: boolean
  onOpenChange: (open: boolean) => void
  /** The width of the window from which the header shows its links by itself. */
  until: string
  brand: ReactNode
  ways: Way[]
  words: { menu: string; close: string }
  children?: ReactNode
}) {
  useEffect(
    function shutOnAWideWindow() {
      if (!open) return undefined
      const wide = matchMedia(`(width >= ${until})`)
      const shut = () => wide.matches && onOpenChange(false)
      wide.addEventListener('change', shut)
      return () => wide.removeEventListener('change', shut)
    },
    [open, onOpenChange, until],
  )
  return (
    <Dialog open={open} onOpenChange={(next: boolean) => onOpenChange(next)}>
      <DialogBackdrop className="k-veil" />
      <DialogContent
        className="k-sheet"
        finalFocus=".k-menu-button"
        onClick={({ target }) => target instanceof Element && target.closest('a') && onOpenChange(false)}
      >
        <DialogTitle className="k-hidden">{words.menu}</DialogTitle>
        <div className="k-sheet-head">
          {brand}
          <DialogClose className="k-round" data-size="small" aria-label={words.close} title={words.close}>
            <Icon name="x" />
          </DialogClose>
        </div>
        <nav className="k-sheet-nav" aria-label={words.menu}>
          {ways.map(({ href, label, current }) => (
            <KitLink key={href} href={href} aria-current={current ? 'page' : undefined}>
              {label}
            </KitLink>
          ))}
        </nav>
        {children && <div className="k-sheet-tools">{children}</div>}
      </DialogContent>
    </Dialog>
  )
}
