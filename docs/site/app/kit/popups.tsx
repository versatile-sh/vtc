'use client'

import {
  cloneElement,
  useId,
  useState,
  type FocusEvent,
  type KeyboardEvent,
  type MouseEvent,
  type PointerEvent,
  type ReactElement,
  type ReactNode,
} from 'react'
import type { Drawing } from './icon'
import { both, Later, reach } from './reach'

const loadDialog = () => import('./dialog-window')
const loadMenu = () => import('./menu-list')
const loadTip = () => import('./tip-words')

/** What a popup adds to the control that opens it. */
type Control = {
  title?: string
  'aria-haspopup'?: 'dialog' | 'menu'
  'aria-expanded'?: boolean
  'aria-describedby'?: string | undefined
  onClick?: (event: MouseEvent<HTMLElement>) => void
  onKeyDown?: (event: KeyboardEvent<HTMLElement>) => void
  onPointerEnter?: (event: PointerEvent<HTMLElement>) => void
  onPointerLeave?: (event: PointerEvent<HTMLElement>) => void
  onPointerDown?: (event: PointerEvent<HTMLElement>) => void
  onFocus?: (event: FocusEvent<HTMLElement>) => void
  onBlur?: (event: FocusEvent<HTMLElement>) => void
}

const extend = (control: ReactElement, more: (props: Control) => Control) =>
  cloneElement(control as ReactElement<Control>, more((control as ReactElement<Control>).props))

export type DialogWords = {
  title: ReactNode
  say?: ReactNode
  close: string
  className?: string
  children?: ReactNode
}

/** A task of its own over the page. It holds the focus, closes with Escape and gives the focus back. */
export function Dialog({
  trigger,
  open,
  onOpenChange,
  ...words
}: DialogWords & {
  /** The control that opens it, for example a kit `Button`. Leave it out when `open` is held outside. */
  trigger?: ReactElement
  open?: boolean
  onOpenChange?: (open: boolean) => void
}) {
  const [own, setOwn] = useState(false)
  const [from, setFrom] = useState<HTMLElement>()
  const shown = open ?? own
  const turn = (next: boolean) => {
    setOwn(next)
    onOpenChange?.(next)
  }
  return (
    <>
      {trigger &&
        extend(trigger, (props) => ({
          ...reach(props, loadDialog),
          'aria-haspopup': 'dialog',
          'aria-expanded': shown,
          onClick: both(props.onClick, ({ currentTarget }) => {
            setFrom(currentTarget)
            turn(true)
          }),
        }))}
      <Later
        load={loadDialog}
        lost={() => turn(false)}
        part={{ ...words, from, open: shown, onOpenChange: turn }}
      />
    </>
  )
}

export type Action = {
  value: string
  label: ReactNode
  note?: ReactNode
  icon?: Drawing
  /** A choice that leads to another page is a link. */
  render?: ReactElement
  chosen?: boolean
}
export type Asked = { anchor: HTMLElement; focus: 'first' | 'last' | 'popup' }

const FROM_KEYS: Record<string, Asked['focus']> = { ArrowDown: 'first', ArrowUp: 'last' }

/** Actions behind one button. It opens under it, and the arrow keys and typing find an item. */
export function Menu({
  trigger,
  actions,
  onAction,
  align = 'start',
}: {
  trigger: ReactElement
  actions: Action[]
  onAction?: (value: string) => void
  align?: 'start' | 'center' | 'end'
}) {
  const [asked, setAsked] = useState<Asked>()
  const [open, setOpen] = useState(false)
  const close = () => setOpen(false)
  const ask = (anchor: HTMLElement, focus: Asked['focus']) => {
    setAsked({ anchor, focus })
    setOpen(true)
  }
  return (
    <>
      {extend(trigger, (props) => ({
        ...reach(props, loadMenu),
        'aria-haspopup': 'menu',
        'aria-expanded': open,
        onClick: both(props.onClick, ({ currentTarget, detail }) => {
          if (open) close()
          else ask(currentTarget, detail === 0 ? 'first' : 'popup')
        }),
        onKeyDown: both(props.onKeyDown, (event) => {
          const focus = FROM_KEYS[event.key]
          if (!focus) return
          event.preventDefault()
          ask(event.currentTarget, focus)
        }),
      }))}
      {asked && (
        <Later
          load={loadMenu}
          lost={close}
          part={{ asked, open, onClose: close, actions, onAction, align }}
        />
      )}
    </>
  )
}

export type Side = 'top' | 'bottom' | 'left' | 'right'

const REST = 400

let resting: ReturnType<typeof setTimeout> | undefined

/** Waits until the pointer has rested on a control. It rests on one at a time, so one timer serves every tip of the page. */
const rest = (then?: () => void) => {
  clearTimeout(resting)
  resting = then && setTimeout(then, REST)
}

/** A few words about a control, shown when the pointer rests on it or the keyboard reaches it. */
export function Tip({
  words,
  side = 'top',
  children,
}: {
  words: ReactNode
  side?: Side
  children: ReactElement
}) {
  const id = useId()
  const [anchor, setAnchor] = useState<HTMLElement>()
  const [open, setOpen] = useState(false)
  const show = (at: HTMLElement) => {
    setAnchor(at)
    setOpen(true)
  }
  const hide = () => {
    rest()
    setOpen(false)
  }
  return (
    <>
      {extend(children, (props) => {
        const ready = reach(props, loadTip)
        return {
          title: '',
          'aria-describedby': open ? id : props['aria-describedby'],
          onPointerEnter: both(ready.onPointerEnter, ({ currentTarget, pointerType }) => {
            if (pointerType !== 'touch') rest(() => show(currentTarget))
          }),
          onPointerLeave: both(props.onPointerLeave, hide),
          onPointerDown: both(props.onPointerDown, hide),
          onFocus: both(ready.onFocus, ({ currentTarget, target }) => {
            if (target.matches(':focus-visible')) show(currentTarget)
          }),
          onBlur: both(props.onBlur, hide),
        }
      })}
      {anchor && (
        <Later load={loadTip} lost={hide} part={{ id, anchor, open, onClose: hide, side, children: words }} />
      )}
    </>
  )
}
