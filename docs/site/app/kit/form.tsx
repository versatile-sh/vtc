'use client'

import { useId, useState, type ComponentProps, type FormEvent, type ReactNode } from 'react'
import { cx } from './cx'
import { Icon } from './icon'
import './styles/select.css'

type Labelled = {
  label: ReactNode
  note?: ReactNode | undefined
  /** What is wrong with the value. Without it, the browser says why a value cannot be sent. */
  error?: string | undefined
  className?: string | undefined
}
type Told = Pick<ComponentProps<'input'>, 'id' | 'aria-invalid' | 'aria-describedby'>
type Written = HTMLInputElement | HTMLTextAreaElement | HTMLSelectElement

/** Ties a control to its label, its note and its error, and says in the page why a value cannot be sent. */
function Framed({
  label,
  note,
  error,
  className,
  of,
  children,
}: Labelled & { of: Told; children: (told: Told) => ReactNode }) {
  const own = useId()
  const [refused, setRefused] = useState('')
  const id = of.id ?? own
  const said = error || refused
  const refuse = (event: FormEvent) => {
    const field = event.target as Written
    event.preventDefault()
    setRefused(field.validationMessage)
    const wrong = [...(field.form?.elements ?? [])].find((one) => !(one as Written).validity.valid)
    if (wrong === field) field.focus()
  }
  return (
    <div className={cx('k-field', className)} onInvalidCapture={refuse} onInput={() => setRefused('')}>
      <label className="k-field-label" htmlFor={id}>
        {label}
      </label>
      {children({
        id,
        'aria-invalid': said ? true : of['aria-invalid'],
        'aria-describedby':
          cx(of['aria-describedby'], note && `${id}-note`, said && `${id}-error`) || undefined,
      })}
      {note && (
        <p className="k-field-note" id={`${id}-note`}>
          {note}
        </p>
      )}
      {said && (
        <p className="k-field-error" id={`${id}-error`}>
          {said}
        </p>
      )}
    </div>
  )
}

/** A line of text with its label, its note and the error it shows. */
export const TextField = ({
  label,
  note,
  error,
  className,
  ...rest
}: Labelled & Omit<ComponentProps<'input'>, 'className'>) => (
  <Framed label={label} note={note} error={error} className={className} of={rest}>
    {(told) => <input {...rest} {...told} className="k-input" />}
  </Framed>
)

/** A longer text with its label, its note and the error it shows. */
export const TextArea = ({
  label,
  note,
  error,
  className,
  ...rest
}: Labelled & Omit<ComponentProps<'textarea'>, 'className'>) => (
  <Framed label={label} note={note} error={error} className={className} of={rest}>
    {(told) => <textarea {...rest} {...told} className="k-input" />}
  </Framed>
)

export type Item = { value: string; label: string }

type SelectProps = Labelled &
  Omit<ComponentProps<'select'>, 'className' | 'children' | 'value' | 'defaultValue' | 'onChange'> & {
    items: Item[]
    value?: string | undefined
    onChange?: ((value: string) => void) | undefined
    placeholder?: string | undefined
  }

/** One value out of a list that opens under its button. A browser that cannot dress the list shows its own. */
export const Select = ({
  label,
  note,
  error,
  className,
  items,
  value,
  onChange,
  placeholder,
  ...rest
}: SelectProps) => (
  <Framed label={label} note={note} error={error} className={className} of={rest}>
    {(told) => (
      <span className="k-select">
        <select
          {...rest}
          {...told}
          {...(value !== undefined ? { value } : placeholder ? { defaultValue: '' } : {})}
          className="k-input"
          onChange={({ target }) => onChange?.(target.value)}
        >
          {placeholder && (
            <option value="" disabled hidden>
              {placeholder}
            </option>
          )}
          {items.map((item) => (
            <option key={item.value} value={item.value}>
              {item.label}
            </option>
          ))}
        </select>
        <Icon name="caret-down" />
      </span>
    )}
  </Framed>
)

type Toggled = Omit<ComponentProps<'input'>, 'type' | 'role' | 'checked' | 'onChange' | 'children'> & {
  checked: boolean
  onChange: (checked: boolean) => void
  label: ReactNode
  note?: ReactNode
}

function Toggle({
  look,
  checked,
  onChange,
  label,
  note,
  className,
  ...rest
}: Toggled & { look: 'k-switch' | 'k-check' }) {
  const own = useId()
  const id = rest.id ?? own
  return (
    <div className={cx('k-toggled', className)}>
      <input
        {...rest}
        role={look === 'k-switch' ? 'switch' : undefined}
        id={id}
        type="checkbox"
        className={look}
        checked={checked}
        onChange={({ target }) => onChange(target.checked)}
        aria-describedby={cx(rest['aria-describedby'], note && `${id}-note`) || undefined}
      />
      <label className="k-field-label" htmlFor={id}>
        {label}
      </label>
      {note && (
        <p className="k-field-note" id={`${id}-note`}>
          {note}
        </p>
      )}
    </div>
  )
}

/** Something that is on or off and takes effect at once. */
export const Switch = (props: Toggled) => <Toggle {...props} look="k-switch" />

/** Something that is agreed to or picked, and sent with the form. */
export const Check = (props: Toggled) => <Toggle {...props} look="k-check" />
