import { createFromSource } from 'fumadocs-core/search/server';
import { source } from '@/lib/source';

const server = createFromSource(source, {
  localeMap: {
    en: { language: 'english' },
    pt: { language: 'portuguese' },
  },
});

export async function loader() {
  return server.staticGET();
}
