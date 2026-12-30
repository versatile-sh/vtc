/** Starts every animation below a node once more, from its first moment. The animations need `both` as their fill. */
export function playAgain(node: Element | null) {
  for (const one of node?.getAnimations({ subtree: true }) ?? []) {
    one.currentTime = 0
    one.play()
  }
}
