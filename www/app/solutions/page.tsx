import { SiteLayout } from "@/components/layout/SiteLayout";
import SolutionsPage from "@/components/pages/solutions/solutions-page";
import { PageJsonLd } from "@/lib/jsonld";
import { pageMetadata } from "@/lib/seo";

export const metadata = pageMetadata("/solutions");

export default function Page() {
  return (
    <SiteLayout overlay={false}>
      <PageJsonLd path="/solutions" />
      <SolutionsPage />
    </SiteLayout>
  );
}
