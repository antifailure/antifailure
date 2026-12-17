import { SiteLayout } from "@/components/layout/SiteLayout";
import AgentrailPage from "@/components/pages/case-studies/agentrail-page";
import { PageJsonLd } from "@/lib/jsonld";
import { pageMetadata } from "@/lib/seo";

export const metadata = pageMetadata("/case-studies/agentrail");

export default function Page() {
  return (
    <SiteLayout overlay={false}>
      <PageJsonLd path="/case-studies/agentrail" />
      <AgentrailPage />
    </SiteLayout>
  );
}
