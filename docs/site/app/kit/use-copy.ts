'use client'

import { useRef, useState } from 'react'

export type Copying = 'idle' | 'copied' | 'failed'

const write = async (text: string) => navigator.clipboard.writeText(text)

/** Copies a text and says for a moment how it went, a refusal for longer. The answer belongs to the text it copied: another text starts idle. */
export function useCopy(text: string, hold = 1600): { state: Copying; copy: () => Promise<void> } {
  const [last, setLast] = useState<{ text: string; state: Copying }>()
  const timer = useRef<ReturnType<typeof setTimeout>>(undefined)
  const say = (state: Copying, held: number) => {
    setLast({ text, state })
    clearTimeout(timer.current)
    timer.current = setTimeout(() => setLast(undefined), held)
  }
  return {
    state: last?.text === text ? last.state : 'idle',
    copy: () =>
      write(text).then(
        () => say('copied', hold),
        () => say('failed', hold * 3),
      ),
  }
}
