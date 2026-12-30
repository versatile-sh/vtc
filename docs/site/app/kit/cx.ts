import type { CSSProperties } from 'react'

/** Joins the names that are there. */
export const cx = (...names: unknown[]): string =>
  names.filter((name) => typeof name === 'string' && name).join(' ')

/** Hands values to the style sheet as custom properties. */
export const vars = (values: CSSProperties & Record<`--${string}`, string | number>): CSSProperties => values
