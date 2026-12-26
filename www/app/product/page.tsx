import { SiteLayout } from "@/components/layout/SiteLayout";
import ProductPage from "@/components/pages/product/product-page";
import { PageJsonLd } from "@/lib/jsonld";
import { pageMetadata } from "@/lib/seo";

export const metadata = pageMetadata("/product");

export default function Page() {
  return (
    <SiteLayout overlay={false}>
      <PageJsonLd path="/product" />
      <ProductPage />
    </SiteLayout>
  );
}
