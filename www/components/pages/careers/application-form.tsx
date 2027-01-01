"use client";

import { useEffect, useRef, useState } from "react";

import { controlPlaneUrl } from "@/lib/control-plane-routes";
import { cn } from "@/utils/cn";

import {
  Checkbox,
  Field,
  FieldError,
  FormAlert,
  constraintProblems,
  formFrameClassName,
  primaryButtonClassName,
  inlineLinkClassName,
  labelClassName,
  type ConstraintMessages,
} from "@/components/pages/contact/form-kit";

/**
 * The application form, and the four things it refuses to get wrong.
 *
 * IT NEVER SAYS "SENT" UNLESS A ROW EXISTS. The control plane answers 201 with
 * the id it wrote and the submission key it was given. Both are checked here
 * before the confirmation replaces the form, so a 200 from a proxy, a truncated
 * body, or a response belonging to an earlier attempt all land in the failure
 * branch with the answers still on screen. The failure that shape prevents is
 * the one the enterprise form was built to end: a cheerful confirmation over a
 * write that did not happen. A candidate who is told their application is in a
 * queue does not apply again.
 *
 * A RETRY OF THE SAME ANSWERS IS NOT A SECOND APPLICATION. The submission key
 * is generated once per distinct payload and reused for every retry of it, and
 * the server derives the row's primary key from the key and the answers
 * together. So pressing the button again after a timeout cannot create a
 * duplicate, and EDITING an answer and pressing again cannot be silently
 * swallowed as a duplicate of the old one: a changed payload is a new key, a
 * new row, and a real acknowledgment of what was actually recorded.
 *
 * THE ANSWERS SURVIVE EVERY FAILURE. Nothing is reset on a refusal and nothing
 * is cleared on a network error. Every text field is uncontrolled, the chosen
 * role is held in state that no failure branch touches, and the controls are
 * disabled only while a request is in flight, so a failed submission leaves a
 * filled-in form and a button that says to try again. Making somebody retype an
 * introduction is how a retry becomes an abandonment.
 *
 * THE TWO ROLE IDS ARE FIXED, not `useId` values, because /careers links at
 * them: the role cards above point at `#apply-founding_engineer` and
 * `#apply-founding_growth`. The fragment gives the browser a real focusable
 * target, and the effect below reads the same fragment and selects that role,
 * so following the link chooses what the link said it would. Every other field
 * here takes a generated id, which is what the rest of the site's forms do.
 *
 * THE RULES ARE THE CONSTRAINTS ON THE CONTROLS. This form used to leave them
 * to the browser's own bubble, which names and focuses the exact control that
 * is missing, including a radio group and a required acknowledgment, without a
 * round trip. It still enforces exactly those constraints and still focuses
 * that control; constraintProblems in form-kit reads the same validity the
 * bubble did and writes the sentence under the field in the page's own type.
 * Everything the browser cannot check, which is the work link's scheme beyond
 * being a URL, the hidden field, the rate limit and a refused write, still
 * renders in the alert above the button, in the control plane's own words.
 *
 * tools/sitesmoke reads two sentences out of this file, "Application
 * received." and "Try it again", and drives this form on the deployed site by
 * its labels, "Link to your work" among them. Renaming any of them is a change
 * to tools/sitesmoke/workflows.go in the same commit.
 */

const ROLES = [
  { value: "founding_engineer", label: "Founding engineer" },
  { value: "founding_growth", label: "Founding growth" },
] as const;

type Role = (typeof ROLES)[number]["value"];

/** The fragment a role card links at, for the one role it names. */
const ANCHOR: Record<string, Role> = {
  "apply-founding_engineer": "founding_engineer",
  "apply-founding_growth": "founding_growth",
};

type State =
  | { kind: "idle" }
  | { kind: "sending" }
  | { kind: "failed"; message: string }
  | { kind: "sent"; reference: string };

/** The sentence under each control when it fails the constraint written on it. */
const MESSAGES: Record<string, ConstraintMessages> = {
  role: { valueMissing: "Choose a role." },
  name: { valueMissing: "Enter your name." },
  email: { valueMissing: "Enter your email.", typeMismatch: "Check your email address. It should look like name@example.com." },
  projectUrl: { typeMismatch: "Use a full link that starts with https://" },
  why: { valueMissing: "Tell us what you have built or grown, and why this role." },
  compensation: { valueMissing: "Check the box to confirm you understand the pay and equity terms." },
};

