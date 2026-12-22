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
    title: "Copy your app",
    description:
      "Each change gets its own temporary copy of your app. We call it a twin.",
  },
  {
    label: "STEP 02",
    title: "Mask your data",
    description:
      "Personal details in your Postgres data are replaced on your infrastructure. The copy is then scanned before anything uses it.",
    link: "/docs/concepts/masking",
  },
  {
    label: "STEP 03",
    title: "Test the change",
    description:
      "Agents use the app like customers do. Outside calls are blocked unless you allow them.",
    link: "/docs/concepts/egress",
  },
  {
    label: "STEP 04",
    title: "Report and clean up",
    description:
      "You see what broke and how to repeat it. Then the twin is deleted.",
  },
];

/** The four things a run does, in the words SITE_DESCRIPTION_LONG uses for
 *  them, so this band and what a crawler reads about the product agree. */
const CAPABILITIES = [
  {
    icon: IconData,
    title: "Masked Postgres",
    description:
      "Every pull request gets its own copy of your database, with personal details replaced.",
  },
  {
    icon: IconNetwork,
    title: "Safe network",
    description:
      "Your services can only reach the hosts you allow.",
  },
  {
    icon: IconAgents,
    title: "Real user flows",
    description: "Agents sign in and use your app in a real browser.",
  },
  {
    icon: IconMasking,
    title: "Migrations",
    description:
      "Your migrations run on the copy first, so you see locks, table rewrites and slower queries.",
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
        title="Find out what breaks before you deploy."
        lead="Antifailure lets developers test a change on a temporary copy of their app, with realistic data, before it reaches customers."
        primary={{ text: "Read the documentation", to: DOCS_URL }}
        secondary={{ text: "View the source", to: REPO_URL }}
      />
      <Timeline
        heading="Test each change the way production will run it."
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
        rightLabel="Open where it matters"
        paragraphs={[
          <>
            The repository is MIT licensed except for the separately licensed <code>ee/</code>{" "}
            directory. The community build excludes that directory{" "}
            <mark>so the code you download is all MIT.</mark>
          </>,
          <>
            You can read the code that masks your data, blocks outside calls and cleans up.{" "}
            <mark>Each report lists what ran and what did not.</mark>
          </>,
          <>
            See the <a href={`${REPO_URL}/blob/main/ee/LICENSE.md`}>enterprise license</a>,
            the{" "}
            <Link prefetch={false} href="/product/architecture">
              architecture of the hosted service
            </Link>{" "}
            and the <a href={`${REPO_URL}/blob/main/docs/plan/STATUS.md`}>status of each feature</a>, or read{" "}
            <Link prefetch={false} href="/case-studies/agentrail">
              how Agentrail used it
            </Link>
            .
          </>,
        ]}
      />
      <Developers
        srTitle="What a run does"
        statement="Antifailure tests your change on a copy of your app, while there is still time to fix the code."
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
            description: "The source code, the README and the guide for contributors.",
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
        title="Help us build Antifailure."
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
