'use client'

import { useState, type ComponentProps, type MouseEvent, type ReactNode } from 'react'
import { Button, RoundButton } from './button'
import { cx, vars } from './cx'
import { Icon } from './icon'
import { KitLink } from './link'
import type HeaderSheet from './header-sheet'
import { Later, reach } from './reach'
import { switchTheme } from './theme'
import { useDark } from './use-dark'

const loadSheet = () => import('./header-sheet')

export type Way = { href: string; label: string; current?: boolean }

/** The button and the menu of a phone. It alone knows whether the menu is open, so the header around it stays still. */
function MenuButton(sheet: Omit<ComponentProps<typeof HeaderSheet>, 'open' | 'onOpenChange'>) {
  const [open, setOpen] = useState(false)
  return (
    <div className="k-menu" data-stays="">
      <RoundButton
        className="k-menu-button"
        icon="list"
        label={sheet.words.menu}
        aria-haspopup="dialog"
        aria-expanded={open}
        {...reach({}, loadSheet)}
        onClick={() => setOpen(true)}
      />
      <Later load={loadSheet} lost={() => setOpen(false)} part={{ ...sheet, open, onOpenChange: setOpen }} />
    </div>
  )
}

/** Turns the page between light and dark, with the sun and the moon side by side. Its label names the dark theme, which is on or off. */
export const ThemeSwitch = ({ label }: { label: string }) => (
  <button
    type="button"
    role="switch"
    aria-checked={useDark()}
    className="k-turner k-theme"
    aria-label={label}
    title={label}
    onClick={({ currentTarget }) => switchTheme(currentTarget)}
  >
    <span className="k-turner-thumb" aria-hidden="true" />
    <span>
      <Icon name="sun" />
    </span>
    <span>
      <Icon name="moon" />
    </span>
  </button>
)

export type Tongue = { href: string; tag: string; name: string; short: string; current?: boolean }

const plain = ({ button, metaKey, ctrlKey, shiftKey, altKey }: MouseEvent) =>
  button === 0 && !(metaKey || ctrlKey || shiftKey || altKey)

/** The languages of the site side by side, each one a link to this same page in it. */
export const LanguageSwitch = ({
  label,
  tongues,
  onSelect,
}: {
  label: string
  tongues: Tongue[]
  /** For a site that changes its language in place: it hears the tag, and only a press that asks for a new tab follows the link. */
  onSelect?: ((tag: string) => void) | undefined
}) => (
  <div
    className="k-turner"
    role="group"
    aria-label={label}
    style={vars({
      '--at': Math.max(
        0,
        tongues.findIndex(({ current }) => current),
      ),
    })}
  >
    <span className="k-turner-thumb" aria-hidden="true" />
    {tongues.map(({ href, tag, name, short, current }) => (
      <KitLink
        key={tag}
        href={href}
        hrefLang={tag}
        lang={tag}
        aria-label={`${short}, ${name}`}
        aria-current={current ? 'true' : undefined}
        onClick={
          onSelect &&
          ((event) => {
            if (!plain(event)) return
            event.preventDefault()
            onSelect(tag)
          })
        }
      >
        {short}
      </KitLink>
    ))}
  </div>
)

type HeaderProps = Omit<ComponentProps<'header'>, 'children'> & {
  /** The mark and the name of the site, inside a link home. */
  brand: ReactNode
  ways: Way[]
  /** What a wide window shows in place of the ways, which then stand only in the menu of a narrow one. */
  instead?: ReactNode
  words: { menu: string; close: string; theme: string; language?: string; code?: string }
  tongues?: Tongue[] | undefined
  /** For a site that changes its language in place. */
  onTongue?: ((tag: string) => void) | undefined
  code?: string | undefined
  /** The one main action of the site. */
  action?: { href: string; label: string } | undefined
  /** What stands before the brand, for example the button of the docs menu on a phone. */
  leading?: ReactNode
  /** What stands before the switches, for example the search. */
  tools?: ReactNode
}

/** The one header of the family, the same on the first page and in the docs. */
export function SiteHeader({
  brand,
  ways,
  instead,
  words,
  tongues,
  onTongue,
  code,
  action,
  leading,
  tools,
  className,
  ...rest
}: HeaderProps) {
  const long = ways.length > 4
  const languages = tongues && tongues.length > 1 && (
    <LanguageSwitch
      label={words.language ?? tongues.map(({ name }) => name).join(', ')}
      tongues={tongues}
      onSelect={onTongue}
    />
  )
  const repository = code && <RoundButton icon="github-logo" label={words.code ?? 'GitHub'} href={code} />
  const main = action && (
    <Button main href={action.href}>
      {action.label}
    </Button>
  )
  const more = (languages || repository || main) && (
    <>
      {languages}
      {repository}
      {main}
    </>
  )
  return (
    <header
      {...rest}
      className={cx('k-header', className)}
      data-long={long || undefined}
      data-folded={instead ? '' : undefined}
    >
      <div className="k-header-row">
        {leading}
        {brand}
        <nav className="k-nav" aria-label={words.menu}>
          {ways.map(({ href, label, current }) => (
            <KitLink
              key={href}
              className="k-nav-link"
              href={href}
              aria-current={current ? 'page' : undefined}
            >
              {label}
            </KitLink>
          ))}
        </nav>
        <div className="k-tools">
          {instead}
          {tools && (
            <div className="k-tools-own" data-stays="">
              {tools}
            </div>
          )}
          {languages}
          <div className="k-tools-theme" data-stays="">
            <ThemeSwitch label={words.theme} />
          </div>
          {repository}
          {main}
          <MenuButton until={long ? '70rem' : '60rem'} brand={brand} ways={ways} words={words}>
            {more}
          </MenuButton>
        </div>
      </div>
    </header>
  )
}
