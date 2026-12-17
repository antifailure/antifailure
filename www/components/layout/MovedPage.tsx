import type { Metadata } from "next";
import type { ReactNode } from "react";
import { SiteLayout } from "@/components/layout/SiteLayout";
import { Button } from "@/components/layout/Button";
import { Container } from "@/components/layout/Container";

/**
 * A page that has moved, for a host that serves the 301 and a client that may
 * not get one.
 *
 * The production host redirects these in public/staticwebapp.config.json, so
 * almost nobody reaches the markup below. It exists anyway for two reasons.
 * The build is `output: "export"`, which refuses next.config redirects because
 * there is no server to evaluate them, so the app itself has no other way to
 * answer these paths. And a preview or a local `next start` serves the static
 * files without the host config, where a missing page is a 404 on a URL that
 * is in somebody's bookmarks.
 *
 * Deletion was the alternative and it is worse. Five of these six paths were
 * in the sitemap and are indexed, so removing them turns real inbound links
 * into 404s and throws away whatever they had earned. A 301 keeps the link and
 * lands the reader on the page that answers what they came for.
 */
export function movedMetadata(to: string, title: string): Metadata {
  return {
    // `absolute`, for the same reason pageMetadata uses it: the root layout
    // appends the site name to any bare string, and these titles are built by
    // pageTitle and already carry it. Without this the six moved paths shipped
    // <title>Load · Antifailure · Antifailure</title>, which is what a
    // 301 hop shows in a browser tab for the moment it is on screen.
    title: { absolute: title },
    robots: { index: false, follow: true },
    alternates: { canonical: to },
  };
}

const inlineLink =
  "text-[#0c0d0d] underline decoration-[#0c0d0d]/25 underline-offset-4 transition-colors duration-200 hover:decoration-[#0c0d0d]";

/**
 * Rendered in the site's frame, in the redesign's static page: the title in
 * the display face, one sentence saying where the page went, and the same
 * destination as a button. It used to be one grey sentence on an otherwise
 * empty screen with no header, which on the rare client that does not follow
 * the redirect looked like a page that had failed to load.
 *
 * `title` names the destination, `label` is how the sentence refers to it,
 * `action` is the button, and `note` is an optional second line for a page
 * with a second way forward.
 */
export function MovedPage({
  to,
  label,
  title,
  action,
  note,
}: {
  to: string;
  label: string;
  title: string;
  action: string;
  note?: ReactNode;
}) {
  return (
    <>
      <script
        dangerouslySetInnerHTML={{ __html: `location.replace(${JSON.stringify(to)});` }}
      />
      <SiteLayout overlay={false}>
        <section className="flex flex-1 flex-col justify-center bg-white py-40 safe-paddings text-[#0c0d0d] 2xl:py-36 xl:py-28 lg:py-20 md:py-12">
          <Container size="860">
            <h1 className="font-title text-6xl leading-[0.95] font-medium tracking-extra-tight text-balance xl:text-[56px] lg:text-5xl md:text-4xl">
              {title}
            </h1>
            <p className="mt-6 text-xl leading-snug tracking-extra-tight text-gray-new-30 md:mt-4 md:text-lg">
              This page moved to{" "}
              {/* A plain anchor: the destination is often another site, and
                  this page is about to be replaced by it anyway. */}
              <a href={to} className={inlineLink}>
                {label}
              </a>
              .
            </p>
            <Button href={to} theme="filled" className="mt-9 md:mt-7 md:w-full">
              {action}
            </Button>
            {note ? (
              <p className="mt-7 text-base leading-normal tracking-extra-tight text-gray-new-30">{note}</p>
            ) : null}
          </Container>
        </section>
      </SiteLayout>
    </>
  );
}
