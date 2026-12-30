import type { ReactNode } from 'react'
import { cx, vars } from './cx'
import { VERSATILE } from './wordmark'

const STROKE = 'M4 11C80 3 210 0 314 4C319 5 320 13 315 15C215 10 95 13 7 20C1 20 0 12 4 11Z'

/** The hand-drawn stroke of the accent under some words; at most one in a title. */
export const Underlined = ({ children }: { children: ReactNode }) => (
  <span className="k-underlined">
    {children}
    <svg viewBox="0 0 320 20" preserveAspectRatio="none" aria-hidden="true" focusable="false">
      <path d={STROKE} />
    </svg>
  </span>
)

/** The lines of a title, each one on a row of its own; `stroke` draws the accent under the last. In the first title of a page the letters shrink on a phone before a line breaks. */
export const Lines = ({ of, stroke }: { of: readonly string[]; stroke?: boolean }) => (
  <span className="k-lines" style={vars({ '--longest': Math.max(...of.map((line) => line.length)) })}>
    {of.map((line, index) => (
      <span key={line}>{stroke && index === of.length - 1 ? <Underlined>{line}</Underlined> : line} </span>
    ))}
  </span>
)

/** The filled bubble of the accent around one word; at most one in a title. */
export const Marked = ({ children }: { children: ReactNode }) => (
  <strong className="k-marked">{children}</strong>
)

export type Tone = 'plain' | 'accent' | 'good' | 'bad' | 'wait'

/** A short state or kind. The colour only repeats what the word says. */
export const Badge = ({ tone = 'plain', children }: { tone?: Tone; children: ReactNode }) => (
  <span className="k-badge" data-tone={tone}>
    {children}
  </span>
)

/** The word versatile in its own serif letters, drawn from outlines, so that it needs no font. */
export const Wordmark = ({ className, decorative }: { className?: string; decorative?: boolean }) => (
  <svg
    className={cx('k-word', className)}
    viewBox="87 45 428 110"
    focusable="false"
    {...(decorative ? { 'aria-hidden': true } : { role: 'img', 'aria-label': 'versatile' })}
  >
    <path d={VERSATILE.join('')} />
  </svg>
)

/** "a versatile …", the words of the family above the first title of a site. The footer says them again. */
export const FirstWords = ({ children }: { children: ReactNode }) => (
  <p className="k-first-words">
    a <Wordmark /> {children}
  </p>
)
