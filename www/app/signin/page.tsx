import { pageMetadata } from "@/lib/seo";
import { AuthScreen } from "@/components/AuthScreen";
import { ChromeProvider } from "@/components/Chrome";
import { SiteLayout } from "@/components/layout/SiteLayout";

export const metadata = pageMetadata("/signin");

export default function SignInPage() {
  return (
    // Inside SiteLayout like every other page, which also gives it the <main
    // id="main"> landmark the root layout's skip link points at. It used to
    // render the screen bare, with no landmark at all, and the skip link
    // pointed at an anchor that did not exist on it.
    <SiteLayout overlay={false}>
      <ChromeProvider>
        <AuthScreen />
      </ChromeProvider>
    </SiteLayout>
  );
}
