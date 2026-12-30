import { Family, SiteFooter as Footer } from '@/kit';
import { clay } from '@/kit/clay-pieces';
import type { Lang } from '@/lib/i18n';
import { PHRASE } from '@/lib/phrase';
import { site, words } from '@/lib/site';
import { waysOf } from '@/lib/ways';

/** The foot of every page: who makes it, where everything is, the other products and the phrase of the site. */
export function SiteFooter({ lang }: { lang: Lang }) {
  const w = words[lang];
  return (
    <Footer
      say={
        <p>
          {w.by} <a href="https://versatile.sh">versatile.sh</a>
        </p>
      }
      round={[{ href: site.org, icon: 'github-logo', label: 'GitHub' }]}
      columns={[
        { title: w.docs, ways: waysOf(lang) },
        {
          title: w.project,
          ways: [
            { href: site.repo, label: w.repo },
            { href: `${site.repo}/blob/main/LICENSE`, label: w.licence },
            { href: site.org, label: w.org },
          ],
        },
      ]}
      outline={PHRASE.name}
    >
      <Family lang={lang} pieces={{ versatile: clay.ballTiny, vxc: clay.platypusTiny, live: clay.cameraTiny, mitoshi: clay.binocularsTiny }} />
    </Footer>
  );
}
