import { pageMetadata } from "@/lib/seo";
import { AuthScreen } from "@/components/AuthScreen";
import { ChromeProvider } from "@/components/Chrome";
import { SiteLayout } from "@/components/layout/SiteLayout";

export const metadata = pageMetadata("/signup");

export default function SignUpPage() {
  return (
    <SiteLayout overlay={false}>
      <ChromeProvider>
        <AuthScreen mode="signup" />
      </ChromeProvider>
    </SiteLayout>
  );
}
