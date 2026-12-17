import type { Metadata, Viewport } from "next";
import { GeistMono } from "geist/font/mono";
import { GeistSans } from "geist/font/sans";
import "./globals.css";
import { SiteJsonLd } from "@/lib/jsonld";
import { PageViews } from "@/components/PageViews";
import { ProductAnalytics } from "@/components/ProductAnalytics";
import { CmsProvider } from "@/components/cms/CmsProvider";
import { esbuild, inter } from "@/components/site/fonts";
import { TopbarProvider } from "@/contexts/topbar-context";
import { OG_IMAGE, SITE_DESCRIPTION, SITE_NAME, SITE_TITLE, SITE_URL, pageTitle } from "@/lib/site";

/**
 * `metadataBase` is the line that makes everything else work. Without it Next
 * emits relative URLs for og:image and canonical, and a relative og:image is
 * simply ignored by every scraper that reads it, which is why this site had no
 * link preview at all.
 */
export const metadata: Metadata = {
  metadataBase: new URL(SITE_URL),
  title: {
    default: SITE_TITLE,
    // Pages carry their own full title, already suffixed. This template only
    // catches anything that sets a bare string.
    template: pageTitle("%s"),
  },
  description: SITE_DESCRIPTION,
  applicationName: SITE_NAME,
  referrer: "strict-origin-when-cross-origin",
  authors: [{ name: SITE_NAME, url: SITE_URL }],
  creator: SITE_NAME,
  publisher: SITE_NAME,
  alternates: { canonical: SITE_URL },
  robots: {
    index: true,
    follow: true,
    googleBot: {
      index: true,
      follow: true,
      "max-image-preview": "large",
      "max-snippet": -1,
      "max-video-preview": -1,
    },
  },
  openGraph: {
    type: "website",
    siteName: SITE_NAME,
    locale: "en_US",
    url: SITE_URL,
    title: SITE_TITLE,
    description: SITE_DESCRIPTION,
    images: [
      {
        url: OG_IMAGE.url,
        width: OG_IMAGE.width,
        height: OG_IMAGE.height,
        alt: OG_IMAGE.alt,
      },
    ],
  },
  twitter: {
    card: "summary_large_image",
    title: SITE_TITLE,
    description: SITE_DESCRIPTION,
    images: [OG_IMAGE.url],
  },
  formatDetection: { telephone: false, address: false, email: false },
};

export const viewport: Viewport = {
  width: "device-width",
  initialScale: 1,
  // The site is authored light. Saying so stops a browser in dark mode from
  // painting its own dark ground behind a light page for the first frame.
  //
  // `only light` rather than `light`, because the bare keyword does not stop
  // Chrome's automatic dark theme, which then inverted the hero's type and
  // left the film behind it pale. app/globals.css carries the reasoning and
  // the same value in the cascade.
  colorScheme: "only light",
  themeColor: "#ffffff",
};

export default function RootLayout({ children }: { children: React.ReactNode }) {
  return (
    <html
      lang="en"
      className={`${inter.variable} ${esbuild.variable} ${GeistSans.variable} ${GeistMono.variable}`}
    >
      <head>
        {/* Rendered server side and present in the HTML a crawler receives.
            Most AI crawlers do not execute JavaScript, so structured data
            injected on the client is structured data nobody reads. */}
        <SiteJsonLd />
      </head>
      <body className="font-sans antialiased">
        {/* Keyboard users land here first. The header is a multi-level menu, so
            without this the first dozen tab stops are navigation on every page. */}
        <a href="#main" className="skip-to-content">
          Skip to content
        </a>
        <CmsProvider>
          <TopbarProvider>{children}</TopbarProvider>
        </CmsProvider>
        {/* One page view per route, and nothing else. No cookie and no vendor:
            www/lib/beacon.ts is the whole of what this one sends and the whole
            of what it does not. */}
        <PageViews />
        {/* The other half, and the one with a vendor in it. Autocapture and
            session replay through PostHog, behind the same switch and the same
            browser signals as the beacon above, with every input value masked.
            www/lib/posthog.ts lists what a recording holds and what it never
            sees. It fetches nothing at all for a reader who has opted out. */}
        <ProductAnalytics />
      </body>
    </html>
  );
}
