import { pageMetadata } from "@/lib/seo";
import { PrivacyPage } from "@/components/pages/legal/legal-pages";

export const metadata = pageMetadata("/privacy");

export default function Page() {
  return <PrivacyPage />;
}
