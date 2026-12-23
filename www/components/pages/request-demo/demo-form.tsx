"use client";

import { useRef, useState } from "react";

import { leadSubmitted } from "@/lib/analytics";
import { controlPlaneUrl } from "@/lib/control-plane-routes";
import {
  COUNTRIES,
  ORG_TYPES,
  composeDemoLead,
  demoRequestProblem,
  type DemoRequestFields,
  type DemoRequestProblem,
} from "@/lib/demo-request";
import { cn } from "@/utils/cn";

import {
  Checkbox,
  Field,
  FormAlert,
  formFrameClassName,
  primaryButtonClassName,
  inlineLinkClassName,
} from "@/components/pages/contact/form-kit";

/**
 * The demo-request form on /request-demo.
 *
 * It is the enterprise form's twin, on purpose. It posts to the same endpoint
 * (POST /v1/leads), reads the same `notified` back, renders the same states,
 * and wears the same field vocabulary from form-kit, imported rather than
 * copied. The differences are the ones the page needs: the Harvey field set a
 * sales team asks for, an organization type and a country as selects, and a
 * marketing opt-in. The extra fields the leads table has no column for are
 * folded into the message by composeDemoLead, and `source` is "demo".
 *
 * THE STATES ARE ALL BUILT, which is why this is a client component on an
 * otherwise static page. Idle; a field that is wrong, named under that field
 * with focus moved to it; sending, with every control disabled and the button
 * naming what it is doing and no spinner; one error with a human sentence and
 * the form still filled so nothing is retyped; and a confirmation that
 * replaces the form. Validation runs here before the network, through
 * demoRequestProblem in lib/demo-request.ts, so a missing field is answered
 * instantly rather than after a round trip, one field at a time in the order
 * they appear.
 *
 * THE HONEYPOT is a field a person never sees and a bot fills. It is off-screen
 * rather than display:none, because a bot reads the computed style; it is out
 * of the tab order and autocomplete; and when it comes back with anything in
 * it, the form shows the same confirmation it shows a real submission and posts
 * nothing. A bot that believes it succeeded does not retry, and no row is
 * written. /v1/leads keeps its rate limit and its exact-origin CORS underneath.
 * .github/workflows/signup.yml checks the deployed page for this field and for
 * every required control by name, so renaming one is a change there too.
 */

type State =
  | { kind: "idle" }
  | { kind: "sending" }
  | { kind: "sent"; notified: boolean }
  | { kind: "failed"; message: string };

