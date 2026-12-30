/** A `ref` for a picture that moves once, when it comes into view: `data-state` is `armed` until then and `seen` after. Without scripts, or with less motion, nothing is marked and the picture stands finished. */
export function playOnce(node: HTMLElement | null) {
  if (!node || matchMedia('(prefers-reduced-motion: reduce)').matches) return undefined
  const observer = new IntersectionObserver(
    ([entry]) => {
      if (!entry?.isIntersecting) return
      node.dataset['state'] = 'seen'
      observer.disconnect()
    },
    { threshold: 0.35 },
  )
  node.dataset['state'] = 'armed'
  observer.observe(node)
  return () => observer.disconnect()
}
