import {
  createElement,
  useEffect,
  useEffectEvent,
  useState,
  type Attributes,
  type ComponentType,
  type FocusEvent,
  type PointerEvent,
} from 'react'

/** Runs the handler a control already had, then ours. */
export const both =
  <Event>(theirs: ((event: Event) => void) | undefined, ours: (event: Event) => void) =>
  (event: Event): void => {
    theirs?.(event)
    ours(event)
  }

type Reached = {
  onPointerEnter?: ((event: PointerEvent<HTMLElement>) => void) | undefined
  onFocus?: ((event: FocusEvent<HTMLElement>) => void) | undefined
}

/** Fetches what a control opens as soon as somebody reaches for the control, so that it is there at the press. */
export const reach = ({ onPointerEnter, onFocus }: Reached, load: () => Promise<unknown>) => {
  const ready = () => void load().catch(() => undefined)
  return { onPointerEnter: both(onPointerEnter, ready), onFocus: both(onFocus, ready) }
}

/** With this mark in the page, UI SDK adds its one rule as a style sheet object, which a content policy lets through. */
const markPolicy = () => {
  if (document.head.querySelector('meta[property="csp-nonce"]')) return
  document.head.appendChild(document.createElement('meta')).setAttribute('property', 'csp-nonce')
}

/** A part in a file of its own, fetched when it is first open. If that fails it closes again, and the next press asks again. */
export function Later<Props extends { open: boolean }>({
  load,
  lost,
  part,
}: {
  load: () => Promise<{ default: ComponentType<Props> }>
  lost: () => void
  part: Props
}) {
  const [Part, setPart] = useState<ComponentType<Props>>()
  const giveUp = useEffectEvent(lost)
  useEffect(
    function fetchWhenOpen() {
      if (!part.open || Part) return
      load().then(
        (file) => {
          markPolicy()
          setPart(() => file.default)
        },
        () => giveUp(),
      )
    },
    [load, part.open, Part],
  )
  return Part ? createElement(Part, part as Props & Attributes) : null
}
