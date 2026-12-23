import { SiteLayout } from "@/components/layout/SiteLayout";
import CaseStudiesPage from "@/components/pages/case-studies/case-studies-page";
import { PageJsonLd } from "@/lib/jsonld";
import { pageMetadata } from "@/lib/seo";

export const metadata = pageMetadata("/case-studies");

export default function Page() {
  return (
    <SiteLayout overlay={false}>
      <PageJsonLd path="/case-studies" />
      <CaseStudiesPage />
    </SiteLayout>
  );
}
