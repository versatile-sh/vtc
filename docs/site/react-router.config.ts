import type { Config } from '@react-router/dev/config';
import { glob } from 'node:fs/promises';
import { createGetUrl, getSlugs } from 'fumadocs-core/source';

const getUrl = createGetUrl('/docs');

export default {
  ssr: false,
  async prerender({ getStaticPaths }) {
    const paths = new Set<string>([...getStaticPaths(), '/', '/pt']);
    for await (const entry of glob('**/*.{md,mdx}', { cwd: 'content/docs' })) {
      const url = getUrl(getSlugs(entry.replace(/\.pt(\.mdx?)$/, '$1')));
      paths.add(url);
      paths.add(`/pt${url}`);
    }
    return [...paths];
  },
} satisfies Config;
