'use client'

import { useId, type ReactNode } from 'react'
import { vars } from './cx'
import './styles/slider.css'

/** A number on a scale, with its label and its value above the track. */
export function Slider({
  label,
  value,
  onChange,
  min,
  max,
  step = 1,
  format,
  note,
  disabled,
}: {
  label: ReactNode
  value: number
  onChange: (value: number) => void
  min: number
  max: number
  step?: number
  /** The value in words, for example with its unit. */
  format?: (value: number) => string
  note?: ReactNode
  disabled?: boolean
}) {
  const id = useId()
  const words = format ? format(value) : String(value)
  return (
    <div className="k-slider">
      <div className="k-slider-head">
        <label className="k-field-label" htmlFor={id}>
          {label}
        </label>
        <output className="k-slider-value" htmlFor={id}>
          {words}
        </output>
      </div>
      <input
        id={id}
        className="k-slider-control"
        type="range"
        min={min}
        max={max}
        step={step}
        value={value}
        disabled={disabled}
        aria-valuetext={format ? words : undefined}
        aria-describedby={note ? `${id}-note` : undefined}
        style={vars({ '--part': max > min ? (value - min) / (max - min) : 0 })}
        onChange={({ target }) => onChange(target.valueAsNumber)}
      />
      {note && (
        <p className="k-field-note" id={`${id}-note`}>
          {note}
        </p>
      )}
    </div>
  )
}
