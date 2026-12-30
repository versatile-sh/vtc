'use client'

import { useId, useState, type KeyboardEvent, type ReactNode } from 'react'
import { cx } from './cx'

export type Choice<Value extends string = string> = { value: Value; label: ReactNode; disabled?: boolean }

/** One choice out of a few. The thumb glides to it. A setting of the page is `quiet`: its thumb is grey, not the accent. */
export function Segmented<Value extends string>({
  label,
  choices,
  value,
  onChange,
  quiet,
  fill,
  name,
  className,
}: {
  label: string
  choices: Choice<Value>[]
  value: Value
  onChange: (value: Value) => void
  quiet?: boolean
  /** The segments share the whole width of the place in equal parts. */
  fill?: boolean
  name?: string
  className?: string
}) {
  const own = useId()
  return (
    <div
      className={cx('k-segmented', className)}
      role="radiogroup"
      aria-label={label}
      data-quiet={quiet || undefined}
      data-fill={fill || undefined}
    >
      {choices.map((choice) => (
        <label key={choice.value} className="k-segment">
          <input
            type="radio"
            name={name ?? own}
            value={choice.value}
            checked={choice.value === value}
            disabled={choice.disabled}
            onChange={({ target }) => {
              const from = choices.findIndex((one) => one.value === value)
              const row = target.closest<HTMLElement>('.k-segmented')
              if (row) row.dataset['way'] = choices.indexOf(choice) > from ? 'on' : 'back'
              onChange(choice.value)
            }}
          />
          {choice.label}
        </label>
      ))}
    </div>
  )
}

export type Pane = Choice & { pane: ReactNode }

const STEPS: Record<string, (at: number, last: number) => number> = {
  ArrowRight: (at, last) => (at === last ? 0 : at + 1),
  ArrowLeft: (at, last) => (at === 0 ? last : at - 1),
  Home: () => 0,
  End: (_, last) => last,
}

/** Panes that share one place, each behind its own tab. Every pane is in the page from the start. */
export function Panes({
  label,
  panes,
  first,
  className,
}: {
  label: string
  panes: Pane[]
  first?: string
  className?: string
}) {
  const own = useId()
  const [open, setOpen] = useState(first ?? panes[0]?.value ?? '')
  const walk = (event: KeyboardEvent<HTMLDivElement>) => {
    const tabs = [...event.currentTarget.querySelectorAll<HTMLButtonElement>('[role=tab]:not([disabled])')]
    const to = STEPS[event.key]?.(tabs.indexOf(event.target as HTMLButtonElement), tabs.length - 1)
    if (to === undefined) return
    event.preventDefault()
    tabs[to]?.focus()
    tabs[to]?.click()
  }
  return (
    <div className={className}>
      <div className="k-segmented" role="tablist" aria-label={label} tabIndex={-1} onKeyDown={walk}>
        {panes.map(({ value, label: name, disabled }, at) => (
          <button
            key={value}
            type="button"
            role="tab"
            id={`${own}tab${at}`}
            className="k-segment"
            aria-selected={value === open}
            aria-controls={`${own}pane${at}`}
            tabIndex={value === open ? 0 : -1}
            disabled={disabled}
            onClick={() => setOpen(value)}
          >
            {name}
          </button>
        ))}
      </div>
      {panes.map(({ value, pane }, at) => (
        <div
          key={value}
          role="tabpanel"
          id={`${own}pane${at}`}
          className="k-pane"
          aria-labelledby={`${own}tab${at}`}
          hidden={value !== open}
        >
          {pane}
        </div>
      ))}
    </div>
  )
}
