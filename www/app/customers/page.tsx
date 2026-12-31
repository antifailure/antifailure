import { SiteLayout } from "@/components/layout/SiteLayout";
import CustomersPage from "@/components/pages/customers/customers-page";
import { PageJsonLd } from "@/lib/jsonld";
import { pageMetadata } from "@/lib/seo";

export const metadata = pageMetadata("/customers");

export default function Page() {
  return (
    <SiteLayout overlay={false}>
      <PageJsonLd path="/customers" />
      <CustomersPage />
    </SiteLayout>
  );
}
