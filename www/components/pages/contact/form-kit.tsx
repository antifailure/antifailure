"use client";

import {
  forwardRef,
  useId,
  type InputHTMLAttributes,
  type ReactNode,
  type SelectHTMLAttributes,
  type TextareaHTMLAttributes,
} from "react";

import { cn } from "@/utils/cn";

import ChevronIcon from "@/components/pages/contact/images/chevron-down-select.inline.svg";

/**
 * What a field on this site looks like, shared by the three forms that take
 * something from a stranger: the enterprise form on /contact, the application
 * on /careers and the demo request on /request-demo.
 *
 * One source of truth, imported rather than copied, for the same reason the
 * enterprise form used to export its FIELD and LABEL strings to the demo form:
 * two copies of what an input looks like drift, and a reader moving between
 * the pages notices before anybody who reads the code does.
 *
 * THE LOOK IS THE REDESIGN'S, THE BEHAVIOUR IS NOT. The redesign drew these
 * square, 44px tall, with the label above and a tooltip error hanging under the
 * field, and it composed every submission into an email because its copy was a
 * static page on another origin. Nothing here sends mail. Each form posts to
 * the control plane exactly as it did, and the kit only dresses it.
 *
 * WHICH RULES DECIDE AN ERROR. The enterprise form and the application form
 * are guarded by the constraints written on their controls (required, an email
 * type, a url type, a minimum), which is what the browser enforced for them
 * before. `constraintProblems` reads those same constraints through the
 * browser's validity API and turns each failure into a sentence under the
 * field instead of the browser's own bubble, so the rules did not change and
 * the sentence now sits where the rest of the page's type does. The demo form
 * keeps its own pure guard in lib/demo-request.ts.
 */

export const labelClassName = "text-[15px] leading-snug tracking-tight text-gray-new-20 md:text-sm";

/** The frame every form on these pages sits in, and its confirmation too, so
 *  the box does not change shape when one replaces the other. */
export const formFrameClassName =
  "relative z-10 border border-gray-new-80 bg-white px-8 py-7 xl:px-7 xl:py-6 md:px-5 md:py-5";

/**
 * The site's pill button, in the two themes these forms use, as class strings
 * for a native <button>. They are the shared Button's `white-filled` and
 * `outlined` themes at size `new`, written out because that component is
 * JavaScript with untyped props and a TypeScript caller cannot pass it
 * children, while a native button needs no wrapper to be disabled or typed.
 */
const pillClassName =
  "inline-flex h-11 cursor-pointer items-center justify-center rounded-full px-7 text-center leading-none whitespace-nowrap tracking-extra-tight transition-colors duration-200 disabled:cursor-not-allowed disabled:opacity-60";
export const primaryButtonClassName = `${pillClassName} bg-[#0c0d0d] font-medium text-white hover:bg-[#303236]`;
export const outlinedButtonClassName = `${pillClassName} border border-gray-new-60 bg-white text-[#0c0d0d] hover:border-[#0c0d0d]`;

/** A link inside a sentence on these pages. */
export const inlineLinkClassName =
  "text-[#0c0d0d] underline decoration-[#0c0d0d]/30 underline-offset-4 transition-colors duration-200 hover:decoration-[#0c0d0d]";

// No `outline-none`. styles/main.css draws the site's green focus-visible
// outline on every input, select and textarea, and a utility here would beat
// that base rule and leave a keyboard user with only a border change to find.
const controlClassName =
  "remove-autocomplete-styles block h-11 w-full appearance-none rounded-none border bg-white px-4 text-base leading-snug tracking-tight text-[#0c0d0d] transition-colors duration-200 placeholder:text-gray-new-50 focus:border-[#0c0d0d] disabled:cursor-default disabled:opacity-60";

