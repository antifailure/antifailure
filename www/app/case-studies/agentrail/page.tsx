import { AgentrailCaseStudyPage } from "@/components/pages/case-studies/Agentrail";
import { pageMetadata } from "@/lib/seo";

export const metadata = pageMetadata("/case-studies/agentrail");

export default function Page() {
  return <AgentrailCaseStudyPage />;
}