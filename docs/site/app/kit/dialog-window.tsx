'use client'

import {
  Dialog,
  DialogBackdrop,
  DialogClose,
  DialogContent,
  DialogDescription,
  DialogTitle,
} from '@ui-sdk/react/dialog'
import { cx } from './cx'
import { Icon } from './icon'
import type { DialogWords } from './popups'

/** The window of a `Dialog`. It is a file of its own, so that a page fetches it only when somebody reaches for it. */
export default function DialogWindow({
  from,
  open,
  onOpenChange,
  title,
  say,
  close,
  className,
  children,
}: DialogWords & {
  from: HTMLElement | undefined
  open: boolean
  onOpenChange: (open: boolean) => void
}) {
  return (
    <Dialog open={open} onOpenChange={(next: boolean) => onOpenChange(next)}>
      <DialogBackdrop className="k-veil" />
      <DialogContent className={cx('k-dialog', className)} {...(from ? { finalFocus: from } : {})}>
        <div className="k-dialog-head">
          <DialogTitle className="k-dialog-title">{title}</DialogTitle>
          <DialogClose
            className="k-round"
            data-kind="quiet"
            data-size="small"
            aria-label={close}
            title={close}
          >
            <Icon name="x" />
          </DialogClose>
        </div>
        {say && <DialogDescription className="k-dialog-say">{say}</DialogDescription>}
        {children}
      </DialogContent>
    </Dialog>
  )
}