function WarningIcon({ className }: { className?: string }) {
  return (
    <svg className={className} width="16" height="16" viewBox="0 0 16 16" fill="none" aria-hidden="true">
      <path
        d="M8 0C3.6 0 0 3.6 0 8s3.6 8 8 8 8-3.6 8-8-3.6-8-8-8Z"
        fill="#FF3621"
        fillOpacity="0.2"
      />
      <path
        d="M8 10a1 1 0 1 1 0 2 1 1 0 0 1 0-2Zm.5-6a.5.5 0 0 1 .5.5v4a.5.5 0 0 1-.5.5h-1a.5.5 0 0 1-.5-.5v-4a.5.5 0 0 1 .5-.5h1Z"
        fill="#FF3621"
      />
    </svg>
  );
}

/**
 * The sentence under a field that is wrong.
 *
 * In the flow under its field rather than hung over what follows. The
 * redesign floated it, which is fine for one error and, when an empty form is
 * submitted, put five of them over the next labels and the acknowledgment's
 * own text, so the reader could not see what each field was.
 *
 * Not `role="alert"`: the control it describes points at it through
 * aria-describedby and carries aria-invalid, and focus moves to that control,
 * so a screen reader reads the sentence as the field's description when it
 * lands there. An alert as well would announce it twice.
 */
export function FieldError({ id, children }: { id?: string; children: ReactNode }) {
  return (
    <div
      id={id}
      className="relative z-20 mt-2.5 flex w-fit max-w-full gap-x-1 border border-[#FF3621]/50 bg-[#fff6f4] py-1.5 pr-3 pl-2 text-sm leading-tight tracking-tight text-[#b3261a]"
    >
      <span
        className="absolute top-0 left-2.5 h-2.5 w-2.5 -translate-y-1.5 rotate-45 border-t border-l border-[#FF3621]/50 bg-[#fff6f4]"
        aria-hidden="true"
      />
      <WarningIcon className="relative top-px size-4 shrink-0" />
      <p className="relative">{children}</p>
    </div>
  );
}

type FieldBase = {
  label: ReactNode;
  hint?: ReactNode;
  error?: string;
  className?: string;
  name: string;
};

type InputField = FieldBase & { tag?: "input" } & InputHTMLAttributes<HTMLInputElement>;
type TextareaField = FieldBase & { tag: "textarea" } & TextareaHTMLAttributes<HTMLTextAreaElement>;
type SelectField = FieldBase & {
  tag: "select";
  options: readonly string[];
  placeholder: string;
} & SelectHTMLAttributes<HTMLSelectElement>;

type FieldProps = InputField | TextareaField | SelectField;

/** A labelled control with its error hanging underneath. */
export const Field = forwardRef<HTMLInputElement & HTMLTextAreaElement & HTMLSelectElement, FieldProps>(
  function Field(props, ref) {
    const { label, hint, error, className, name } = props;
    const id = useId();
    const errorId = `${id}-error`;
    const shared = {
      ref,
      id,
      name,
      "aria-invalid": error ? true : undefined,
      "aria-describedby": error ? errorId : undefined,
    };
    const tone = error ? "border-[#FF3621]/60" : "border-gray-new-80 hover:border-gray-new-60";

    let control: ReactNode;
    if (props.tag === "select") {
      const { tag, label: _l, hint: _h, error: _e, className: _c, options, placeholder, ...rest } = props;
      control = (
        <div className="relative">
          <select
            {...rest}
            {...shared}
            // A required select still on its empty placeholder is :invalid, which
            // is what greys the placeholder without the select being controlled.
            className={cn(controlClassName, tone, "cursor-pointer pr-11 invalid:text-gray-new-50")}
          >
            <option value="" disabled>
              {placeholder}
            </option>
            {options.map((option) => (
              <option key={option} value={option} className="text-[#0c0d0d]">
                {option}
              </option>
            ))}
          </select>
          <ChevronIcon
            className="pointer-events-none absolute top-1/2 right-4 size-4 -translate-y-1/2"
            aria-hidden="true"
          />
        </div>
      );
    } else if (props.tag === "textarea") {
      const { tag, label: _l, hint: _h, error: _e, className: _c, ...rest } = props;
      control = (
        <textarea
          {...rest}
          {...shared}
          className={cn(controlClassName, tone, "h-auto min-h-[132px] resize-y py-[11px] xl:min-h-[120px]")}
        />
      );
    } else {
      const { tag, label: _l, hint: _h, error: _e, className: _c, ...rest } = props;
      control = <input {...rest} {...shared} className={cn(controlClassName, tone)} />;
    }

    return (
      <div className={cn("relative flex min-w-0 flex-col gap-y-2", className)}>
        <label className={labelClassName} htmlFor={id}>
          {label}
          {hint ? <span className="text-gray-new-40"> {hint}</span> : null}
        </label>
        {control}
        {error ? <FieldError id={errorId}>{error}</FieldError> : null}
      </div>
    );
  },
);

