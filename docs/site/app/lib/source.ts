import { loader } from 'fumadocs-core/source';
import { pageSchema } from 'fumadocs-core/source/schema';
import { defineDocs } from 'fumadocs-mdx/macro';
import { i18n } from './i18n';
import { docsRoute } from './shared';

const { title, description } = pageSchema.shape;

export const docs = defineDocs({
  dir: 'content/docs',
  docs: { async: true, schema: pageSchema.extend({ updated: title, seoTitle: description }) },
});

export const source = loader({
  source: docs.toFumadocsSource(),
  baseUrl: docsRoute,
  i18n,
});