const ApplicationForm = () => {
  const [state, setState] = useState<State>({ kind: "idle" });
  const [role, setRole] = useState<Role | "">("");
  const [errors, setErrors] = useState<Record<string, string>>({});
  const confirmationRef = useRef<HTMLDivElement>(null);

  const sending = state.kind === "sending";

  useEffect(() => {
    if (state.kind === "sent") {
      confirmationRef.current?.scrollIntoView({ block: "center", behavior: "instant" });
    }
  }, [state.kind]);

  // The role a card above linked at. Read on mount and again on every
  // fragment change, because a reader who is already on this page and presses
  // the other role's card gets a hashchange and no remount.
  useEffect(() => {
    const fromFragment = () => {
      const chosen = ANCHOR[window.location.hash.replace(/^#/, "")];
      if (chosen) {
        setRole(chosen);
        setErrors(({ role: _gone, ...rest }) => rest);
      }
    };
    fromFragment();
    window.addEventListener("hashchange", fromFragment);
    return () => window.removeEventListener("hashchange", fromFragment);
  }, []);

  // One key per distinct set of answers. A ref rather than state, because it
  // must not depend on a rerender having happened: two submissions in one tick
  // would otherwise both read the initial value and mint two keys for one set
  // of answers, which is the duplicate this exists to prevent.
  const attempt = useRef<{ payload: string; key: string } | null>(null);
  const inFlight = useRef(false);

  function clearError(event: React.FormEvent<HTMLFormElement>) {
    const name = (event.target as HTMLInputElement).name;
    if (name && errors[name]) setErrors(({ [name]: _gone, ...rest }) => rest);
  }

  async function submit(event: React.FormEvent<HTMLFormElement>) {
    event.preventDefault();
    // The ref rather than `sending`, for the same reason: the state behind
    // `sending` is one render behind a submission that has just started.
    if (inFlight.current) return;
    const form = event.currentTarget;
    const { errors: found, first } = constraintProblems(form, MESSAGES);
    setErrors(found);
    if (first) {
      first.focus();
      return;
    }
    const data = new FormData(form);
    const values = {
      name: String(data.get("name") ?? ""),
      email: String(data.get("email") ?? ""),
      role: String(data.get("role") ?? ""),
      projectUrl: String(data.get("projectUrl") ?? ""),
      why: String(data.get("why") ?? ""),
      compensationAcknowledged: data.get("compensation") === "on",
      website: String(data.get("website") ?? ""),
    };
    const payload = JSON.stringify(values);
    if (attempt.current?.payload !== payload) {
      attempt.current = { payload, key: crypto.randomUUID() };
    }
    const key = attempt.current.key;
    inFlight.current = true;
    setState({ kind: "sending" });
    try {
      await send(values, key);
    } finally {
      // In `finally` and nowhere else. Clearing it after the fetch resolves but
      // before the body is read leaves a window in which a second press starts
      // a second request while this one is still deciding what happened.
      inFlight.current = false;
    }
  }

  async function send(values: Record<string, unknown>, key: string) {
    let response: Response;
    try {
      response = await fetch(controlPlaneUrl("applications.create"), {
        method: "POST",
        // No cookie leaves this browser for the control plane. The endpoint is
        // anonymous, and sending credentials to it would be the only reason it
        // needed a credentialed CORS policy.
        credentials: "omit",
        headers: { "content-type": "application/json" },
        signal: AbortSignal.timeout(20000),
        body: JSON.stringify({ ...values, submissionId: key }),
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
      setState({ kind: "failed", message: "Wait a minute, then try again." });
      return;
    }

    if (!response.ok) {
      // The server's own sentence when it gave one: its refusals name the
      // field to fix, and a generic message here would hide that.
      let message = "We couldn’t send your application. Try again in a moment.";
      try {
        const body = (await response.json()) as { error?: unknown };
        if (typeof body.error === "string" && body.error) message = body.error;
      } catch {
        // Keep the default. A body that is not JSON says nothing the status
        // has not already said.
      }
      setState({ kind: "failed", message });
      return;
    }

    // The confirmation is earned here and nowhere else.
    let recorded: { id?: unknown; submissionId?: unknown; recorded?: unknown } = {};
    try {
      recorded = (await response.json()) as typeof recorded;
    } catch {
      // Falls through to the check below, which refuses an unreadable body.
    }
    if (
      recorded.recorded !== true ||
      recorded.submissionId !== key ||
      typeof recorded.id !== "string" ||
      !/^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/.test(recorded.id)
    ) {
      setState({
        kind: "failed",
        message:
          "We couldn’t tell if your application went through. Your answers are still here. Try again. We won’t count it twice.",
      });
      return;
    }
    setState({ kind: "sent", reference: recorded.id });
  }

  if (state.kind === "sent") {
    return (
      <div ref={confirmationRef} role="status" className={formFrameClassName}>
        <h3 className="text-[28px] leading-dense tracking-tighter text-[#0c0d0d] md:text-2xl">
          Application received.
        </h3>
        <p className="mt-4 text-base leading-normal tracking-tight text-gray-new-30">
          Thanks for applying. Our hiring team will review your work in private.
        </p>
        <p className="mt-4 text-base leading-normal tracking-tight text-gray-new-30">
          Save this reference. Include it if you contact us about your application or ask us to delete it.
        </p>
        <p className="mt-2 font-mono text-sm leading-6 break-all text-[#0c0d0d]">{state.reference}</p>
      </div>
    );
  }

  return (
    <form
      onSubmit={submit}
      onInput={clearError}
      noValidate
      aria-label="Apply to join Antifailure"
      className={cn(formFrameClassName, "grid grid-cols-2 gap-6 xl:gap-5 md:grid-cols-1")}
    >
      <fieldset disabled={sending} className="relative col-span-full min-w-0">
        <legend className={labelClassName}>Which role*</legend>
        <div className="mt-2 grid grid-cols-2 gap-3 sm:grid-cols-1 sm:gap-2">
          {ROLES.map((option) => {
            const checked = role === option.value;
            return (
              <label
                key={option.value}
                // scroll-mt because this is a fragment target: the site's sticky
                // header covers the top of the viewport, and the label is what a
                // reader should see whole when the browser lands on the radio
                // inside it.
                htmlFor={`apply-${option.value}`}
                className={cn(
                  "flex min-h-11 scroll-mt-28 cursor-pointer items-center gap-3 border px-4 text-base tracking-tight text-[#0c0d0d] transition-colors duration-200",
                  checked ? "border-[#0c0d0d]" : "border-gray-new-80 hover:border-gray-new-60",
                  errors.role && !checked && "border-[#FF3621]/60",
                )}
              >
                <input
                  id={`apply-${option.value}`}
                  type="radio"
                  name="role"
                  value={option.value}
                  checked={checked}
                  onChange={() => setRole(option.value)}
                  required
                  aria-invalid={errors.role ? true : undefined}
                  aria-describedby={errors.role ? "apply-role-error" : undefined}
                  className="size-4 shrink-0 cursor-pointer accent-[#0c0d0d]"
                />
                {option.label}
              </label>
            );
          })}
        </div>
        {errors.role ? <FieldError id="apply-role-error">{errors.role}</FieldError> : null}
      </fieldset>

      <Field
        label="Your name*"
        name="name"
        autoComplete="name"
        required
        maxLength={200}
        disabled={sending}
        error={errors.name}
      />
      <Field
        label="Email*"
        name="email"
        type="email"
        autoComplete="email"
        required
        maxLength={320}
        disabled={sending}
        error={errors.email}
      />
      {/* Full `gray-new-40` on the hint, not a lighter opacity. An axe run on
          this page once named a /70 hint at 3.11:1, a WCAG AA failure on the
          one word that tells somebody a field is skippable. */}
      <Field
        className="col-span-full"
        label="Link to your work"
        hint="(optional)"
        name="projectUrl"
        type="url"
        maxLength={2000}
        placeholder="https://"
        disabled={sending}
        error={errors.projectUrl}
      />
      <Field
        className="col-span-full"
        label="What have you built or grown, and why this role*"
        name="why"
        tag="textarea"
        rows={6}
        required
        maxLength={4000}
        placeholder="What you made, what broke, what you did about it. A paragraph is fine."
        disabled={sending}
        error={errors.why}
      />

      {/* Empty for a person and filled by most scripted posts. `hidden`
          rather than off-screen positioning, so a screen reader is never
          handed a field it must be told to leave alone. */}
      <div hidden aria-hidden="true">
        <label htmlFor="apply-website">Leave this empty</label>
        <input id="apply-website" name="website" tabIndex={-1} autoComplete="off" />
      </div>

      <div className="col-span-full -my-2">
        {/* The numbers, not a summary of them. Somebody who scrolled straight
            to the form has not read the terms band above it. */}
        <Checkbox name="compensation" required disabled={sending} error={errors.compensation}>
          I understand there is no salary for either role currently. Founding engineer equity is
          0.5% to 2%; founding growth equity is 0.25% to 2%. The specific terms are not yet agreed.
        </Checkbox>
      </div>

      {state.kind === "failed" ? <FormAlert>{state.message}</FormAlert> : null}

      <div className="col-span-full mt-2 flex items-end justify-between gap-6 sm:flex-col sm:items-stretch sm:gap-4">
        <p className="max-w-[300px] text-sm leading-[1.5] tracking-tight text-gray-new-30 sm:max-w-full">
          A person reads your application. We never sell your details or sign you up for a newsletter.
          We automatically delete your application after 180 days. See our{" "}
          <a className={inlineLinkClassName} href="/privacy">
            privacy policy
          </a>
          .
        </p>
        <button
          className={cn(primaryButtonClassName, "min-w-[152px] shrink-0 px-8 sm:w-full sm:min-w-0")}
          type="submit"
          disabled={sending}
        >
          {/* The label says what is happening. There is no spinner: a disabled
              control with a changed label carries the same state without
              animating. */}
          {sending ? "Sending application" : state.kind === "failed" ? "Try it again" : "Send application"}
        </button>
      </div>

      <noscript>
        <p className="col-span-full text-sm leading-6 tracking-tight text-[#b3261a]">
          Turn on JavaScript in your browser to send your application.
        </p>
      </noscript>
    </form>
  );
};

export default ApplicationForm;
