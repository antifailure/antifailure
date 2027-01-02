import { pageMetadata } from "@/lib/seo";
import { PageJsonLd } from "@/lib/jsonld";
import { BUSINESS_ADDRESS, CONTACT_EMAIL, CONTACT_POINTS, REPO_URL } from "@/lib/site";
import { SiteLayout } from "@/components/layout/SiteLayout";
import CalBooking from "@/components/pages/contact/cal-booking";
import ContactForm from "@/components/pages/contact/contact-form";
import { Ask, Board, Fit, Section, StackPage } from "@/components/stack/kit";

export const metadata = pageMetadata("/contact");

/**
 * The four written routes, keyed by the ids in CONTACT_POINTS, which is also
 * what the Organization's contactPoint markup is built from, so a route on
 * this page and a route a crawler reads cannot disagree about where it goes.
 */
const ROUTES = {
  security: {
    title: "You found a security problem.",
    text: "Report it in private on GitHub. Only you and the people who maintain Antifailure can see it.",
    more: "Report it privately",
    shot: "conLock",
  },
  issues: {
    title: "Something is broken or missing.",
    text: "Tell us on GitHub. Look through the open and closed reports first, in case we already know.",
    more: "Report a bug or ask for a feature",
    shot: "conBug",
  },
  discussions: {
    title: "You have a question.",
    text: "Ask it in our public forum. Others may have the same one. Please leave out passwords and keys.",
    more: "Ask a question",
    shot: "conTalk",
  },
  signup: {
    title: "You want to see it work.",
    text: "Bring a recent code change, and watch what Antifailure finds in it.",
    more: "Book a demo",
    shot: "conShow",
  },
} as const;

const [SECURITY, ISSUES, DISCUSSIONS, SIGNUP] = CONTACT_POINTS;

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
      <StackPage>
        <Ask
          first
          id="enterprise"
          title="Send us a message."
          lead="Tell us about your team and what you need. A person reads it and answers."
          form={<ContactForm />}
        >
          <dl className="ask-list">
            <div>
              <dt>Rather talk?</dt>
              <dd>
                <a href="#book">Pick a time</a> for a call with the founder.
              </dd>
            </div>
            <div>
              <dt>Email</dt>
              <dd>
                <a href={`mailto:${CONTACT_EMAIL}`}>{CONTACT_EMAIL}</a>
              </dd>
            </div>
            <div>
              <dt>Business address</dt>
              <dd>{BUSINESS_ADDRESS}</dd>
            </div>
          </dl>
        </Ask>
        <Section
          id="book"
          title="Thirty minutes with the founder."
          lead={
            <>
              Ask anything about your app, a trial or a bigger team. For a security problem,{" "}
              <a href={`${REPO_URL}/security/advisories/new`}>report it privately</a> instead.
            </>
          }
        >
          <CalBooking />
        </Section>
        <Section tint id="routes" title="Where to ask questions or report a problem." lead="Most technical questions are answered fastest in public.">
          <Board>
            {[[DISCUSSIONS, ISSUES], [SIGNUP, SECURITY]].map((row) => (
              <div className="two" key={row[0].id}>
                {row.map(({ id, url }) => (
                  <Fit id={id} key={id} href={url} {...ROUTES[id]} />
                ))}
              </div>
            ))}
          </Board>
        </Section>
      </StackPage>
    </SiteLayout>
  );
}
