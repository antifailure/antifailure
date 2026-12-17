import { pageMetadata } from "@/lib/seo";
import { PageJsonLd } from "@/lib/jsonld";
import { SiteLayout } from "@/components/layout/SiteLayout";
import ContactHero from "@/components/pages/contact/hero";
import { CheckIcon } from "@/components/pages/contact/icons";
import { inlineLinkClassName } from "@/components/pages/contact/form-kit";
import DemoForm from "@/components/pages/request-demo/demo-form";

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
 * Vir kept this funnel deliberately on 2026-09-24, with both facts in front of
 * him. It is a choice, not a consequence.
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
      <ContactHero
        label="Request a demo"
        title="Know what happens before you deploy."
        lead="Tell us about your stack and the changes you want to test. We will arrange a walkthrough for your team."
        items={[
          {
            title: "A disposable production twin.",
            description:
              "Every risky change runs against an isolated, production-shaped copy, then the copy is torn down.",
            icon: CheckIcon,
          },
          {
            title: "Your data stays in your infrastructure.",
            description:
              "Mask production data in your own environment and control which external services each test can reach.",
            icon: CheckIcon,
          },
          {
            title: "Results you can inspect.",
            description: "Review findings, traces, and recordings from the checks that ran.",
            icon: CheckIcon,
          },
        ]}
        form={
          <>
            <DemoForm />
            <p className="mt-5 text-sm leading-[1.6] tracking-tight text-gray-new-30">
              Already have an organization?{" "}
              <a className={inlineLinkClassName} href="/signin">
                Sign in with GitHub
              </a>
              . The engine itself is open source and its{" "}
              <a className={inlineLinkClassName} href="/docs/getting-started/quickstart">
                quickstart
              </a>{" "}
              needs no account at all.
            </p>
          </>
        }
      />
    </SiteLayout>
  );
}
