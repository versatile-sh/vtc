import { Wordmark } from '@/kit';
import { appName } from '@/lib/shared';

/** The word versatile in its own letters beside the name of this site. */
export function Logo() {
  return (
    <span className="site-mark">
      <Wordmark decorative />
      <span>{appName}</span>
    </span>
  );
}
