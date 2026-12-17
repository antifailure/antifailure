import { pageMetadata } from "@/lib/seo";
import { PageJsonLd } from "@/lib/jsonld";
import { REPO_URL } from "@/lib/site";
import { SiteLayout } from "@/components/layout/SiteLayout";
import Developers from "@/components/pages/about/developers";
import AboutHero from "@/components/pages/about/hero";
import Vision from "@/components/pages/about/vision";
import IconGrowth from "@/components/pages/about/images/icon-easy.inline.svg";
import IconEngineer from "@/components/pages/about/images/icon-postgres.inline.svg";
import ApplicationForm from "@/components/pages/careers/application-form";
import ContactHero from "@/components/pages/contact/hero";
import { CheckIcon } from "@/components/pages/contact/icons";

export const metadata = pageMetadata("/careers");

/**
 * The hiring page, and the reason the compensation is above the roles.
 *
 * A careers page that describes the work first and the terms last wastes the
 * time of everybody it does not suit, and this one has terms that decide it for
 * most readers: there is no salary for either role currently. Somebody who
 * needs a salary should be able to learn that in the first screen and close the
 * tab, without reading two role descriptions to find out. So the terms band
 * sits directly under the hero, before either role, and the acknowledgment on
 * the form repeats the same two numbers rather than a summary of them.
 *
 * WHAT THIS PAGE MAY NOT SAY. The equity ranges and the absence of salary are
 * the whole of the offer that exists. There is deliberately no date when salary
 * begins, no vesting schedule, no funding claim, no location, no benefit list
 * and no traction number anywhere on it, because none of those has been
 * decided, and a careers page is the worst place to imply one that has not: a
 * candidate reads an implication as an offer and arrives believing it.
 *
 * THE TWO ROLE ANCHORS ARE REAL CONTROLS. "Apply for this role" points at
 * `#apply-founding_engineer` or `#apply-founding_growth`, which is the id of
 * that role's radio inside the form below. The fragment scrolls the form into
 * view AND moves focus onto the control the link named, and ApplicationForm
 * reads the same fragment to select it, so following the link leaves the reader
 * with the role chosen rather than at a form that has forgotten which link they
 * clicked. That is why those two ids are fixed strings rather than `useId`
 * values: they are addressed from another component, which a generated id
 * cannot be.
 *
 * THE LAYOUT is the redesign's: the about hero, the mint vision band for the
 * terms, the developers band for the two roles, and the contact layout for the
 * application, since the design it follows had no careers page of its own.
 */

const ROLES = [
  {
    id: "founding_engineer",
    icon: IconEngineer,
    title: "Founding engineer",
    equity: "0.5% to 2% equity",
    work: "Build the path from a developer's repository to a working production rehearsal. Own the engine, the control plane, or the developer experience, and follow your own work all the way to a result somebody can inspect.",
    proof:
      "Show us something you built, a hard failure you diagnosed, or a system you made dependable. A public repository is welcome and not required.",
  },
  {
    id: "founding_growth",
    icon: IconGrowth,
    title: "Founding growth",
    equity: "0.25% to 2% equity",
    work: "Help developers find Antifailure, understand what it does, and reach their first useful result. Own the experiments in positioning, distribution and activation, with real conversations behind the numbers.",
    proof:
      "Show us something you helped people discover or adopt. Say what you tried, what changed, and what you learned when it did not work.",
  },
] as const;

export default function Page() {
  return (
    <SiteLayout overlay={false}>
      <PageJsonLd path="/careers" />
      <AboutHero
        title="Build the proof before the deploy."
        lead="Join as a founding engineer or help developers discover Antifailure. Both roles offer equity and currently have no salary."
        primary={{ text: "Apply to join", to: "#apply" }}
        secondary={{ text: "Read the source first", to: REPO_URL }}
      />
      {/* Above both roles, deliberately. See the note above. */}
      <Vision
        title="The terms"
        leftLabel="The terms"
        statement="There is no salary for either role currently."
        statementMuted="Both equity ranges are written down here."
        stats={[
          { value: "0.5% to 2%", description: "Founding engineer equity. No salary currently." },
          { value: "0.25% to 2%", description: "Founding growth equity. No salary currently." },
        ]}
        rightLabel="Not yet decided"
        paragraphs={[
          <>
            Your equity offer will be agreed <mark>within the published range.</mark> Neither role
            currently pays a salary.
          </>,
          <>
            Salary timing, vesting, working location, and benefits{" "}
            <mark>have not been finalized.</mark> We will discuss these terms before you decide to
            join.
          </>,
        ]}
      />
      <Developers
        srTitle="Two roles"
        statement="Two founding roles. Room to own your work."
        items={ROLES.map((role) => ({
          icon: role.icon,
          title: role.title,
          meta: `${role.equity}. No salary currently.`,
          description: [role.work, role.proof],
          action: (
            // Points at the role's own radio in the form below, which the form
            // then selects from the fragment.
            <a
              href={`#apply-${role.id}`}
              className="mt-8 inline-flex h-11 w-fit items-center justify-center rounded-full bg-[#0c0d0d] px-7 text-base font-medium tracking-extra-tight text-white transition-colors duration-200 hover:bg-[#303236] md:w-full"
            >
              Apply for this role
            </a>
          ),
        }))}
      />
      <ContactHero
        id="apply"
        headingTag="h2"
        className="border-t border-gray-new-90"
        label="Apply"
        title="Show us your work. A short introduction is enough."
        lead="No account and no resume upload. Please leave out confidential work, credentials, and anything sensitive about you that this does not ask for."
        items={[
          {
            title: "Reviewed privately",
            description: "and deleted after 180 days. You can request earlier deletion.",
            icon: CheckIcon,
          },
          {
            title: "How it is built",
            description: "the control plane, the engine, and where the boundary between them falls.",
            href: "/product/architecture",
            icon: CheckIcon,
          },
          {
            title: "What we hold about you",
            description: "how we store, review, and delete application data.",
            href: "/privacy",
            icon: CheckIcon,
          },
        ]}
        form={<ApplicationForm />}
      />
    </SiteLayout>
  );
}
