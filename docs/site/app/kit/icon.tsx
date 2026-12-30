import { cx } from './cx'
import { DRAWINGS, type Drawing } from './drawings'

export type { Drawing } from './drawings'

/** One Phosphor drawing at the size of the text beside it. It only repeats what words say. */
export const Icon = ({ name, className }: { name: Drawing; className?: string }) => (
  <svg className={cx('k-icon', className)} viewBox="0 0 256 256" aria-hidden="true" focusable="false">
    <path d={DRAWINGS[name]} />
  </svg>
)
