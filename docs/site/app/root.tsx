import { isRouteErrorResponse, Links, Meta, Outlet, Scripts, ScrollRestoration } from 'react-router';
import { RootProvider } from 'fumadocs-ui/provider/react-router';
import { i18nProvider } from 'fumadocs-ui/i18n';
import type { Route } from './+types/root';
import './app.css';
import skin from '@/kit/matter/skin.webp?url';
import textFont from '@/kit/fonts/noto-sans-400.woff2?url';
import titleFont from '@/kit/fonts/space-grotesk.woff2?url';
import { PageShell } from '@/components/page-shell';
import { RouterLink } from '@/components/router-link';
import SearchDialog from '@/components/search-gate';
import { SkipLink } from '@/components/skip-link';
import { LinkProvider, PageHead, themeScript } from '@/kit';
import { hreflang } from '@/lib/i18n';
import { translations } from '@/lib/layout.shared';
import { site, words } from '@/lib/site';
import { useLang } from '@/lib/use-lang';
import NotFound from './routes/not-found';

export const links: Route.LinksFunction = () => [
  { rel: 'icon', href: '/icon.svg', type: 'image/svg+xml' },
  { rel: 'alternate', type: 'text/plain', title: 'llms.txt', href: '/llms.txt' },
  { rel: 'preload', href: skin, as: 'image', type: 'image/webp', fetchPriority: 'high' },
  ...[titleFont, textFont].map((href) => ({
    rel: 'preload',
    href,
    as: 'font',
    type: 'font/woff2',
    crossOrigin: 'anonymous' as const,
  })),
];

export function Layout({ children }: { children: React.ReactNode }) {
  const lang = useLang();

  return (
    <html lang={hreflang[lang]} data-product={site.product} suppressHydrationWarning>
      <head>
        <meta charSet="utf-8" />
        <meta name="viewport" content="width=device-width, initial-scale=1" />
        <meta name="theme-color" content="#f8f8f9" suppressHydrationWarning />
        <script dangerouslySetInnerHTML={{ __html: themeScript }} />
        <Meta />
        <Links />
      </head>
      <body>
        <SkipLink label={words[lang].skip} />
        <LinkProvider link={RouterLink}>
          <RootProvider theme={{ enabled: false }} components={{ Link: RouterLink }} search={{ SearchDialog }} i18n={i18nProvider(translations, lang)}>
            {children}
          </RootProvider>
        </LinkProvider>
        <ScrollRestoration />
        <Scripts />
      </body>
    </html>
  );
}

/** Keeps the page handed out for an unknown address out of search results while the router loads. */
export function HydrateFallback() {
  return <meta name="robots" content="noindex" />;
}

export default function App() {
  return <Outlet />;
}

export function ErrorBoundary({ error }: Route.ErrorBoundaryProps) {
  if (isRouteErrorResponse(error) && error.status === 404) return <NotFound />;
  const details = isRouteErrorResponse(error) ? error.statusText : import.meta.env.DEV && error instanceof Error ? error.message : 'An unexpected error occurred.';
  return (
    <PageShell>
      <div className="k-wide">
        <PageHead name="Error" say={details} />
      </div>
    </PageShell>
  );
}
