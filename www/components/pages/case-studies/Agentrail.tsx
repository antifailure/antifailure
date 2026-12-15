import { Button } from "@/components/layout/Button";
import {
  Callout,
  FeatureGrid,
  PageHeading,
  PageHero,
  PageSection,
  PageShell,
  Prose,
  SpecTable,
  Steps,
} from "@/components/pages/kit";
import { COMPANY_FEATURES, STATS } from "./agentrail-facts";

const ROLLOUT_STEPS = [
  {
    title: "Pilot",
    body: "Agentrail started a pilot on October 21, 2026.",
  },
  {
    title: "First run on the monorepo",
    body:
      "The first run on Agentrail's pnpm monorepo failed. It surfaced four problems in Antifailure itself: a build context that was too large because of nested worktrees, a patched dependency the generated build could not find, a status command that reported nothing running beside a leftover database, and state files left untracked.",
  },
  {
    title: "Fixed the same day",
    body:
      "All four were fixed and released as v1.10.0 on November 20, 2026. Agentrail has run Antifailure on its commits since.",
  },
];

const NEXT_REQUESTS: [string, string][] = [
  [
    "Databases inside a VPC",
    "Agentrail has not yet confirmed that cloning works for a database inside a VPC.",
  ],
  [
    "GDPR",
    "Required before Agentrail uses Antifailure at larger scale.",
  ],
  [
    "On-premises deployment",
    "Requested for the same reason.",
  ],
];

export function AgentrailCaseStudyPage() {
  return (
    <PageShell>
      <PageHero
        path="/case-studies/agentrail"
        eyebrow="Case study"
        title="Agentrail ran Antifailure across about 7,000 commits in four weeks."
        lead=
          "Agentrail builds analytics for AI agent traffic. Its team maintains an open source package and a closed source product that share migrations. Antifailure caught migration errors between the two before they shipped."
        actions={
          <>
            <Button href="/request-demo" theme="filled">
              Request a demo
            </Button>
            <Button href="/docs/getting-started/quickstart" theme="outlined">
              Read the quickstart
            </Button>
          </>
        }
      />

      <PageSection className="pb-8 max-md:pb-4">
        <ul
          className="grid grid-cols-3 gap-x-16 gap-y-10 text-left max-xl:grid-cols-1 max-md:gap-y-6"
          role="list"
          aria-label="Key figures"
        >
          {STATS.map((stat) => (
            <li key={stat.label} className="min-w-0 border-t border-black/12 pt-6">
              <div className="font-title text-[52px] leading-none tracking-tighter text-black tabular-nums max-xl:text-[40px] max-md:text-[36px]">
                {stat.value}
              </div>
              <p className="mt-4 max-w-[280px] text-[15px] leading-6 tracking-extra-tight text-gray-new-40">
                {stat.label}
              </p>
            </li>
          ))}
        </ul>
      </PageSection>

      <PageSection tone="ruled">
        <PageHeading
          title="<strong>One set of migrations, two codebases.</strong> Antifailure put them together before production did."
        />
        <FeatureGrid items={COMPANY_FEATURES} />
      </PageSection>

      <PageSection tone="ruled">
        <PageHeading title="<strong>How the rollout went</strong>" />
        <Steps items={ROLLOUT_STEPS} />
        <Prose className="mt-8 max-w-[720px]">
          <p>
            Agentrail described the experience as smooth once it was running, and said the first
            setup took longer than it should.
          </p>
        </Prose>
      </PageSection>

      <PageSection tone="ruled">
        <div className="max-w-[960px] space-y-10">
          <div>
            <PageHeading title="<strong>What Agentrail asked for next</strong>" />
            <div className="mt-8">
              <SpecTable rows={NEXT_REQUESTS} />
            </div>
          </div>
          <Callout label="Result" tone="green">
            Agentrail became a paying Antifailure customer on December 14, 2026.
          </Callout>
          <p className="text-[13px] leading-6 tracking-extra-tight text-gray-new-50">
            Figures were provided and approved by Sidhant Goyal at Agentrail in December 2026. The
            commit count is Agentrail's own.
          </p>
        </div>
      </PageSection>
    </PageShell>
  );
}