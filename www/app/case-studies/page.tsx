import { SiteLayout } from "@/components/layout/SiteLayout";
import Cta from "@/components/home/cta";
import Hero from "@/components/pages/case-studies/hero";
import Testimonials from "@/components/pages/case-studies/testimonials";
import { PageJsonLd } from "@/lib/jsonld";
import { pageMetadata } from "@/lib/seo";

export const metadata = pageMetadata("/case-studies");

export default function Page() {
  return (
    <SiteLayout overlay={false} closing={<Cta />}>
      <PageJsonLd path="/case-studies" />
      <Hero />
      <Testimonials />
    </SiteLayout>
  );
}
