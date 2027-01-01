import { SiteLayout } from "@/components/layout/SiteLayout";
import ComparePage from "@/components/pages/compare/compare-page";
import { PageJsonLd } from "@/lib/jsonld";
import { pageMetadata } from "@/lib/seo";

export const metadata = pageMetadata("/compare");

export default function Page() {
  return (
    <SiteLayout overlay={false}>
      <PageJsonLd path="/compare" />
      <ComparePage />
    </SiteLayout>
  );
}
