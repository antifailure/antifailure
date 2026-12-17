"use client";

import { useEffect, useRef, useState } from "react";

import { leadSubmitted } from "@/lib/analytics";
import { controlPlaneUrl } from "@/lib/control-plane-routes";
import { cn } from "@/utils/cn";

import {
  Field,
  FormAlert,
  constraintProblems,
  formFrameClassName,
  outlinedButtonClassName,
  primaryButtonClassName,
  inlineLinkClassName,
  type ConstraintMessages,
} from "@/components/pages/contact/form-kit";

/**
 * The enterprise form on /contact: the one form on this site that takes
 * something from a stranger and is not a job application.
 *
 * WHAT IT REPLACES, because the shape of the failure decides the shape of this
 * component. The site's only commercial route was a waitlist: it posted an
 * address to a function that wrote one row into a store nothing in the
 * repository could read, and mailed nobody, on a domain that publishes no mail
 * exchanger and an SPF policy authorizing no sender. The confirmation promised
 * a message anyway. Nothing could have sent one.
 *
 * So the two rules here are:
 *
 * IT POSTS AT A REAL ENDPOINT. `POST /v1/leads` on the control plane writes a
 * row into the product's own database, which is backed up, restored, drilled,
 * and readable by an operator through `af-control-plane-backup leads`. That is
 * a different host from this one, which is why the endpoint is the only route
 * on that server with a CORS header, scoped to exactly this origin and carrying
 * no credentials. The redesign this page now wears composed the same fields
 * into an email instead, because its copy was a static page on another origin
 * that CORS refuses; on this origin the post works, so it stays.
 *
 * IT SAYS WHICH THING HAPPENED. The response carries `notified`, and the
 * confirmation below renders one of two different sentences from it. On a
 * deployment with a mailer, somebody has been told. On ours today, the lead is
 * recorded and a person reads the queue, and the screen says so in those words.
 * A single cheerful promise of contact would be the waitlist again, with better
 * spacing.
 *
 * THE STATES ARE ALL BUILT, and they are the reason this is a client component
 * on an otherwise static page. Idle; a field that fails its constraint, named
 * under the field with focus moved to it; submitting with the controls
 * disabled and the button saying what it is doing; one error with a human
 * sentence and the form still filled in so nothing is retyped; and a
 * confirmation that replaces the form rather than sitting under it.
 */

type State =
  | { kind: "idle" }
  | { kind: "sending" }
  | { kind: "sent"; notified: boolean }
  | { kind: "failed"; message: string };

/** The sentence under each control when it fails the constraint written on
 *  it. The constraints themselves are the markup below, unchanged. */
const MESSAGES: Record<string, ConstraintMessages> = {
  name: { valueMissing: "Enter your name." },
  email: { valueMissing: "Enter your work email.", typeMismatch: "Enter a valid email address." },
  company: { valueMissing: "Tell us who you work for." },
  seats: { rangeUnderflow: "Use a number of 1 or more.", badInput: "Use a number of 1 or more." },
  message: { valueMissing: "Tell us what your team needs." },
};

