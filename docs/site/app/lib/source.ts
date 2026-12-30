import { loader } from 'fumadocs-core/source';
import { pageSchema } from 'fumadocs-core/source/schema';
import { defineDocs } from 'fumadocs-mdx/macro';
import { i18n } from './i18n';
import { docsRoute } from './shared';

const { description } = pageSchema.shape;
const title = pageSchema.shape.title.unwrap();

export const docs = defineDocs({
  dir: 'content/docs',
  docs: { async: true, schema: pageSchema.extend({ title, updated: title, seoTitle: description }) },
});

export const source = loader({
  source: docs.toFumadocsSource(),
  baseUrl: docsRoute,
  i18n,
});
