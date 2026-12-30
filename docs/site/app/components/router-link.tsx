import type { ComponentProps } from 'react';
import { Link } from 'react-router';

/** The link of the kit and of fumadocs: the router's for a page of this site, a plain anchor for anything else. */
export function RouterLink({ href, prefetch: _prefetch, ...props }: ComponentProps<'a'> & { prefetch?: boolean }) {
  if (href === undefined || !href.startsWith('/') || href.startsWith('/artifacts/')) return <a href={href} {...props} />;
  return <Link to={href} {...props} />;
}
