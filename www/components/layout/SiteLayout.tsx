import type { ReactNode } from "react";
import Footer from "@/components/shared/footer";
import Header from "@/components/shared/header";
import Topbar from "@/components/shared/topbar";
import { cn } from "@/lib/cn";
import { SitewideSections } from "@/components/cms/SitewideSections";

/**
 * Every page's frame: the announcement bar, the header, the page and the
 * footer.
 *
 * `overlay` is the home page's header, which sits sticky over the first
 * screen instead of taking its own row. The skip link is in the root layout
 * and lands on `#main`, which check-seo asserts on every built page.
 */
export function SiteLayout({
  children,
  closing,
  overlay = true,
  className,
}: {
  children: ReactNode;
  closing?: ReactNode;
  overlay?: boolean;
  className?: string;
}) {
  return (
    <>
      <Topbar />
      <div className="relative flex min-h-[calc(100vh-36px)] lg:min-h-[calc(100vh-44px)] flex-col">
        <Header isSticky isStickyOverlay={overlay} />
        <main id="main" tabIndex={-1} className={cn("flex min-w-0 flex-1 flex-col", className)}>
          <SitewideSections closing={closing}>{children}</SitewideSections>
        </main>
        <Footer />
      </div>
    </>
  );
}
