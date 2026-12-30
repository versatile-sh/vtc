import type { ClayPiece } from '@/kit';
import { clay } from '@/kit/clay-pieces';

/** By slug. A piece means something on its page; add its name to kit.config.json and sync before using it here. */
const pieces: Record<string, ClayPiece> = {
  '': clay.sproutTiny,
  'how-it-works': clay.gearsTiny,
  'split-go': clay.cutterTiny,
  'ci-matrix': clay.chainTiny,
  proof: clay.magnifierTiny,
  'select-and-trust': clay.signpostTiny,
  limits: clay.gaugeTiny,
  configuration: clay.toolboxTiny,
  records: clay.stopwatchTiny,
  commands: clay.bookTiny,
  security: clay.padlockTiny,
  trust: clay.clipboardTiny,
};

/** The clay object that opens a page of the docs. */
export const clayOf = (slug: string) => {
  const piece = pieces[slug];
  return piece && { piece, size: '6rem' };
};