const ContactForm = () => {
  const [state, setState] = useState<State>({ kind: "idle" });
  const [errors, setErrors] = useState<Record<string, string>>({});
  const formRef = useRef<HTMLFormElement>(null);
  const confirmationRef = useRef<HTMLDivElement>(null);

  const sending = state.kind === "sending";

  useEffect(() => {
    if (state.kind === "sent") {
      confirmationRef.current?.scrollIntoView({ block: "center", behavior: "instant" });
    }
  }, [state.kind]);

  // A field stops being marked wrong the moment somebody changes it, rather
  // than on the next submission, so the tooltip never sits over a value that
  // has already been fixed.
  function clearError(event: React.FormEvent<HTMLFormElement>) {
    const name = (event.target as HTMLInputElement).name;
    if (name && errors[name]) setErrors(({ [name]: _gone, ...rest }) => rest);
  }

  async function submit(event: React.FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (sending) return;
    const form = event.currentTarget;
    const { errors: found, first } = constraintProblems(form, MESSAGES);
    setErrors(found);
    if (first) {
      first.focus();
      return;
    }
    const data = new FormData(form);
    setState({ kind: "sending" });

    let response: Response;
    try {
      response = await fetch(controlPlaneUrl("leads.create"), {
        method: "POST",
        headers: { "content-type": "application/json" },
        body: JSON.stringify({
          name: String(data.get("name") ?? ""),
          email: String(data.get("email") ?? ""),
          company: String(data.get("company") ?? ""),
          seats: data.get("seats") ? Number(data.get("seats")) : null,
          message: String(data.get("message") ?? ""),
          source: "contact",
        }),
      });
    } catch {
      // A network failure, a blocked request, or an origin the control plane
      // will not answer. The form keeps everything that was typed, because
      // making somebody fill it in twice is how a retry becomes an abandonment.
      setState({
        kind: "failed",
        message:
          "We could not connect. Check your connection and try again. Your answers are saved on this page.",
      });
      // Deliberately not counted. `refused` means the endpoint answered and
      // would not take it, which is a fact about the submission; a request that
      // never arrived says nothing about this person and counting it would put
      // every flaky connection in the denominator of the acquisition funnel.
      return;
    }

    if (response.status === 429) {
      setState({ kind: "failed", message: "Please wait a minute before trying again." });
      leadSubmitted("refused");
      return;
    }

    if (!response.ok) {
      // The server's own sentence when it gave one. A generic failure message
      // on a form is how people conclude a product is broken, and the server's
      // refusals here name the field to fix.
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
      // A 2xx whose body cannot be read is still a recorded lead. The
      // confirmation then says the more conservative of the two things.
    }
    setState({ kind: "sent", notified });
    // THE ONLY PRODUCER OF site.lead_submitted from this page, which is the
    // last step of the acquisition funnel. The event carries the channel the
    // SESSION started on rather than this page's referrer, so the funnel
    // answers what brought somebody here rather than which page held the form.
    // It carries no name, no address and nothing that was typed: see
    // www/lib/beacon.ts for the whole list of what leaves the browser.
    leadSubmitted(notified ? "notified" : "recorded");
    formRef.current?.reset();
  }

  if (state.kind === "sent") {
    return (
      <div ref={confirmationRef} role="status" className={formFrameClassName}>
        <h3 className="text-[28px] leading-dense tracking-tighter text-[#0c0d0d] md:text-2xl">
          Thanks. We have your request.
        </h3>
        <p className="mt-4 text-base leading-normal tracking-tight text-gray-new-30">
          {state.notified
            ? "We will review your requirements and get back to you."
            : "We will review your requirements. You can also book a call below to discuss them at a time that suits you."}
        </p>
        <p className="mt-4 text-base leading-normal tracking-tight text-gray-new-30">
          You can also try the open-source engine with the{" "}
          <a className={inlineLinkClassName} href="/docs/getting-started/quickstart">
            quickstart
          </a>
          . No account required.
        </p>
        <button
          className={cn(outlinedButtonClassName, "mt-7 md:w-full")}
          type="button"
          onClick={() => setState({ kind: "idle" })}
        >
          Send another
        </button>
      </div>
    );
  }

  return (
    <form
      ref={formRef}
      onSubmit={submit}
      onInput={clearError}
      noValidate
      aria-label="Tell us what your team needs"
      className={cn(formFrameClassName, "grid grid-cols-2 gap-6 xl:gap-5 md:grid-cols-1")}
    >
      <Field label="Your name*" name="name" autoComplete="name" required disabled={sending} error={errors.name} />
      <Field
        label="Work email*"
        name="email"
        type="email"
        autoComplete="email"
        required
        disabled={sending}
        error={errors.email}
      />
      <Field
        label="Company*"
        name="company"
        autoComplete="organization"
        required
        disabled={sending}
        error={errors.company}
      />
      <Field
        label="Seats, roughly"
        hint="(optional)"
        placeholder="Skip it if you do not know"
        name="seats"
        type="number"
        min={1}
        inputMode="numeric"
        disabled={sending}
        error={errors.seats}
      />
      <Field
        className="col-span-full"
        label="What you need*"
        name="message"
        tag="textarea"
        rows={4}
        required
        disabled={sending}
        placeholder="Seats and roles, single sign-on, a security review, an agreement to sign, where your data has to stay."
        error={errors.message}
      />

      {state.kind === "failed" ? <FormAlert>{state.message}</FormAlert> : null}

      <div className="col-span-full mt-1 flex items-end justify-between gap-6 sm:flex-col sm:items-stretch sm:gap-4">
        <p className="max-w-[320px] text-sm leading-[1.5] tracking-tight text-gray-new-30 sm:max-w-full">
          We use these details to respond to your request, as the{" "}
          <a className={inlineLinkClassName} href="/privacy">
            privacy policy
          </a>{" "}
          describes.
        </p>
        <button
          className={cn(primaryButtonClassName, "min-w-[152px] shrink-0 px-10 sm:w-full sm:min-w-0")}
          type="submit"
          disabled={sending}
        >
          {/* The label says what is happening rather than staying still while a
              round trip runs. There is no spinner: a disabled control with a
              changed label communicates the same state without animating. */}
          {sending ? "Sending" : "Send it"}
        </button>
      </div>
    </form>
  );
};

export default ContactForm;
