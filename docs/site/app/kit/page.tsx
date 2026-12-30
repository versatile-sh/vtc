import type { ComponentProps, ReactNode } from 'react'
import { cx } from './cx'
import { Icon } from './icon'

/** The head of an inner page: the way back, its name, one sentence about it and its actions. */
export const PageHead = ({
  back,
  name,
  say,
  children,
}: {
  back?: ReactNode
  name: ReactNode
  say?: ReactNode
  children?: ReactNode
}) => (
  <header className="k-head">
    {back && <p className="k-head-back">{back}</p>}
    <h1>{name}</h1>
    {say && <p className="k-lead">{say}</p>}
    {children}
  </header>
)

/** One part of a page: a thin title, one sentence under it, and what it shows. */
export const Part = ({
  id,
  title,
  say,
  at,
  className,
  children,
}: {
  id: string
  title: ReactNode
  say?: ReactNode
  at?: 'start'
  className?: string
  children: ReactNode
}) => (
  <section className={cx('k-part', className)} aria-labelledby={id} data-at={at}>
    <header className="k-part-head">
      <h2 id={id}>{title}</h2>
      {say && <p className="k-lead">{say}</p>}
    </header>
    {children}
  </section>
)

/** A panel with a faint border and the corners of the family. */
export const Card = ({ className, ...rest }: ComponentProps<'div'>) => (
  <div {...rest} className={cx('k-card', className)} />
)

/** Names with their values, in two columns that stay aligned. */
export const Facts = ({ items }: { items: [name: ReactNode, value: ReactNode][] }) => (
  <dl className="k-facts">
    {items.map(([name, value], index) => (
      <div key={index}>
        <dt>{name}</dt>
        <dd>{value}</dd>
      </div>
    ))}
  </dl>
)

/** A question that opens to its answer. A `<details>`, so it works without a script; folds with one `name` close each other. */
export const Fold = ({
  title,
  name,
  open,
  id,
  children,
}: {
  title: ReactNode
  name?: string
  open?: boolean
  id?: string
  children: ReactNode
}) => (
  <details className="k-fold" id={id} name={name} open={open}>
    <summary>
      {title}
      <Icon name="caret-down" />
    </summary>
    <div className="k-fold-body">{children}</div>
  </details>
)