const DemoForm = () => {
  const [state, setState] = useState<State>({ kind: "idle" });
  const [problem, setProblem] = useState<DemoRequestProblem | null>(null);
  const formRef = useRef<HTMLFormElement>(null);

  const sending = state.kind === "sending";
  const errorFor = (field: keyof DemoRequestFields) =>
    problem?.field === field ? problem.message : undefined;

  function clearError(event: React.FormEvent<HTMLFormElement>) {
    if (problem && (event.target as HTMLInputElement).name === problem.field) setProblem(null);
  }

  async function submit(event: React.FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (sending) return;
    const form = event.currentTarget;
    const data = new FormData(form);

    // The honeypot, checked first. A person leaves it empty because they never
    // see it; a bot fills it. Answer the way a real submission is answered and
    // write nothing, so the bot learns nothing and does not come back.
    if (String(data.get("company_website") ?? "").trim() !== "") {
      setState({ kind: "sent", notified: false });
      formRef.current?.reset();
      return;
    }

    const fields: DemoRequestFields = {
      firstName: String(data.get("firstName") ?? ""),
      lastName: String(data.get("lastName") ?? ""),
      email: String(data.get("email") ?? ""),
      company: String(data.get("company") ?? ""),
      jobTitle: String(data.get("jobTitle") ?? ""),
      phone: String(data.get("phone") ?? ""),
      orgType: String(data.get("orgType") ?? ""),
      country: String(data.get("country") ?? ""),
      marketingOptIn: data.get("marketingOptIn") === "on",
    };

    const found = demoRequestProblem(fields);
    setProblem(found);
    if (found) {
      // The form keeps everything typed; the sentence goes under the field it
      // names and focus goes with it, so the reader lands on the thing to fix.
      const control = form.elements.namedItem(found.field);
      if (control instanceof HTMLElement) control.focus();
      if (state.kind === "failed") setState({ kind: "idle" });
      return;
    }

    setState({ kind: "sending" });

    let response: Response;
    try {
      response = await fetch(controlPlaneUrl("leads.create"), {
        method: "POST",
        headers: { "content-type": "application/json" },
        body: JSON.stringify(composeDemoLead(fields)),
      });
    } catch {
      setState({
        kind: "failed",
        message:
          "We could not connect. Check your connection and try again. Your answers are saved on this page.",
      });
      return;
    }

    if (response.status === 429) {
      setState({ kind: "failed", message: "Please wait a minute before trying again." });
      leadSubmitted("refused");
      return;
    }

    if (!response.ok) {
      let message = "We could not send your request. Please try again in a moment.";
      try {
        const body = (await response.json()) as { error?: unknown };
        if (typeof body.error === "string" && body.error) message = body.error;
      } catch {
        // Keep the default.
      }
      setState({ kind: "failed", message });
      leadSubmitted("refused");
      return;
    }

    let notified = false;
    try {
      const body = (await response.json()) as { notified?: unknown };
      notified = body.notified === true;
    } catch {
      // A 2xx whose body cannot be read is still a recorded lead.
    }
    setState({ kind: "sent", notified });
    leadSubmitted(notified ? "notified" : "recorded");
    formRef.current?.reset();
  }

  if (state.kind === "sent") {
    return (
      <div role="status" className={formFrameClassName}>
        <h2 className="text-[28px] leading-dense tracking-tighter text-[#0c0d0d] md:text-2xl">
          Thanks. We have your demo request.
        </h2>
        <p className="mt-4 text-base leading-normal tracking-tight text-gray-new-30">
          {state.notified
            ? "We will get in touch to arrange a walkthrough for your team."
            : "We will review your request and get in touch to arrange a walkthrough."}
        </p>
        <p className="mt-4 text-base leading-normal tracking-tight text-gray-new-30">
          In a hurry?{" "}
          <a className={inlineLinkClassName} href="/contact#book">
            Pick a time in our calendar
          </a>
          .
        </p>
        <p className="mt-4 text-base leading-normal tracking-tight text-gray-new-30">
          Want to try it while you wait? Follow the{" "}
          <a className={inlineLinkClassName} href="/docs/getting-started/quickstart">
            quickstart
          </a>{" "}
          to run Antifailure locally. No account required.
        </p>
      </div>
    );
  }

  return (
    <form
      ref={formRef}
      onSubmit={submit}
      onInput={clearError}
      noValidate
      aria-label="Book a demo"
      className={cn(formFrameClassName, "grid grid-cols-2 gap-6 xl:gap-5 md:grid-cols-1")}
    >
      <Field
        label="First name*"
        name="firstName"
        autoComplete="given-name"
        required
        disabled={sending}
        error={errorFor("firstName")}
      />
      <Field
        label="Last name*"
        name="lastName"
        autoComplete="family-name"
        required
        disabled={sending}
        error={errorFor("lastName")}
      />
      <Field
        label="Business email*"
        name="email"
        type="email"
        autoComplete="email"
        required
        disabled={sending}
        error={errorFor("email")}
      />
      <Field
        label="Company name*"
        name="company"
        autoComplete="organization"
        required
        disabled={sending}
        error={errorFor("company")}
      />
      <Field
        label="Job title*"
        name="jobTitle"
        autoComplete="organization-title"
        required
        disabled={sending}
        error={errorFor("jobTitle")}
      />
      <Field
        label="Phone"
        hint="(optional)"
        name="phone"
        type="tel"
        autoComplete="tel"
        inputMode="tel"
        disabled={sending}
        error={errorFor("phone")}
      />
      <Field
        label="Organization type*"
        name="orgType"
        tag="select"
        placeholder="Select one"
        options={ORG_TYPES}
        required
        defaultValue=""
        disabled={sending}
        error={errorFor("orgType")}
      />
      <Field
        label="Country*"
        name="country"
        tag="select"
        placeholder="Select one"
        options={COUNTRIES}
        autoComplete="country-name"
        required
        defaultValue=""
        disabled={sending}
        error={errorFor("country")}
      />

      {/* The honeypot. Off-screen rather than display:none so a bot reading the
          computed style still finds it, out of the tab order and autocomplete
          so a person using a keyboard or a password manager never lands in it,
          and marked aria-hidden so a screen reader skips it. */}
      <div aria-hidden className="absolute top-[-9999px] left-[-9999px] h-0 w-0 overflow-hidden">
        <label htmlFor="demo-company_website">Company website</label>
        <input id="demo-company_website" name="company_website" type="text" tabIndex={-1} autoComplete="off" />
      </div>

      <div className="col-span-full -my-2">
        <Checkbox name="marketingOptIn" disabled={sending}>
          Send me occasional product updates.
        </Checkbox>
      </div>

      {state.kind === "failed" ? <FormAlert>{state.message}</FormAlert> : null}

      <div className="col-span-full flex items-end justify-between gap-6 sm:flex-col sm:items-stretch sm:gap-4">
        <p className="max-w-[300px] text-sm leading-[1.5] tracking-tight text-gray-new-30 sm:max-w-full">
          We use these details to respond to your request.
        </p>
        <button
          className={cn(primaryButtonClassName, "min-w-[152px] shrink-0 px-8 sm:w-full sm:min-w-0")}
          type="submit"
          disabled={sending}
        >
          {/* No spinner: a disabled control with a changed label says the same
              thing without animating. */}
          {sending ? "Sending" : "Book a demo"}
        </button>
      </div>
    </form>
  );
};

export default DemoForm;
