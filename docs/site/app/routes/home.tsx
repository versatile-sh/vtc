import { Suspense } from 'react';
import type { Route } from './+types/home';
import { PageShell } from '@/components/page-shell';
import { Close } from '@/home/close';
import { copy } from '@/home/copy';
import { Hero } from '@/home/hero';
import { Proof } from '@/home/proof';
import { Reach } from '@/home/reach';
import { Runners } from '@/home/runners';
import { Status } from '@/home/status';
import '@/home/hero.css';
import '@/home/home.css';
import { langOf } from '@/lib/i18n';
import { homeSeo } from '@/lib/seo';

function pageData(params: { lang?: string }) {
  if (params.lang && params.lang !== 'pt') throw new Response('Not found', { status: 404 });
  return { lang: langOf(params.lang) };
}

export function loader({ params }: Route.LoaderArgs) {
  return pageData(params);
}

export function clientLoader({ params }: Route.ClientLoaderArgs) {
  return pageData(params);
}

export function meta({ loaderData }: Route.MetaArgs) {
  return homeSeo(loaderData?.lang ?? 'en');
}

export default function Home({ loaderData }: Route.ComponentProps) {
  const { lang } = loaderData;
  const words = copy[lang];
  return (
    <PageShell>
      <Hero lang={lang} words={words.hero} />
      <div className="k-wide">
        <Suspense>
          <Proof lang={lang} words={words.proof} />
        </Suspense>
        <Suspense>
          <Reach lang={lang} words={words.reach} />
        </Suspense>
        <Suspense>
          <Runners lang={lang} words={words.runners} />
        </Suspense>
        <Suspense>
          <Status lang={lang} words={words.status} />
        </Suspense>
        <Suspense>
          <Close lang={lang} words={words.close} />
        </Suspense>
      </div>
    </PageShell>
  );
}
