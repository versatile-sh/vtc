'use client'

import { Fragment } from 'react'
import { RoundButton } from './button'
import type { Drawing } from './icon'
import { useCopy, type Copying } from './use-copy'

const LOOK: Record<Copying, Drawing> = { idle: 'copy', copied: 'check', failed: 'x' }
const REFUSED: Record<string, string> = {
  en: 'Could not copy',
  pt: 'Não deu para copiar',
  es: 'No se pudo copiar',
}

/** The words of a refusal in the language of the page. They are read only after a press, so the server never writes them. */
const refused = () => REFUSED[document.documentElement.lang.slice(0, 2)] ?? REFUSED['en']!

/** Copies a text and shows for a moment how it went. A screen reader hears it, and a refusal also stands over the button. */
export function CopyButton({
  text,
  label,
  done,
  failed,
}: {
  text: string
  label: string
  done: string
  /** What a refusal says. Without it the kit says it in the language of the page. */
  failed?: string | undefined
}) {
  const { state, copy } = useCopy(text)
  const refusal = state === 'failed' ? (failed ?? refused()) : undefined
  return (
    <>
      <RoundButton
        className="k-copy"
        icon={LOOK[state]}
        label={label}
        quiet
        size="small"
        data-state={state}
        data-note={refusal}
        onClick={() => void copy()}
      />
      <span className="k-hidden" role="status">
        {state === 'copied' ? done : refusal}
      </span>
    </>
  )
}

/** A command that may only break at a space or after a slash, never inside a word. */
const breakable = (text: string) =>
  text.split(/(?<=[^/]\/)(?=[^/])/).map((part, index) => (
    <Fragment key={index}>
      {index > 0 && <wbr />}
      {part}
    </Fragment>
  ))

/** One command to run, with a prompt that is not part of its text and a button that copies it. A long text to copy, such as a prompt for an agent, stands behind the short words of `shown`. */
export const Command = ({
  text,
  shown,
  copy,
  copied,
  failed,
}: {
  text: string
  shown?: string | undefined
  copy: string
  copied: string
  failed?: string | undefined
}) => (
  <div className="k-command">
    <code data-prompt={shown ? 'none' : undefined}>{shown ?? breakable(text)}</code>
    <CopyButton text={text} label={copy} done={copied} failed={failed} />
  </div>
)
