import type { ReactNode } from "react";
import { Button } from "@/components/layout/Button";
import { PageJsonLd } from "@/lib/jsonld";
import { Breadcrumbs } from "@/components/layout/Breadcrumbs";
import { Container } from "@/components/layout/Container";
import { SiteLayout } from "@/components/layout/SiteLayout";
import CopyCodeButton from "@/components/home/cta/copy-code-button";
import { cn } from "@/utils/cn";

/**
 * Every page that is not the homepage.
 *
 * This used to take an `inset` prop, and eight product pages passed it while
 * the six legal pages, the four solutions pages and pricing did not. It put a
 * 10% margin on the whole page and then reached inside the shared container
 * with `!max-w-none !px-0` to strip the measure and the gutter it had just
 * been given.
 *
 * That produced the defect somebody reported from the live site. A tinted
 * section paints its own background edge to edge of whatever box it is in. Put
 * that section inside a 10% margin and the tint stops 10% short of the page,
 * which is the "green margin". Take the container's padding away and the
 * text inside starts at exactly the tint's edge, touching it, while the other
 * side is left with several hundred pixels of empty colour. On /product/fidelity
 * at 1920 the band ran from 192 to 1728 and the heading, the verdict chips and
 * the paragraph all began at 192 with nothing between them and the edge.
 *
 * The two measures were also the same number where it mattered: `mx-[10%]` of
 * 1920 is 1536, and `max-w-[1600px] px-8` at 1920 is also 1536. The prop was
 * buying nothing above 1600 and only narrowing the page below it. So there is
 * one measure now, owned here, and no page overrides it.
 */
export function PageShell({ children }: { children: ReactNode }) {
  return (
    <SiteLayout overlay={false} closing={<PagesClose />}>
      {children}
    </SiteLayout>
  );
}

/**
 * Closing band on every page that is not the homepage.
 *
 * The homepage closes on its own full-bleed scene. An inner page closes on the
 * same promise and the same three actions, set as a split in the redesign's
 * type: the display face for the heading, the shared pill buttons, and the
 * install line as the same green copy button the home page ends on.
 */
function PagesClose() {
  return (
    <section className="border-t border-gray-new-90 bg-white safe-paddings">
      <Container size="1600" className="py-24 xl:py-20 md:py-14">
        <div className="grid grid-cols-2 items-end gap-x-16 gap-y-10 xl:grid-cols-1">
          <div className="min-w-0">
            <h2 className="font-title text-[56px] leading-[0.95] font-medium tracking-extra-tight text-balance text-[#0c0d0d] xl:text-5xl lg:text-[40px] md:text-[32px]">
              Bring your next pull request.
            </h2>
            <p className="mt-5 max-w-[520px] text-lg leading-normal tracking-extra-tight text-gray-new-30 md:text-base">
              See how Antifailure would test your stack, what it would check,
              and the evidence your team would review before merging.
            </p>
          </div>
          <div className="flex min-w-0 flex-wrap items-center justify-end gap-4 xl:justify-start md:w-full md:flex-col md:items-stretch md:gap-y-3">
            <Button href="/request-demo" theme="filled">
              Request a demo
            </Button>
            <Button href="/docs/reference/mcp" theme="outlined">
              Connect your agent
            </Button>
            <CopyCodeButton
              className="inline-flex items-center gap-x-3 font-mono font-medium! md:h-11"
              code="af init"
              copyText="af init"
            />
          </div>
        </div>
      </Container>
    </section>
  );
}

export function PageHero({
  path,
  title,
  lead,
  actions,
}: {
  /**
   * The route this hero heads, when the page is one the route table knows.
   *
   * Passing it is what gives the page its breadcrumb trail and its WebPage
   * structured data, both of which are read by crawlers rather than people and
   * so are easy to leave off without anybody noticing. It is optional because
   * a hero on a route that is deliberately not indexed should not claim a
   * place in a trail.
   */
  path?: string;
  title: string;
  lead: string;
  /**
   * `undefined` renders the default pair of buttons. `null` renders no action
   * row at all, and no empty flex container leaving a gap where one was.
   *
   * The distinction is needed because `actions ?? default` treats both the
   * same, so the only way to say "none" is an empty fragment, which still
   * renders the wrapper and its margin.
   */
  actions?: ReactNode | null;
}) {
  const copy = (
    <>
      <h1
        className="max-w-[1100px] font-title text-6xl leading-[0.95] font-medium tracking-extra-tight text-balance text-[#0c0d0d] xl:text-[56px] lg:text-5xl md:text-4xl xl:max-w-[920px]"
      >
        {title}
      </h1>
      <p className="mt-6 max-w-[640px] text-xl leading-snug tracking-extra-tight text-gray-new-30 md:mt-4 md:text-lg">
        {lead}
      </p>
      {actions === null ? null : (
        <div className="mt-9 flex gap-x-4 lg:mt-7 md:flex-col md:gap-y-3 md:[&_a]:w-full md:[&_button]:w-full">
          {actions ?? (
            <>
              <Button href="/request-demo" theme="filled">
                Request a demo
              </Button>
              <Button href="/docs/reference/mcp" theme="outlined">
                Connect your agent
              </Button>
            </>
          )}
        </div>
      )}
    </>
  );

  return (
    <section className="pt-40 pb-16 safe-paddings 2xl:pt-36 xl:pt-28 lg:pt-16 md:pt-10 md:pb-10">
      <Container size="1600">
        {path ? <PageJsonLd path={path} /> : null}
        {path ? <Breadcrumbs path={path} /> : null}
        {copy}
      </Container>
    </section>
  );
}

export function PageSection({
  children,
  className,
  tone = "plain",
}: {
  children: ReactNode;
  className?: string;
  /**
   * Named for what the band paints, not for a colour it stopped painting.
   *
   * These were "sage" and "white". This branch takes the sage out of the
   * inner pages, so "sage" was emitting bg-white and "white" was emitting no
   * background at all and inheriting the page's #f7f7f5. Both names were then
   * wrong, and inverted with respect to each other, across forty call sites.
   *
   * plain: the page ground, no rule above it.
   * panel: the redesign's mint band, with a rule above it and more air.
   * ruled: the page ground with a rule above it.
   */
  tone?: "plain" | "panel" | "ruled";
}) {
  return (
    <section
      className={cn(
        "safe-paddings",
        tone === "plain" && "py-28 xl:py-20 md:py-14",
        tone === "panel" &&
          "border-t border-gray-new-90 bg-[#E4F1EB] py-32 xl:py-24 md:py-16",
        tone === "ruled" && "border-t border-gray-new-90 py-28 xl:py-20 md:py-14",
        className,
      )}
    >
      <Container size="1600">
        {children}
      </Container>
    </section>
  );
}
