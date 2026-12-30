'use client'

import type { ReactNode } from 'react'
import { RoundButton } from './button'
import { vars } from './cx'
import type { Drawing } from './icon'
import { KitLink } from './link'
import { playOnce } from './play-once'
import { VERSATILE } from './wordmark'

/** Draws the phrase once and then lets go of it, so that its edges stay sharp. */
function draw(node: HTMLDivElement | null) {
  const stop = playOnce(node)
  if (!node || !stop) return undefined
  const rest = () => {
    const moving = node.getAnimations({ subtree: true }).some(({ playState }) => playState !== 'finished')
    if (!moving) delete node.dataset['state']
  }
  node.addEventListener('animationend', rest)
  return () => {
    stop()
    node.removeEventListener('animationend', rest)
  }
}

/** The letters around the word versatile, made by `bin/phrase.ts`: where each one starts and its outline. */
export type Outline = {
  width: number
  /** Where the word versatile starts. */
  at: number
  before: [x: number, shape: string][]
  after: [x: number, shape: string][]
}

/** "a versatile …" as wide as the page, drawn letter by letter. The word versatile keeps its serif letters. */
export function Phrase({ outline }: { outline: Outline }) {
  const plain = ([x, shape]: [number, string]) => ({ shape, word: 'around', place: `translate(${x} 0)` })
  const letters = [
    ...outline.before.map(plain),
    ...VERSATILE.map((shape) => ({
      shape,
      word: 'versatile',
      place: `translate(${outline.at} 0) scale(11.818) translate(-92 -151.6)`,
    })),
    ...outline.after.map(plain),
  ]
  return (
    <div className="k-phrase" ref={draw} aria-hidden="true">
      <svg viewBox={`40 -1233 ${outline.width} 1250`}>
        {letters.map(({ shape, word, place }, index) => (
          <g key={index} data-word={word} transform={place} style={vars({ '--letter': index })}>
            <path className="k-phrase-ink" d={shape} />
            <path className="k-phrase-trace" d={shape} pathLength={1} />
          </g>
        ))}
      </svg>
    </div>
  )
}

export type Column = { title: string; ways: { href: string; label: string }[] }

/** Who made it, where everything is, and the phrase of the first screen across the whole width. */
export const SiteFooter = ({
  say,
  columns,
  round = [],
  outline,
  children,
}: {
  say: ReactNode
  columns: Column[]
  round?: { href: string; icon: Drawing; label: string }[]
  outline?: Outline
  children?: ReactNode
}) => (
  <footer className="k-footer">
    <div className="k-wide">
      <div className="k-footer-columns">
        <div className="k-footer-maker">
          {typeof say === 'string' ? <p>{say}</p> : say}
          {round.length > 0 && (
            <div className="k-footer-round">
              {round.map((way) => (
                <RoundButton key={way.href} {...way} />
              ))}
            </div>
          )}
        </div>
        {columns.map(({ title, ways }) => (
          <nav key={title} aria-label={title}>
            <p className="k-footer-title">{title}</p>
            <ul>
              {ways.map(({ href, label }) => (
                <li key={href}>
                  <KitLink href={href}>{label}</KitLink>
                </li>
              ))}
            </ul>
          </nav>
        ))}
      </div>
      {children}
      {outline && <Phrase outline={outline} />}
    </div>
  </footer>
)
