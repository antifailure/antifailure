import { SiteLayout } from "@/components/layout/SiteLayout";
import { HubHero, UseCaseCards } from "@/components/pages/solutions/hub";
import { PageJsonLd } from "@/lib/jsonld";
import { pageMetadata } from "@/lib/seo";

export const metadata = pageMetadata("/solutions");

export default function Page() {
  return (
    <SiteLayout overlay={false}>
      <PageJsonLd path="/solutions" />
      <div className="bg-[var(--af-paper)] text-[var(--af-ink)]">
        <HubHero />
        <UseCaseCards />
      </div>
    </SiteLayout>
  );
}
