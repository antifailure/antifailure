"use client";

import { useEffect } from "react";
import { useChrome } from "./Chrome";
import { primaryButtonClassName } from "@/components/pages/contact/form-kit";
import AuthShell, { GitHubMark, linkClass } from "@/components/pages/signin/auth-shell";
import { controlPlaneUrl } from "@/lib/control-plane-routes";
import { ctaEngaged } from "@/lib/analytics";

/**
 * The sign-in and the sign-up screen. Both lead to the same GitHub exchange,
 * which makes an account for somebody new and opens the one that is there for
 * somebody who has one. They are two pages because a stranger looks for "Sign
 * up", and the sign-in page talks to people who have an account.
 *
 * A stranger can create an organization: `AF_SELF_SERVE_SIGNUP` is ON, from
 * `self_serve_signup` in
 * `infra/terraform/stacks/control-plane/staging.tfvars` and
 * `production.tfvars`, both `true` since 61f8578c6 on 2026-09-02. The
 * `variables.tf` default of `false` is what made this comment and six others
 * say the opposite, because a default is not a value.
 * .github/workflows/signup.yml checks it every morning. The frame around this screen, the
 * cover with the mark on the honeycomb ground and the single column beside it,
 * is components/pages/signin/auth-shell.jsx.
 *
 * WHAT THIS PAGE HAS BEEN, in order, because each version was a true statement
 * about the product at the time and the page is where they went stale.
 *
 * It rendered an email field, a password field with a show and hide toggle and
 * `autocomplete="new-password"`, and a Continue button. No password was ever
 * checked, stored or sent: the submit handler called `setPassword("")` and
 * dropped it. So the field taught browsers to offer to save a credential for a
 * site with no account to attach it to, and people reuse passwords.
 *
 * Then it was a waitlist that wrote to `localStorage` under a heading promising
 * mail, which nothing could have sent because the address never left the
 * browser. Then it was a waitlist that really did post to a server, under a
 * heading promising mail that still could not be sent: antifailure.dev publishes
 * no mail exchanger, an SPF policy of `v=spf1 -all` and a DMARC policy of
 * reject, so the domain authorizes no sender at all. Somebody who left an
 * address was waiting for a message with no route to them.
 *
 * The heading was "Request access", because nothing here started. Now something
 * does. Pressing the button completes a GitHub exchange against the control
 * plane, which writes a user, creates an organization on the free plan and
 * makes that person its owner, and the free plan's quotas are enforced against
 * it. So the page says what will happen, in the order it happens, and every
 * sentence names something in the code rather than something we intend.
 *
 * THERE IS NO FORM ON THIS PAGE, and that is the design rather than an
 * omission. A field asking for an address would be asking for something the
 * next screen is about to receive from GitHub, already verified, and a second
 * copy typed by hand is a second thing to be wrong. It also means this screen
 * has no request to make and so no loading, error or empty state to design: the
 * one button is a link. The screen that DOES take something from a stranger is
 * the enterprise form on /contact, and the states live there.
 */
export function AuthScreen({ mode = "signin" }: { mode?: "signin" | "signup" }) {
  const signup = mode === "signup";
  const { openSheet } = useChrome();

  // One engagement per time this screen is reached. It moved here when the
  // waitlist dialog was replaced by a page, and it stays now that the waitlist
  // itself is gone: `site.cta_engaged` is a catalogued event and the producer
  // would otherwise have no caller anywhere in the tree. In an effect on mount
  // rather than on the links that lead here, because several routes arrive at
  // this screen and instrumenting each of them is one more place for the next
  // one to be forgotten.
  useEffect(() => {
    ctaEngaged("waitlist_open");
  }, []);

  return (
    // No forced `overflow: hidden` on the document and no `h-dvh` cage. An
    // earlier version pinned the page to the viewport height and hid the
    // overflow, which put the button below the fold and out of reach on a
    // phone. This scrolls.
    <AuthShell>
      <h1 className="font-title text-[44px] leading-[0.9] font-medium tracking-extra-tight xl:text-4xl md:text-[32px]">
        {/* The same words as the route title in lib/routes.ts, which is
            what the tab, the link preview and the markdown twin carry.
            They differed by one word and the twin check caught it: a
            reader arriving from a search result should land on the
            heading they clicked. */}
        {signup ? "Sign up" : "Sign in"}
      </h1>
      <p className="mt-4 text-base leading-snug tracking-extra-tight text-gray-new-30">
        {signup
          ? "Start on the free plan. No card needed. Next, you choose which repositories Antifailure checks."
          : "Use the GitHub account you signed up with."}
      </p>

      {/* An anchor, not a form: .github/workflows/signup.yml checks the built
          page for exactly this href, and a button that posted somewhere would
          leave the address behind as prose. */}
      <a className={`${primaryButtonClassName} mt-7 h-12 w-full gap-2.5 text-base`} href={controlPlaneUrl("auth.github")}>
        <GitHubMark className="size-[18px]" />
        Continue with GitHub
      </a>

      {/* The other page, for somebody who took the wrong one, and the two
          other ways in: a person to talk to, and an invitation link, which
          puts you in your team's organization and not one of your own. */}
      <p className="mt-7 text-[15px] leading-normal tracking-extra-tight text-gray-new-30">
        {signup ? "Already have an account?" : "New here?"}{" "}
        <a className={linkClass} href={signup ? "/signin" : "/signup"}>
          {signup ? "Sign in" : "Sign up"}
        </a>
        . Joining your team? Open your invitation link. To see it with somebody first,{" "}
        <a className={linkClass} href="/request-demo">
          book a demo
        </a>
        .
      </p>

      {/* The two cases the button above does not serve, named rather
          than left for somebody to guess at. Both are real paths: an
          invitation link is a token the control plane resolves at
          /auth/invitation, and the contact page reaches a person on a
          known day, which is the only route on this site that does. */}
      <div className="mt-9 border-t border-gray-new-90 pt-6">
        <p className="text-[15px] leading-normal tracking-extra-tight text-gray-new-30">
          Need company sign-in, a security review or a contract?{" "}
          <a className={linkClass} href="/contact#enterprise">
            Talk to us
          </a>
          .
        </p>
        <p className="mt-4 text-[15px] leading-normal tracking-extra-tight text-gray-new-30">
          Want to run it on your own computer? Follow the{" "}
          <a className={linkClass} href="/docs/getting-started/quickstart">
            quickstart
          </a>
          . No account needed.
        </p>
      </div>

      <p className="mt-7 text-[13px] leading-normal tracking-extra-tight text-gray-new-40">
        Signing in stores your GitHub account id, login, name, avatar and verified email address, and
        a session record with your address and browser. Nothing on this site asks for a password. See
        the{" "}
        <button type="button" className={linkClass} onClick={() => openSheet("privacy")}>
          privacy notice
        </button>
        .
      </p>
    </AuthShell>
  );
}
