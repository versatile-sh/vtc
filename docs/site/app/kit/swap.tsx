import type { ReactNode } from 'react'
import { cx, vars } from './cx'
import { Clay, type ClayPiece } from './clay'
import './styles/stage.css'

export type Alternative = { value: string; show: ReactNode }

/** Texts or figures that take turns in one place. The place always has the size of the largest, so nothing around it moves. */
export const Swap = ({
  of,
  value,
  className,
}: {
  of: readonly Alternative[]
  value: string
  className?: string
}) => (
  <div className={cx('k-swap', className)}>
    {of.map((one) => (
      <div key={one.value} inert={one.value !== value}>
        {one.show}
      </div>
    ))}
  </div>
)

/** Clay objects that take turns: the one that leaves is pressed flat, and the next one rises out of it. */
export const Reshape = ({
  of,
  value,
  size,
  className,
}: {
  of: readonly { value: string; piece: ClayPiece }[]
  value: string
  size?: string
  className?: string
}) => (
  <span className={cx('k-reshape', className)}>
    {of.map((one) => (
      <span key={one.value} data-away={one.value === value ? undefined : ''}>
        <Clay piece={one.piece} {...(size ? { size } : {})} />
      </span>
    ))}
  </span>
)

const DIGIT = /\d/

/** A number whose digits roll to their next value. A screen reader and a search engine read it as plain text. */
export const Count = ({ children, className }: { children: string; className?: string }) => (
  <span className={cx('k-count', className)}>
    <span className="k-hidden">{children}</span>
    {[...children].map((letter, index) => {
      const key = children.length - index
      return DIGIT.test(letter) ? (
        <span key={key} className="k-digit" aria-hidden="true" style={vars({ '--digit': letter })} />
      ) : (
        <span key={key} aria-hidden="true">
          {letter}
        </span>
      )
    })}
  </span>
)
