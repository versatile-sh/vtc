import type { ComponentProps } from 'react';
import { SiteHeader } from '@/components/site-header';
import { DocsMenu } from '@/kit/docs/docs-menu';
import { words } from '@/lib/site';
import { useLang } from '@/lib/use-lang';

/** The header slot of the docs layout: the site header with the button of the docs menu. */
export function DocsHeader(props: ComponentProps<'header'>) {
  return <SiteHeader {...props} leading={<DocsMenu label={words[useLang()].docsMenu} />} />;
}
