import { PageJsonLd } from "@/lib/jsonld";
import { Breadcrumbs } from "@/components/layout/Breadcrumbs";
import { Container } from "@/components/layout/Container";
import { PageShell } from "@/components/pages/kit";
import { AgentrailWordmark } from "./AgentrailWordmark";
import { STATS, SPOKESPERSON, QUOTE, SOURCE_NOTE, NEXT_REQUESTS } from "./agentrail-facts";

const AGENTRAIL_THEME = {
  "--ar-ink": "#101A38",
  "--ar-ink-2": "#243556",
  "--ar-night": "#0D1117",
  "--ar-paper": "#F4F6F8",
  "--ar-line": "#C5CCD6",
  "--ar-muted": "#52606D",
  "--ar-green": "#3F9D6E",
  "--ar-green-on-dark": "#7FD3A0",
  "--ar-amber": "#FEB800",
} as React.CSSProperties;

function NumberedPoints({
  items,
  tone,
}: {
  items: readonly { title: string; body: string }[];
  tone: "amber" | "green";
}) {
  const numeralColor = tone === "amber" ? "var(--ar-amber)" : "var(--ar-green)";
  return (
    <ol className="mt-10 space-y-8" role="list" aria-label={tone === "amber" ? "Starting point details" : "Why Antifailure worked details"}>
      {items.map((item, index) => (
        <li key={item.title} className="flex gap-4 min-w-0">
          <span
            className="font-mono text-[22px] leading-none shrink-0 w-[48px] select-none"
            aria-hidden="true"
            style={{ color: numeralColor }}
          >
            {String(index + 1).padStart(2, "0")}
          </span>
          <div className="min-w-0">
            <h3 className="text-[16px] font-medium leading-snug text-black">{item.title}</h3>
            <p className="mt-1 text-[15px] leading-6 text-[var(--ar-muted)]">{item.body}</p>
          </div>
        </li>
      ))}
    </ol>
  );
}

function StatRow({
  stats,
  dark = false,
}: {
  stats: readonly { value: string; label: string }[];
  dark?: boolean;
}) {
  const numberColor = dark ? "white" : "black";
  const firstNumberColor = dark ? "var(--ar-green-on-dark)" : "var(--ar-green)";
  const labelColor = dark ? "rgba(255,255,255,0.6)" : "var(--ar-muted)";
  const dividerColor = dark ? "rgba(255,255,255,0.14)" : "var(--ar-line)";

  return (
    <div
      className="grid grid-cols-3 gap-0 max-sm:grid-cols-1"
      role="list"
      aria-label="Key figures"
    >
      {stats.map((stat, index) => (
        <div
          key={stat.label}
          className={`min-w-0 ${index > 0 ? "border-l" : ""} pl-6 first:pl-0 max-sm:border-0 max-sm:border-t max-sm:pt-6 max-sm:mt-6 max-sm:pl-0`}
          style={{ borderColor: dividerColor }}
          role="listitem"
        >
          <div
            className="font-title text-[40px] leading-none tracking-tighter tabular-nums max-md:text-[32px]"
            style={{ color: index === 0 ? firstNumberColor : numberColor }}
          >
            {stat.value}
          </div>
          <p className="mt-4 max-w-[200px] text-[14px] leading-5" style={{ color: labelColor }}>
            {stat.label}
          </p>
        </div>
      ))}
    </div>
  );
}

