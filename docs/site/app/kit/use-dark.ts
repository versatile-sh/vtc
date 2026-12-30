'use client'

import { useSyncExternalStore } from 'react'
import { isDark } from './theme'

const watch = (changed: () => void) => {
  const observer = new MutationObserver(changed)
  observer.observe(document.documentElement, { attributeFilter: ['class'] })
  return () => observer.disconnect()
}

/** Whether the page shows its dark theme now. It follows a change from another control and from another tab. */
export const useDark = (): boolean => useSyncExternalStore(watch, isDark, () => false)
