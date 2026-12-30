import defaultMdxComponents from 'fumadocs-ui/mdx';
import type { MDXComponents } from 'mdx/types';
import { useParams } from 'react-router';
import { i18n } from '@/lib/i18n';

/** A link written as /docs/name leads to that page in the language being read. */
function PageLink(props: React.ComponentProps<'a'>) {
  const { lang } = useParams();
  const Link = defaultMdxComponents.a;
  const local = lang && lang !== i18n.defaultLanguage && props.href?.startsWith('/docs');
  return <Link {...props} href={local ? `/${lang}${props.href}` : props.href} />;
}

/** What a page may use without importing it. */
export function getMDXComponents(components?: MDXComponents) {
  return {
    ...defaultMdxComponents,
    a: PageLink,
    ...components,
  } satisfies MDXComponents;
}

export const useMDXComponents = getMDXComponents;

declare global {
  type MDXProvidedComponents = ReturnType<typeof getMDXComponents>;
}
