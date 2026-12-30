'use client'

import type { ReactNode } from 'react'
import { Tooltip, TooltipContent } from '@ui-sdk/react/tooltip'
import type { Side } from './popups'

/** The words of a `Tip`. They are in a file of their own, so that a page fetches it only when somebody reaches for them. */
export default function TipWords({
  id,
  anchor,
  open,
  onClose,
  side,
  children,
}: {
  id: string
  anchor: HTMLElement
  open: boolean
  onClose: () => void
  side: Side
  children: ReactNode
}) {
  return (
    <Tooltip open={open} onOpenChange={(next) => !next && onClose()}>
      <TooltipContent
        id={id}
        className="k-tip"
        anchor={anchor}
        side={side}
        sideOffset={8}
        collisionPadding={12}
      >
        {children}
      </TooltipContent>
    </Tooltip>
  )
}
