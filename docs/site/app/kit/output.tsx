import { Fragment, type ComponentProps } from 'react'
import { cx } from './cx'

type Said = { text: string; tone?: 'good' | 'bad' | 'quiet' | undefined }

/** What a program prints: there to be read, not copied. A long line wraps, so nothing hides at the side. */
export function Output({
  command,
  lines,
  exit,
  className,
  ...rest
}: Omit<ComponentProps<'pre'>, 'children'> & {
  /** What was typed to get it. */
  command?: string | undefined
  /** The text as it was printed, or its lines, each with a tone where the colour repeats what the words say. */
  lines: string | (string | Said)[]
  /** The code the program left with. */
  exit?: number | undefined
}) {
  const said: (string | Said)[] = [lines].flat()
  if (command !== undefined) said.unshift({ text: `$ ${command}`, tone: 'quiet' })
  if (exit !== undefined) said.push({ text: `exit ${exit}`, tone: 'quiet' })
  return (
    <pre {...rest} className={cx('k-code k-output', className)} lang="en" translate="no">
      <samp>
        {said.map((line, at) => (
          <Fragment key={at}>
            {at > 0 && '\n'}
            {typeof line === 'string' ? line : <span data-tone={line.tone}>{line.text}</span>}
          </Fragment>
        ))}
      </samp>
    </pre>
  )
}
