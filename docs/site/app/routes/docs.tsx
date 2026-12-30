import type { Route } from './+types/docs';
import { DocsLayout } from 'fumadocs-ui/layouts/notebook';
import { DocsBody, DocsDescription, DocsPage, DocsTitle } from 'fumadocs-ui/layouts/notebook/page';
import { use } from 'react';
import { DocsHeader } from '@/components/docs-header';
import { useMDXComponents } from '@/components/mdx';
import { SiteFooter } from '@/components/site-footer';
import { Clay } from '@/kit';
import { clayOf } from '@/lib/doc-clay';
import { langOf } from '@/lib/i18n';
import { docsOptions } from '@/lib/layout.shared';
import { docsSeo } from '@/lib/seo';
import { appName } from '@/lib/shared';
import { docs, source } from '@/lib/source';

function pageData(params: { '*'?: string; lang?: string }) {
  if (params.lang && params.lang !== 'pt') throw new Response('Not found', { status: 404 });
  const slugs = (params['*'] ?? '').split('/').filter((v) => v.length > 0);
  const lang = langOf(params.lang);
  const page = source.getPage(slugs, lang);
  if (!page) throw new Response('Not found', { status: 404 });
  const { title, seoTitle, description = '', updated } = page.data;
  return { path: page.path, slug: slugs.join('/'), lang, title, seoTitle, description, updated };
}

export function loader({ params }: Route.LoaderArgs) {
  return pageData(params);
}

export async function clientLoader({ params }: Route.ClientLoaderArgs) {
  const data = pageData(params);
  await docs.getPage(data.path)?.preload();
  return data;
}

export function meta({ loaderData }: Route.MetaArgs) {
  if (!loaderData) return [{ title: appName }];
  const { slug, ...page } = loaderData;
  return docsSeo({ ...page, path: `/docs${slug ? `/${slug}` : ''}` });
}

function Content({ path, slug }: { path: string; slug: string }) {
  const page = docs.getPage(path);
  if (!page) throw new Error(`unknown page: ${path}`);

  const { toc } = use(page.load());
  const Mdx = page.body;
  const opening = clayOf(slug);

  return (
    <DocsPage toc={toc} full={page.full} breadcrumb={{ enabled: false }}>
      {opening ? <Clay className="k-doc-clay" {...opening} first /> : null}
      <DocsTitle id="main" lang="en">
        {page.title}
      </DocsTitle>
      <DocsDescription lang="en">{page.description}</DocsDescription>
      <DocsBody lang="en">
        <Mdx components={useMDXComponents()} />
      </DocsBody>
    </DocsPage>
  );
}

export default function Page({ loaderData }: Route.ComponentProps) {
  const { path, slug, lang } = loaderData;
  const pageTree = source.getPageTree(lang);

  return (
    <>
      <DocsLayout {...docsOptions(lang)} slots={{ ...docsOptions(lang).slots, header: DocsHeader }} tabs={false} tree={pageTree}>
        <Content key={path} path={path} slug={slug} />
      </DocsLayout>
      <SiteFooter lang={lang} />
    </>
  );
}
