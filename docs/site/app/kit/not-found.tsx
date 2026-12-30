import type { ReactNode } from 'react'
import { Button } from './button'
import { Clay, type ClayPiece } from './clay'
import { PageHead } from './page'

/** What stands where a page is missing or did not load: what happened and one way on. It has no foot under it, so that it never scrolls. */
export const NotFound = ({
  piece,
  title,
  say,
  action,
}: {
  piece: ClayPiece
  title: ReactNode
  say?: ReactNode
  action: { href: string; label: string }
}) => (
  <div className="k-wide k-lost">
    <Clay piece={piece} size="clamp(8rem, 30vh, 16rem)" first arrives />
    <PageHead name={title} say={say}>
      <Button main size="large" href={action.href}>
        {action.label}
      </Button>
    </PageHead>
  </div>
)
