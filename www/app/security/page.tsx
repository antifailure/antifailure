import { SiteLayout } from "@/components/layout/SiteLayout";
import SecurityContent from "@/components/pages/security/security";
import { PageJsonLd } from "@/lib/jsonld";
import { pageMetadata } from "@/lib/seo";

export const metadata = pageMetadata("/security");

/**
 * The security policy. SECURITY.md at the repository root is the source; this
 * page lays it out and links back to it. A claim belongs here only once it can
 * be checked against the repository, and the component says where it departs
 * from the file and why.
 */
export default function SecurityPage() {
  return (
    <SiteLayout overlay={false}>
      <PageJsonLd path="/security" />
      <SecurityContent />
    </SiteLayout>
  );
}
