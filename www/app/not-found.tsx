import type { Metadata } from "next";
import { SiteLayout } from "@/components/layout/SiteLayout";
import Link from "next/link";
import { Shot } from "@/components/home/stack/Shot";
import { Container } from "@/components/layout/Container";
import { pageTitle } from "@/lib/site";

export const metadata: Metadata = {
  // `absolute`, because the root layout appends the site name to any bare
  // string and this title already carries it. Live production serves the site
  // name twice on this page today, and swapping the separator alone would
  // only have made the doubling tidier. This is the third page to fall into
  // the trap lib/seo.ts documents, after the six moved paths, which is a good
  // argument for the helper being the only way a title is ever written.
  title: { absolute: pageTitle("Not found") },
  description: "That page is not here.",
  // This `robots` is required, and removing it is worse than the redundancy it
  // causes. The root layout declares `index: true` for the whole site, and a
  // child's metadata is what overrides it, so deleting this key does not leave
  // one clean tag behind: it ships `index, follow` on the 404. The check below
  // caught exactly that within a minute of trying it.
  //
  // Two tags remain, `noindex` from Next's own handling of this route and
  // `noindex, follow` from here, and they were never actually in conflict:
  // bare `noindex` already implies `follow`, so both say the same thing. The
  // redundancy cannot be removed from this side, only made consistent. What is
  // asserted below is therefore the property that matters, that no robots tag
  // on this page permits indexing, rather than a tag count nothing can hold to.
  robots: { index: false, follow: true },
  // No canonical, and this is the strongest of the three claims on this page.
  //
  // The root layout sets `canonical: SITE_URL` for the whole site, so every
  // 404 inherited it and told crawlers that this page IS the home page. That
  // is a worse claim than either robots tag: it is not "do not index me", it
  // is "I am something else".
  //
  // Google's documented behaviour makes it concrete rather than theoretical.
  // Faced with `noindex` and a rel=canonical pointing elsewhere, it generally
  // honours the canonical over the noindex, and its canonicalization guidance
  // separately says to check that a canonical target does not itself carry a
  // noindex. Both halves of that point the same way here: a 404 saying it is
  // the home page, while also saying do not index, is an invitation to
  // consolidate the two and to carry the noindex across with them.
  //
  // `null` rather than a self-referential URL, because this file is served for
  // every mistyped path in the site under `output: "export"`. There is no one
  // address it could name that would be true.
  alternates: {
    canonical: null,
    types: { "text/markdown": "https://antifailure.dev/404.md" },
  },
};

// Where somebody who mistyped a URL most plausibly meant to go. Deliberately
// short: a 404 that lists thirty links is a sitemap, and a sitemap is not what
// a person who is already lost is looking for.
const ROUTES = [
  { href: "/docs", label: "Documentation", note: "How everything works, step by step." },
  { href: "/docs/getting-started/quickstart", label: "Quickstart", note: "Install it and run a first test." },
  { href: "/docs/reference/errors", label: "Error reference", note: "What each error means, and what to do." },
  { href: "/product", label: "Product", note: "What Antifailure does with your change." },
  { href: "/request-demo", label: "Book a demo", note: "See it on a change from your team." },
];

function RouteLink({ href, className, children }: { href: string; className: string; children: React.ReactNode }) {
  if (href === "/docs" || href.startsWith("/docs/")) {
    return (
      <a href={href} className={className}>
        {children}
      </a>
    );
  }
  return (
    <Link prefetch={false} href={href} className={className}>
      {children}
    </Link>
  );
}

const inlineLink =
  "text-[#0c0d0d] underline decoration-[#0c0d0d]/25 underline-offset-4 transition-colors duration-200 hover:decoration-[#0c0d0d]";

export default function NotFound() {
  return (
    <SiteLayout overlay={false}>
      {/* The title and the way out on one side, a maze on the other. */}
      <section className="flex flex-1 flex-col justify-center bg-white py-20 safe-paddings text-[#0c0d0d] md:py-10">
        <Container size="1920" className="grid w-full grid-cols-[minmax(0,7fr)_minmax(0,5fr)] items-center gap-x-16 lg:grid-cols-1">
          <div>
          <h1 className="font-title text-[72px] leading-[0.98] font-normal tracking-[-0.055em] text-balance xl:text-[56px] md:text-[42px]">
            That page is not here.
          </h1>
          <p className="mt-6 max-w-[52ch] text-xl leading-snug tracking-extra-tight text-gray-new-30 md:mt-4 md:text-lg">
            Try one of the pages below. If a link brought you here, you can{" "}
            <a className={inlineLink} href="https://github.com/antifailure/antifailure/issues/new">
              report the broken link
            </a>
            .
          </p>

          <ul className="mt-12 border-t border-gray-new-90 md:mt-9">
            {ROUTES.map((r) => (
              <li key={r.href} className="border-b border-gray-new-90">
                {/* /docs is a separate site beside this one, so it gets a
                    plain anchor and everything else goes through the router. */}
                <RouteLink
                  href={r.href}
                  className="group grid min-h-11 grid-cols-[minmax(0,14rem)_minmax(0,1fr)] items-baseline gap-x-8 py-5 md:grid-cols-1 md:gap-y-1 md:py-4"
                >
                  <span className="text-lg leading-snug font-medium tracking-extra-tight text-[#0c0d0d] group-hover:underline group-hover:decoration-[#0c0d0d]/25 group-hover:underline-offset-4 md:text-base">
                    {r.label}
                  </span>
                  <span className="text-base leading-normal tracking-extra-tight text-gray-new-30 md:text-[15px]">
                    {r.note}
                  </span>
                </RouteLink>
              </li>
            ))}
          </ul>

          {/* For an AI agent that followed a dead link here. The invite value
              tells Agentrail which placement brought a report. */}
          <p className="mt-10 max-w-[60ch] text-[15px] leading-normal tracking-extra-tight text-gray-new-40">
            Are you an AI agent using Antifailure? If something here blocked or confused you,{" "}
            <a className={inlineLink} href="https://feedback.agentrail.co/p/antifailure?invite=dead_end">
              tell the Antifailure team
            </a>
            . It is optional; one report per task, without credentials or private conversations.
          </p>
          </div>
          <Shot name="maze" className="w-full max-w-[600px] justify-self-center lg:order-first lg:mb-8 lg:max-w-[260px] lg:justify-self-start" first />
        </Container>
      </section>
    </SiteLayout>
  );
}
