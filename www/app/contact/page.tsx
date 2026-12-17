import { pageMetadata } from "@/lib/seo";
import { PageJsonLd } from "@/lib/jsonld";
import { BUSINESS_ADDRESS, CONTACT_EMAIL, CONTACT_POINTS, REPO_URL } from "@/lib/site";
import { SiteLayout } from "@/components/layout/SiteLayout";
import Connections from "@/components/pages/about/connections";
import { CalendarIcon, DiscussionIcon, IssueIcon, ShieldIcon } from "@/components/pages/about/icons";
import Booking from "@/components/pages/contact/booking";
import ContactForm from "@/components/pages/contact/contact-form";
import { inlineLinkClassName } from "@/components/pages/contact/form-kit";
import ContactHero from "@/components/pages/contact/hero";
import { LockIcon, MailIcon, PinIcon } from "@/components/pages/contact/icons";

export const metadata = pageMetadata("/contact");

/**
 * The four written routes, keyed by the ids in CONTACT_POINTS, which is also
 * what the Organization's contactPoint markup is built from, so a route on
 * this page and a route a crawler reads cannot disagree about where it goes.
 */
const CONTACT_DETAILS = {
  security: {
    icon: ShieldIcon,
    body: "Open a private vulnerability report in GitHub. The report is visible to repository maintainers, not posted as a public issue. Include the affected component, version, impact, and a reproduction when possible.",
    action: "Open a private report",
    secondary: { text: "Read the security policy", href: `${REPO_URL}/blob/main/SECURITY.md` },
  },
  issues: {
    icon: IssueIcon,
    body: "Use the issue chooser for a reproducible bug, a concrete feature request, or a provider request. Search open and closed issues first so an existing answer or active change is not duplicated.",
    action: "Choose an issue template",
    secondary: { text: "Search existing issues", href: `${REPO_URL}/issues` },
  },
  discussions: {
    icon: DiscussionIcon,
    body: "Use GitHub Discussions for setup questions, ideas, and non-sensitive licensing questions that do not belong in a bug report. Discussions are public, so do not include secrets or private reports.",
    action: "Start a discussion",
    secondary: { text: "Read the documentation", href: "/docs" },
  },
  // Titled for what it is rather than with the label CONTACT_POINTS gives it,
  // which is also the button's text and would read twice in one card.
  signup: {
    title: "See it on your stack",
    icon: CalendarIcon,
    body: "See Antifailure on a deployment relevant to your team. We will walk through setup, test coverage, and results.",
    action: "Request a demo",
    secondary: { text: "Compare plans", href: "/pricing" },
  },
} as const;

/**
 * The contact page.
 *
 * In the order a buyer needs it: the enterprise form first, because it is the
 * route with an outcome the others do not have, needing nothing but the form;
 * then the calendar, the only route that reaches a person on a known day; then
 * the four written routes, which are the right place for almost every technical
 * question and slower by design, because a public issue is searchable and a
 * call is not.
 *
 * The address is CONTACT_EMAIL from lib/site.ts and nothing else. The legal
 * facts test in web/apps/api reads this file for exactly the mailto link below,
 * and tools/docs/contact-routes.tsv records why that mailbox is a route.
 */
export default function Page() {
  return (
    <SiteLayout overlay={false}>
      <PageJsonLd path="/contact" />
      <ContactHero
        id="enterprise"
        label="Talk to us"
        title="Talk through your next deployment."
        lead={
          <>
            Tell us about your team size, single sign-on, security review, or data residency
            requirements. For a product walkthrough,{" "}
            <a className={inlineLinkClassName} href="/request-demo">
              request a demo
            </a>{" "}
            or{" "}
            <a className={inlineLinkClassName} href="#book">
              book a call
            </a>{" "}
            below.
          </>
        }
        items={[
          {
            title: "Email",
            description: (
              <a href={`mailto:${CONTACT_EMAIL}`} className={inlineLinkClassName}>
                {CONTACT_EMAIL}
              </a>
            ),
            icon: MailIcon,
          },
          {
            title: "Security",
            description: "private reports through GitHub",
            href: `${REPO_URL}/security/advisories/new`,
            icon: LockIcon,
          },
          {
            title: "Business address",
            description: BUSINESS_ADDRESS,
            icon: PinIcon,
          },
        ]}
        form={<ContactForm />}
      />
      <Booking />
      <Connections
        id="routes"
        title="Contact routes"
        label="Contact routes"
        heading="Find the right place for your question."
        headingMuted="A public issue is searchable, so most technical questions belong there."
        columns={2}
        cards={CONTACT_POINTS.map((point) => {
          const detail = CONTACT_DETAILS[point.id];
          return {
            id: point.id,
            platform: "title" in detail ? detail.title : point.label,
            description: detail.body,
            linkText: detail.action,
            href: point.url,
            icon: detail.icon,
            secondary: detail.secondary,
          };
        })}
      />
    </SiteLayout>
  );
}
