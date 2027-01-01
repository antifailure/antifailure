import { pageMetadata } from "@/lib/seo";
import { PageJsonLd } from "@/lib/jsonld";
import { SiteLayout } from "@/components/layout/SiteLayout";
import { SPOKESPERSON } from "@/components/pages/case-studies/agentrail-facts";
import DemoForm from "@/components/pages/request-demo/demo-form";
import "@/components/home/stack/stack.css";
import "@/components/stack/kit.css";
import "@/components/pages/request-demo/demo.css";

export const metadata = pageMetadata("/request-demo");

/**
 * The demo request page, which is where the site sends everyone who used to be
 * pointed at self-serve sign-up.
 *
 * WHY THIS PAGE EXISTS, and it is NOT because the door is shut. Sending
 * strangers here rather than at a self-serve sign-up is a decision about the
 * funnel: the hosted plane is sold by talking to somebody. Every self-serve
 * call to action across the site leads here, and existing operators keep
 * signing in with GitHub at /signin.
 *
 * READ THE VALUE, NOT THE DEFAULT, because a comment on this page used to say
 * the opposite and was believed. `AF_SELF_SERVE_SIGNUP` is ON in both
 * deployments. It comes from `self_serve_signup` in
 * `infra/terraform/stacks/control-plane/staging.tfvars` and
 * `production.tfvars`, both `true` since 61f8578c6 on 2026-09-02, which is
 * where to look when this matters. The `variables.tf` DEFAULT is `false`, and
 * that is the trap: the change that built this page read the default, wrote
 * that self-serve was off in SEVEN comments across six files here, and shipped
 * the same sentence into the v1.5.0 release notes, where it stays because
 * released notes are not rewritten. A default is not a value. Only the per
 * environment override is.
 *
 * So the door beside this page is open, and it provisions rather than merely
 * permits: `web/apps/api/src/auth/signin.ts` calls
 * provisionPersonalOrganization for anybody who finishes the GitHub exchange
 * holding no memberships, which is a real tenant on the free plan. The control
 * plane publishes the same fact on /auth/session, the console reads it to
 * choose its "No organization yet" copy, and
 * `.github/workflows/signup.yml` ASSERTS it is true every morning. Turning the
 * flag off is therefore a change to that workflow in the same commit, or main
 * goes red the next day.
 *
 * This stays the first button on the site. /signup is the second, for somebody
 * who would rather start alone.
 *
 * WHY IT IS A FORM AND NOT A CALENDAR. Booking a call lives on /contact, where
 * cal.com already runs, and it stays the one place on the site that reaches a
 * person on a known day. This page is the other half: the request form a sales
 * team reads, so somebody who is not ready to pick a slot can still say who
 * they are and what they run. It writes a lead the same way the enterprise form
 * does, into the product's own database, and a person answers it.
 *
 * WHY THERE IS NO LOGO WALL. A strip of borrowed marks with no relationship
 * behind them is the one thing that would make this page read as generated
 * rather than owned. The column beside the form carries three claims the
 * product actually makes instead: each is a thing the product does, not a
 * superlative, with no invented number.
 */
export default function RequestDemoPage() {
  return (
    <SiteLayout overlay={false}>
      <PageJsonLd path="/request-demo" />
      <div className="hm in">
        <section className="demo">
          <div className="demo-words">
            <h1>See it catch a bug in your app.</h1>
            <p className="lead">
              Bring a recent code change. We try it on a copy of your app, and you watch what breaks.
            </p>
            <ol>
              <li>
                <b>Tell us who you are.</b> It takes a minute.
              </li>
              <li>
                <b>We find a time.</b> You talk to the person who builds Antifailure.
              </li>
              <li>
                <b>We run it with you.</b> You leave knowing what it would catch for your team.
              </li>
            </ol>
          </div>
          <div className="demo-form">
            <DemoForm />
            <p className="demo-more">
              Already with us? <a href="/signin">Sign in</a>. Want to try it alone first?{" "}
              <a href="/signup">Sign up free</a>, or{" "}
              <a href="/docs/getting-started/quickstart">run it on your computer</a> with no account.
            </p>
          </div>
          <figure className="demo-quote">
            <img src={SPOKESPERSON.photo} width={720} height={720} alt="" loading="lazy" />
            <div>
              <blockquote>“Without it, we would be shipping about 25% more errors.”</blockquote>
              <figcaption>
                {SPOKESPERSON.name}, {SPOKESPERSON.role}. Their own estimate.
              </figcaption>
            </div>
          </figure>
        </section>
      </div>
    </SiteLayout>
  );
}