function AgentrailCaseStudyPage() {
  return (
    <PageShell>
      <PageJsonLd path="/case-studies/agentrail" />
      <div style={AGENTRAIL_THEME} className="min-h-0">
        {/* Breadcrumbs in the page ground colour strip */}
        <div className="bg-[var(--ar-paper)]">
          <Container size="1600" className="pt-10 pb-5 max-md:pt-6 max-md:pb-4">
            <Breadcrumbs path="/case-studies/agentrail" />
          </Container>
        </div>

        {/* Hero: full-bleed dark band */}
        <section className="bg-[var(--ar-night)] safe-paddings">
          <Container size="1600" className="py-16 max-lg:py-12 max-md:py-10">
            <div className="grid grid-cols-12 gap-x-8 gap-y-12 max-lg:grid-cols-1 items-start lg:items-center">
              {/* Wordmark + chip row - full width */}
              <div className="col-span-12 min-w-0">
                <div className="flex items-center gap-3">
                  <AgentrailWordmark className="h-5 w-auto text-white" style={{ height: "20px" }} />
                  <span className="text-[11px] uppercase tracking-wider rounded-[4px] px-2 py-1" style={{ background: "rgba(255,255,255,0.10)", color: "rgba(255,255,255,0.8)" }}>
                    AI agent analytics
                  </span>
                </div>
              </div>

              {/* H1 - full width, spans all 12 columns */}
              <div className="col-span-12 min-w-0">
                <h1 className="mt-6 text-[64px] leading-dense tracking-tighter text-white max-w-[1100px] max-xl:text-[52px] max-lg:text-[44px] max-md:text-[34px] max-sm:text-[32px]">
                  How Agentrail ran Antifailure across about{" "}
                  <span style={{ color: "var(--ar-green-on-dark)" }}>7,000 commits</span>{" "}
                  in four weeks
                </h1>
              </div>

              {/* Two-column grid: left = quote + stat row, right = portrait */}
              <div className="col-span-12 lg:col-span-7 min-w-0 mt-8 max-lg:mt-6">
                <blockquote className="text-[20px] leading-snug max-md:text-[17px]" style={{ color: "rgba(255,255,255,0.72)" }}>
                  &ldquo;{QUOTE}&rdquo;
                </blockquote>
                <div className="mt-12 max-lg:mt-8">
                  <StatRow stats={STATS} dark={true} />
                </div>
              </div>

              {/* Portrait column - right side */}
              <figure className="col-span-12 lg:col-span-5 min-w-0">
                <figcaption className="flex lg:flex-col lg:items-center lg:justify-center min-w-0 w-full">
                  <div className="flex items-center gap-3 max-lg:flex-col max-lg:items-start max-lg:gap-1 w-full lg:flex-col lg:items-center lg:gap-0">
                    <img
                      src={SPOKESPERSON.photo}
                      alt={SPOKESPERSON.name}
                      width={320}
                      height={320}
                      loading="eager"
                      className="size-[320px] max-lg:size-[200px] max-md:size-[140px] rounded-full object-cover shrink-0"
                      style={{ border: "1px solid rgba(255,255,255,0.14)" }}
                    />
                    <div className="flex flex-col min-w-0 text-right max-lg:text-left lg:text-center lg:mt-5">
                      <p className="text-[17px] font-medium text-white max-lg:text-[15px]">{SPOKESPERSON.name}</p>
                      <p className="text-[14px] max-lg:text-[13px]" style={{ color: "rgba(255,255,255,0.6)" }}>{SPOKESPERSON.role}</p>
                    </div>
                  </div>
                </figcaption>
              </figure>
            </div>
          </Container>
        </section>

        {/* Body */}
        <section className="py-24 max-lg:py-16 safe-paddings" aria-labelledby="body-heading">
          <Container size="1600">
            <div className="grid grid-cols-12 gap-x-8 gap-y-12 max-lg:grid-cols-1">
              {/* Sidebar */}
              <aside className="col-span-12 max-lg:col-span-12 lg:col-span-3 lg:col-start-1 lg:sticky lg:top-28 min-w-0">
                <div className="bg-white border rounded-[8px] p-6" style={{ borderColor: "var(--ar-line)" }}>
                  <AgentrailWordmark className="h-[18px] w-auto" style={{ color: "var(--ar-ink)" }} />
                  <p className="mt-2 text-[13px]" style={{ color: "var(--ar-muted)" }}>agentrail.co</p>

                  <div className="mt-4 border-t pt-4" style={{ borderColor: "var(--ar-line)" }}>
                    <p className="text-[10px] uppercase tracking-widest" style={{ color: "var(--ar-muted)" }}>Industry</p>
                    <span className="mt-1 inline-block text-[11px] font-medium text-white rounded-[4px] px-2 py-1" style={{ background: "var(--ar-ink)" }}>
                      AI agent analytics
                    </span>
                  </div>

                  <div className="mt-4 border-t pt-4" style={{ borderColor: "var(--ar-line)" }}>
                    <p className="text-[10px] uppercase tracking-widest" style={{ color: "var(--ar-muted)" }}>Focus</p>
                    <p className="mt-1 text-[14px] text-black">Finding where AI agents fail to use a product</p>
                  </div>

                  <div className="mt-4 border-t pt-4" style={{ borderColor: "var(--ar-line)" }}>
                    <p className="text-[10px] uppercase tracking-widest" style={{ color: "var(--ar-muted)" }}>Customer since</p>
                    <p className="mt-1 text-[14px] text-black">October 2026</p>
                  </div>

                  <a
                    href="https://www.agentrail.co"
                    target="_blank"
                    rel="noopener"
                    className="mt-6 flex items-center justify-between w-full rounded-[6px] px-4 py-3 text-[14px] font-medium text-white transition-colors focus:outline-none focus:ring-2 focus:ring-offset-2 hover:[background:var(--ar-ink-2)]"
                    style={{ background: "var(--ar-ink)", outlineColor: "var(--ar-ink)" }}
                  >
                    Visit agentrail.co
                    <svg aria-hidden="true" width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round" className="shrink-0">
                      <path d="M18 13v6a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2V8a2 2 0 0 1 2-2h6" />
                      <polyline points="15 3 21 3 21 9" />
                      <line x1="10" y1="14" x2="21" y2="3" />
                    </svg>
                  </a>
                </div>
              </aside>

              {/* Content column */}
              <div className="col-span-12 max-lg:col-span-12 lg:col-span-8 lg:col-start-5 min-w-0 space-y-20 max-md:space-y-14">
                {/* Intro paragraph */}
                <p className="text-[20px] leading-snug text-black max-md:text-[17px]">
                  Agentrail analyzes real AI agent traffic and finds where agents fail to use a product. It ships an open source package and a closed source version of the same product, joined by an injector module, and every migration has to merge across both.
                </p>

                {/* Section: The starting point */}
                <section aria-labelledby="starting-point-heading">
                  <h2 id="starting-point-heading" className="text-[32px] font-normal leading-dense tracking-tighter text-pretty text-black max-md:text-[26px]">
                    <strong>The starting point</strong>
                  </h2>
                  <p className="mt-3 max-w-[600px] text-[16px] leading-6" style={{ color: "var(--ar-muted)" }}>
                    Two codebases share one set of migrations, and nothing in a normal test run puts them together.
                  </p>
                  <NumberedPoints
                    tone="amber"
                    items={[
                      {
                        title: "Two codebases, one set of migrations",
                        body: "A migration written for the open source package also has to be correct in the closed source version.",
                      },
                      {
                        title: "Nothing ran them together",
                        body: "A change that is correct in one codebase can still be wrong in the other. A normal test run checks each one alone.",
                      },
                      {
                        title: "Volume",
                        body: "Antifailure ran across about 7,000 Agentrail commits in four weeks.",
                      },
                    ]}
                  />
                </section>

                {/* Section: Why Antifailure worked */}
                <section aria-labelledby="why-worked-heading">
                  <h2 id="why-worked-heading" className="text-[32px] font-normal leading-dense tracking-tighter text-pretty text-black max-md:text-[26px]">
                    <strong>Why Antifailure worked</strong>
                  </h2>
                  <p className="mt-3 max-w-[600px] text-[16px] leading-6" style={{ color: "var(--ar-muted)" }}>
                    Antifailure builds a disposable copy of the stack for a change and rehearses its migrations there.
                  </p>
                  <NumberedPoints
                    tone="green"
                    items={[
                      {
                        title: "Rehearsed on a copy",
                        body: "Migrations ran against a disposable copy of the stack, not against production.",
                      },
                      {
                        title: "Caught before shipping",
                        body: "It found migration merge errors between the open source package and the closed source version. They were found on the copy, before the changes shipped.",
                      },
                      {
                        title: "Fixed the same day",
                        body: "The first run on Agentrail's pnpm monorepo failed on four problems in Antifailure itself. All four were fixed and released as v1.10.0 the same day, November 20, 2026.",
                      },
                    ]}
                  />
                </section>

                {/* Section: How the rollout went */}
                <section aria-labelledby="rollout-heading">
                  <h2 id="rollout-heading" className="text-[32px] font-normal leading-dense tracking-tighter text-pretty text-black max-md:text-[26px]">
                    <strong>How the rollout went</strong>
                  </h2>
                  <p className="mt-3 max-w-[600px] text-[16px] leading-6" style={{ color: "var(--ar-muted)" }}>
                    From first pilot to paying customer in 54 days.
                  </p>
                  <ul className="mt-8 space-y-4" role="list">
                    {[
                      "Pilot started on October 21, 2026",
                      "First run on the pnpm monorepo on November 20, 2026",
                      "Four problems reported, fixed and released the same day",
                      "Paying customer on December 14, 2026",
                    ].map((item) => (
                      <li key={item} className="flex items-start gap-3">
                        <svg aria-hidden="true" className="shrink-0 mt-0.5 size-4" style={{ color: "var(--ar-green)" }} viewBox="0 0 20 20" fill="currentColor">
                          <path fillRule="evenodd" d="M16.707 5.293a1 1 0 010 1.414l-8 8a1 1 0 01-1.414 0l-4-4a1 1 0 011.414-1.414L8 12.586l7.293-7.293a1 1 0 011.414 0z" clipRule="evenodd" />
                        </svg>
                        <span className="text-[16px] leading-6 text-black">{item}</span>
                      </li>
                    ))}
                  </ul>
                  <p className="mt-8 max-w-[600px] text-[15px] leading-6" style={{ color: "var(--ar-muted)" }}>
                    Agentrail said the first setup took longer than it should.
                  </p>
                </section>

                {/* Section: What Agentrail asked for next */}
                <section aria-labelledby="next-heading">
                  <h2 id="next-heading" className="text-[32px] font-normal leading-dense tracking-tighter text-pretty text-black max-md:text-[26px]">
                    <strong>What Agentrail asked for next</strong>
                  </h2>
                  <div className="mt-8">
                    <table className="w-full text-left" role="table">
                      <tbody>
                        {NEXT_REQUESTS.map(([k, v]: [string, string]) => (
                          <tr key={k} className="border-b border-black/[0.08] last:border-0 max-md:flex max-md:flex-col">
                            <th className="w-[38%] px-5 py-4 text-[14px] font-medium tracking-extra-tight text-black max-md:w-full max-md:pb-0">
                              {k}
                            </th>
                            <td className="px-5 py-4 text-[14px] leading-6 tracking-extra-tight text-gray-new-40 max-md:pt-1">
                              {v}
                            </td>
                          </tr>
                        ))}
                      </tbody>
                    </table>
                  </div>
                </section>

                {/* Results band */}
                <div className="rounded-[8px] p-10 max-md:p-6" style={{ background: "var(--ar-night)" }}>
                  <StatRow stats={STATS} dark={true} />
                  <div className="mt-8 pt-8 border-t" style={{ borderColor: "rgba(255,255,255,0.14)" }}>
                    <p className="text-[20px] leading-snug text-white max-md:text-[17px]">
                      Agentrail became a paying Antifailure customer on December 14, 2026.
                    </p>
                  </div>
                </div>

                {/* Source line */}
                <p className="text-[13px] leading-5" style={{ color: "var(--ar-muted)" }}>
                  {SOURCE_NOTE}
                </p>
              </div>
            </div>
          </Container>
        </section>
      </div>
    </PageShell>
  );
}

export { AgentrailCaseStudyPage };