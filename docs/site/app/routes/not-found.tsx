import { PageShell } from '@/components/page-shell';
import { Button, Clay, PageHead } from '@/kit';
import { clay } from '@/kit/clay-pieces';
import { prefix } from '@/lib/i18n';
import { appName } from '@/lib/shared';
import { words } from '@/lib/site';
import { useLang } from '@/lib/use-lang';

/** The title of the page not found, which search engines must leave out. */
function NotFoundMeta() {
  const lang = useLang();
  return (
    <>
      <title>{`${words[lang].notFound} · ${appName}`}</title>
      <meta name="robots" content="noindex" />
    </>
  );
}

export default function NotFound() {
  const lang = useLang();
  const w = words[lang];
  return (
    <PageShell>
      <NotFoundMeta />
      <div className="k-wide site-lost">
        <Clay piece={clay.unplugged} size="clamp(10rem, 24vw, 16rem)" first arrives />
        <PageHead name={w.notFound}>
          <Button main size="large" href={`${prefix(lang)}/docs`}>
            {w.back}
          </Button>
        </PageHead>
      </div>
    </PageShell>
  );
}
