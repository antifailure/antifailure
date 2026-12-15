import { CaseStudiesHubPage } from "@/components/pages/case-studies/Hub";
import { pageMetadata } from "@/lib/seo";

export const metadata = pageMetadata("/case-studies");

export default function Page() {
  return <CaseStudiesHubPage />;
}