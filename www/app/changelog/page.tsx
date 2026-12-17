import { SiteLayout } from "@/components/layout/SiteLayout";
import Changelog from "@/components/pages/changelog/changelog";
import { changelogView, formatDay, frozenCutoff } from "@/lib/changelog";
import { PageJsonLd } from "@/lib/jsonld";
import { pageMetadata } from "@/lib/seo";

export const metadata = pageMetadata("/changelog");

/**
 * The changelog, read from git at build time.
 *
 * changelogView() is the commits after the frozen cutoff grouped by day plus
 * every archived fragment grouped by category; the page component only lays
 * it out. Nothing here is a copy, so a commit that lands on main is on this
 * page the next time the site builds.
 */
export default function ChangelogPage() {
  const cutoff = frozenCutoff();
  return (
    <SiteLayout overlay={false}>
      <PageJsonLd path="/changelog" />
      <Changelog view={changelogView()} cutoffLabel={cutoff ? formatDay(cutoff.date.slice(0, 10)) : null} />
    </SiteLayout>
  );
}
