import { cx, vars } from './cx'

export type ClayPiece = { src: string; half?: string; width: number; height: number }

const HALF = 320

type ClayProps = {
  piece: ClayPiece
  /** How wide it is shown, as a CSS length. */
  size?: string
  /** The width a piece of the first screen has when its style sheet sets it, so that a phone loads the smaller picture. */
  shown?: string
  /** Only for a piece that says something the text does not. */
  alt?: string
  /** The piece of the first screen: it is loaded before everything else. */
  first?: boolean
  arrives?: boolean
  /** It lies flat or hangs, so it has no shadow under it. */
  lies?: boolean
  /** It stands at the foot of a square, so that what follows pieces of different shapes starts at one height. */
  square?: boolean
  className?: string
}

/** One object of modelling clay. It leans when pointed at and is squashed when pressed, always in one smooth movement. */
export const Clay = ({
  piece,
  size,
  shown = size?.includes('%') ? undefined : size,
  alt = '',
  first,
  arrives,
  lies,
  square,
  className,
}: ClayProps) => (
  <span
    className={cx('k-clay', className)}
    data-arrives={arrives || undefined}
    data-lies={lies || undefined}
    data-square={square || undefined}
    style={size ? vars({ '--clay': size }) : undefined}
  >
    <img
      src={piece.src}
      srcSet={piece.half && `${piece.half} ${HALF}w, ${piece.src} ${piece.width}w`}
      sizes={piece.half && (first ? (shown ?? '12rem') : 'auto, 12rem')}
      width={piece.width}
      height={piece.height}
      alt={alt}
      draggable={false}
      decoding={first ? 'sync' : 'async'}
      loading={first ? 'eager' : 'lazy'}
      fetchPriority={first ? 'high' : 'auto'}
    />
  </span>
)