/** A checkbox with its sentence beside it, the whole row a 44px target. */
export function Checkbox({
  name,
  error,
  children,
  ...rest
}: { name: string; error?: string; children: ReactNode } & InputHTMLAttributes<HTMLInputElement>) {
  const id = useId();
  const errorId = `${id}-error`;
  return (
    <div className="relative">
      <label
        htmlFor={id}
        className="flex min-h-11 cursor-pointer items-start gap-3 py-2.5 text-sm leading-[1.5] tracking-tight text-gray-new-30"
      >
        <input
          {...rest}
          id={id}
          name={name}
          type="checkbox"
          aria-invalid={error ? true : undefined}
          aria-describedby={error ? errorId : undefined}
          className={cn(
            "mt-[3px] size-4 shrink-0 cursor-pointer rounded-none accent-[#0c0d0d]",
            error && "outline outline-1 outline-[#FF3621]/60",
          )}
        />
        <span>{children}</span>
      </label>
      {error ? <FieldError id={errorId}>{error}</FieldError> : null}
    </div>
  );
}

/**
 * The one sentence a refused or failed submission earns, under the fields and
 * above the button, with everything typed still in place above it.
 */
export function FormAlert({ children }: { children: ReactNode }) {
  return (
    <p
      role="alert"
      className="col-span-full flex gap-x-2 border border-[#FF3621]/50 bg-[#fff6f4] px-4 py-3 text-[15px] leading-normal tracking-tight text-[#b3261a]"
    >
      <WarningIcon className="mt-[3px] size-4 shrink-0" />
      <span>{children}</span>
    </p>
  );
}

/** The sentence for one control that fails its constraints. */
export type ConstraintMessages = Partial<
  Record<"valueMissing" | "typeMismatch" | "rangeUnderflow" | "tooLong" | "badInput", string>
>;

/**
 * Every control in `form` that fails the constraints written on it, as a
 * sentence per control name, in document order.
 *
 * The constraints are the form's own (required, type, min, maxLength), read
 * through the browser's validity API, so the rules are exactly the ones the
 * browser was enforcing when it drew its own bubble. `messages` supplies the
 * sentence; a control with none falls back to the browser's validationMessage,
 * which is never empty for an invalid control.
 */
export function constraintProblems(
  form: HTMLFormElement,
  messages: Record<string, ConstraintMessages>,
): { errors: Record<string, string>; first: HTMLElement | null } {
  const errors: Record<string, string> = {};
  let first: HTMLElement | null = null;
  for (const element of Array.from(form.elements)) {
    if (
      !(element instanceof HTMLInputElement) &&
      !(element instanceof HTMLTextAreaElement) &&
      !(element instanceof HTMLSelectElement)
    ) {
      continue;
    }
    if (!element.name || errors[element.name] || element.validity.valid) continue;
    const said = messages[element.name] ?? {};
    const v = element.validity;
    const reason = v.valueMissing
      ? "valueMissing"
      : v.typeMismatch
        ? "typeMismatch"
        : v.rangeUnderflow
          ? "rangeUnderflow"
          : v.tooLong
            ? "tooLong"
            : v.badInput
              ? "badInput"
              : null;
    errors[element.name] = (reason && said[reason]) || element.validationMessage;
    first ??= element;
  }
  return { errors, first };
}
