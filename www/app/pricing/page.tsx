import { pageMetadata } from "@/lib/seo";
import { FaqJsonLd, PageJsonLd } from "@/lib/jsonld";
import { SiteLayout } from "@/components/layout/SiteLayout";
import Cta from "@/components/home/cta";
import Faq from "@/components/pages/pricing/faq";
import { FreePlan, Usage } from "@/components/pages/pricing/features";
import Hero from "@/components/pages/pricing/hero";
import Plans from "@/components/pages/pricing/table";
import { FAQ } from "@/components/pages/pricing/data";

export const metadata = pageMetadata("/pricing");

/**
 * The FAQPage markup carries the same answers the accordion renders, as text.
 *
 * An answer here is HTML because two of them link to the quickstart and the
 * license, and the markup must be the words a reader can see rather than the
 * tags around them: marking up text a reader cannot see is cloaking, and it
 * gets the markup ignored. Every answer is in the DOM whether or not its item
 * is open, so a crawler that never clicks still reads all of them.
 */
const htmlToText = (html: string) =>
  html
    .replace(/<\/p>/g, "$& ")
    .replace(/<[^>]+>/g, "")
    .replace(/\s+/g, " ")
    .trim();

export default function Page() {
  return (
    <SiteLayout overlay={false}>
      <PageJsonLd path="/pricing" />
      <FaqJsonLd
        path="/pricing"
        entries={FAQ.map(({ question, answer }) => ({ question, answer: htmlToText(answer) }))}
      />
      <Hero />
      <Plans className="mt-[200px] scroll-mt-5 xl:mt-[184px] lg:mt-40 md:mt-[120px]" />
      <FreePlan />
      <Usage />
      <Faq />
      <div className="mt-[183px] xl:mt-[168px] lg:mt-[145px] md:mt-[90px]">
        <Cta />
      </div>
    </SiteLayout>
  );
}
