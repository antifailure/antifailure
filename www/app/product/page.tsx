import { SiteLayout } from "@/components/layout/SiteLayout";
import Cta from "@/components/home/cta";
import Architecture from "@/components/pages/product/architecture";
import Conditions from "@/components/pages/product/conditions";
import Configuration from "@/components/pages/product/configuration";
import Customer from "@/components/pages/product/customer";
import Faq from "@/components/pages/product/faq";
import Hero from "@/components/pages/product/hero";
import Rehearsal from "@/components/pages/product/rehearsal";
import Verdicts from "@/components/pages/product/verdicts";
import { PageJsonLd } from "@/lib/jsonld";
import { pageMetadata } from "@/lib/seo";

export const metadata = pageMetadata("/product");

export default function Page() {
  return (
    <SiteLayout overlay={false} closing={<Cta />}>
      <PageJsonLd path="/product" />
      <Hero />
      <Architecture />
      <Rehearsal />
      <Conditions />
      <Configuration />
      <Verdicts />
      <Customer />
      <Faq />
    </SiteLayout>
  );
}
