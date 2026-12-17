import { pageMetadata } from "@/lib/seo";
import { TermsPage } from "@/components/pages/legal/legal-pages";

export const metadata = pageMetadata("/terms");

export default function Page() {
  return <TermsPage />;
}
