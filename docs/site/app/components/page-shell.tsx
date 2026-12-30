import { Suspense, type ReactNode } from 'react';
import { SiteFooter } from '@/components/site-footer';
import { SiteHeader } from '@/components/site-header';
import { useLang } from '@/lib/use-lang';

/** A page outside the docs: the header, its content as the main landmark, and the footer. */
export function PageShell({ children }: { children: ReactNode }) {
  const lang = useLang();
  return (
    <div className="site">
      <SiteHeader />
      <main id="main">{children}</main>
      <Suspense>
        <SiteFooter lang={lang} />
      </Suspense>
    </div>
  );
}
