'use client'

import type { ComponentProps, ReactNode } from 'react'
import { cx } from './cx'
import { Icon, type Drawing } from './icon'
import { KitLink, type LinkProps } from './link'

type Look = { quiet?: boolean | undefined; size?: 'small' | 'large' | undefined }
type Acts = Omit<ComponentProps<'button'>, 'children'> & { href?: undefined }
type Leads = Omit<LinkProps, 'children'>

type ButtonProps = Look &
  (Acts | Leads) & {
    /** The one main action of a view. It stands on a lip of the accent and sinks when it is pressed. */
    main?: boolean | undefined
    icon?: Drawing | undefined
    children: ReactNode
  }

/** A box that acts, with a drawing of what it does. With `href` it is a link, and the main one ends with an arrow. */
export function Button({ main, quiet, size, icon, className, children, ...rest }: ButtonProps) {
  const look = {
    className: cx('k-button', className),
    'data-kind': main ? 'main' : quiet ? 'quiet' : undefined,
    'data-size': size,
  }
  if (rest.href === undefined)
    return (
      <button type="button" {...rest} {...look}>
        {icon && <Icon name={icon} />}
        {children}
      </button>
    )
  return (
    <KitLink {...rest} {...look}>
      {icon && <Icon name={icon} />}
      {children}
      {main && <Icon name="arrow-right" />}
    </KitLink>
  )
}

type RoundButtonProps = Look & (Acts | Leads) & { icon: Drawing; label: string; children?: ReactNode }

/** A button that shows only a drawing. Its name is read out, and shown when the pointer rests on it. */
export function RoundButton({ icon, label, quiet, size, className, children, ...rest }: RoundButtonProps) {
  const look = {
    className: cx('k-round', className),
    'data-kind': quiet ? 'quiet' : undefined,
    'data-size': size,
    'aria-label': label,
    title: rest.title ?? label,
  }
  const inside = (
    <>
      <Icon key={icon} name={icon} />
      {children}
    </>
  )
  return rest.href === undefined ? (
    <button type="button" {...rest} {...look}>
      {inside}
    </button>
  ) : (
    <KitLink {...rest} {...look}>
      {inside}
    </KitLink>
  )
}
