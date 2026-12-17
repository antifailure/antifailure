import Link from "next/link";

import { pageMetadata } from "@/lib/seo";
import { PageJsonLd } from "@/lib/jsonld";
import { DOCS_URL, REPO_URL } from "@/lib/site";
import { SiteLayout } from "@/components/layout/SiteLayout";
import Connections from "@/components/pages/about/connections";
import Cta from "@/components/pages/about/cta";
import Developers from "@/components/pages/about/developers";
import AboutHero from "@/components/pages/about/hero";
import { DiscussionIcon, IssueIcon } from "@/components/pages/about/icons";
import Timeline from "@/components/pages/about/timeline";
import Vision from "@/components/pages/about/vision";
import { STATS } from "@/components/pages/case-studies/agentrail-facts";
import IconMasking from "@/components/pages/about/images/icon-cost.inline.svg";
import IconAgents from "@/components/pages/about/images/icon-easy.inline.svg";
import IconData from "@/components/pages/about/images/icon-postgres.inline.svg";
import IconNetwork from "@/components/pages/about/images/icon-reliable.inline.svg";
import statDatabase from "@/components/pages/about/images/stat-database.inline.svg";
import statGear from "@/components/pages/about/images/stat-gear.inline.svg";
import GithubIcon from "@/icons/github.inline.svg";

export const metadata = pageMetadata("/about");

const RUN_STEPS = [
  {
    label: "STEP 01",
    title: "Build a disposable twin",
    description:
      "The change gets a temporary copy of the application stack instead of sharing a long-lived staging environment.",
  },
  {
    label: "STEP 02",
    title: "Prepare verified state",
    description:
      "Postgres data is masked inside the customer boundary, scanned, and attested before an environment can use it.",
    link: "/docs/concepts/masking",
  },
  {
    label: "STEP 03",
    title: "Contain and exercise",
    description:
      "Egress policy controls external effects while deterministic workflows and exploratory agents use the running application.",
    link: "/docs/concepts/egress",
  },
  {
    label: "STEP 04",
    title: "Report and remove",
    description:
      "The run returns evidence and a verdict, then cleanup removes the resources it created and records the outcome.",
  },
];

/** The four things a run does, in the words SITE_DESCRIPTION_LONG uses for
 *  them, so this band and what a crawler reads about the product agree. */
const CAPABILITIES = [
  {
    icon: IconData,
    title: "Masked Postgres",
    description:
      "Branches a masked, referentially consistent Postgres from a verified golden for every pull request.",
  },
  {
    icon: IconNetwork,
    title: "Sealed network",
    description:
      "Runs your services inside a sandbox that cannot reach the internet except where you say it can.",
  },
  {
    icon: IconAgents,
    title: "Real workflows",
    description: "Agents drive real workflows through the accessibility tree, the way a person does.",
  },
  {
    icon: IconMasking,
    title: "Migrations",
    description:
      "Pending migrations are rehearsed for exclusive locks, table rewrites and query plan regressions.",
  },
];

// The Agentrail figures are read from the case study's facts file, which
// carries Agentrail's approval and the source note for each, rather than
// retyped here where they could drift from the page that publishes them. The
// sentence about what it caught is the case study's quotation, retold.
const [COMMITS, SAME_DAY] = STATS;

/**
 * The about page.
 *
 * The figures are Agentrail's own, approved by them for the case study, and
 * this page links to that case study rather than restating it. Nothing else
 * here is a number: the run is four stages and the product is four
 * capabilities, and both are what the code does rather than how well.
 */
export default function Page() {
  return (
    <SiteLayout overlay={false}>
      <PageJsonLd path="/about" />
      <AboutHero
        title="Confidence before the change reaches production."
        lead="Antifailure gives developers a place to test the change they are about to ship, with realistic data, running services, and evidence they can inspect."
        primary={{ text: "Read the documentation", to: DOCS_URL }}
        secondary={{ text: "View the source", to: REPO_URL }}
      />
      <Timeline
        heading="Make production conditions part of the review."
        headingMuted="A pull request can pass its tests and still behave differently on a large database or across several running services."
        items={RUN_STEPS}
      />
      <Vision
        title="The project in practice"
        leftLabel="In production use"
        statement={`Agentrail ran Antifailure across ${COMMITS.value.replace("~", "about ")} commits in four weeks.`}
        statementMuted="It caught migration merge errors between an open source package and its closed source version before they shipped."
        stats={[
          { icon: statGear, value: COMMITS.value, description: sentence(COMMITS.label) },
          { icon: statDatabase, value: SAME_DAY.value, description: sentence(SAME_DAY.label) },
        ]}
        rightLabel="Inspectable where trust matters"
        paragraphs={[
          <>
            The repository is MIT licensed except for the separately licensed <code>ee/</code>{" "}
            directory. The community build excludes that directory{" "}
            <mark>instead of hiding it behind a runtime switch.</mark>
          </>,
          <>
            The customer-side engine, masking, containment, and cleanup paths{" "}
            <mark>remain inspectable where they handle sensitive state.</mark> Each result names the
            checks that ran and the coverage that is missing.
          </>,
          <>
            See the <a href={`${REPO_URL}/blob/main/ee/LICENSE.md`}>open-core license boundary</a>,
            the{" "}
            <Link prefetch={false} href="/product/architecture">
              control-plane architecture
            </Link>{" "}
            and the <a href={`${REPO_URL}/blob/main/docs/plan/STATUS.md`}>status ledger</a>, or read{" "}
            <Link prefetch={false} href="/case-studies/agentrail">
              how Agentrail used it
            </Link>
            .
          </>,
        ]}
      />
      <Developers
        srTitle="What a run does"
        statement="Antifailure brings production conditions into the review, while there is still time to change the code."
        items={CAPABILITIES}
      />
      <Connections
        title="Work in the open"
        label="Open source"
        heading="Work with us in the open."
        headingMuted="The implementation, plans, and known limits are public in the source repository."
        cards={[
          {
            platform: "Source",
            description: "The current README, source, status ledger, contribution guide, and history.",
            linkText: "View the repository",
            href: REPO_URL,
            icon: GithubIcon,
          },
          {
            platform: "Issues",
            description:
              "Reproducible bugs and concrete feature requests. Search open and closed issues first.",
            linkText: "Search existing issues",
            href: `${REPO_URL}/issues`,
            icon: IssueIcon,
          },
          {
            platform: "Discussions",
            description:
              "Setup questions, ideas, and non-sensitive licensing questions that are not bug reports.",
            linkText: "Browse discussions",
            href: `${REPO_URL}/discussions`,
            icon: DiscussionIcon,
          },
        ]}
      />
      <Cta
        label="Careers"
        title="Build the proof before the deploy."
        description="Join as a founding engineer or help developers discover Antifailure."
        buttonText="See the two founding roles"
        buttonUrl="/careers"
      />
    </SiteLayout>
  );
}

/** "commits Antifailure ran across" becomes "Commits Antifailure ran across." */
function sentence(label: string): string {
  return `${label.charAt(0).toUpperCase()}${label.slice(1)}.`;
}
