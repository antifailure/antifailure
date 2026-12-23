// The vocabulary of a UI inspection, shared by every part of it.
//
// A finding here is a measurement, never an opinion: each one carries what was
// measured, so somebody can check it. The severity says which kind of claim it
// is. A defect is something the interface did wrong whoever is looking. Advice
// is a cost some people pay. The engine's policy decides what each one does to
// a merge; nothing in the runner does.

import type { Page as PWPage } from 'playwright';
import type { Viewport } from '../explore.ts';

export type Severity = 'defect' | 'advice';

/** Every kind, with the severity it carries unless a measurement says worse. */
export const UI_KINDS = {
  page_overflow: 'defect', text_clipped: 'defect', text_truncated: 'advice', text_overlap: 'defect',
  control_covered: 'defect', low_contrast: 'advice', broken_image: 'defect', placeholder_text: 'defect',
  raw_error: 'defect', small_target: 'advice', unnamed_control: 'advice', focus_invisible: 'advice',
  focus_trapped: 'defect', uncaught_error: 'defect', hydration_mismatch: 'defect', script_failed: 'defect',
  server_error: 'defect', layout_shift: 'advice', blank_page: 'defect', stuck_loading: 'defect',
  no_timeout: 'advice', false_success: 'defect', silent_failure: 'defect', false_empty: 'defect',
  lost_input: 'defect', no_recovery: 'defect', text_breaks_when_longer: 'advice',
  text_breaks_when_larger: 'advice', double_submit: 'defect', stale_response: 'defect',
  dead_control: 'defect', no_feedback: 'advice',
  /** Something that works on its own and stops working after something else. */
  breaks_after: 'defect',
  // Found by using the page the way different people do.
  code_disclosed: 'defect', code_not_checked: 'defect', password_visible: 'defect', wrong_label: 'defect',
  enter_does_nothing: 'advice', never_enabled: 'defect', paste_blocked: 'advice', rejects_real_people: 'defect',
  date_shifts: 'defect', mixed_messages: 'defect', message_too_brief: 'defect', lost_on_reload: 'defect',
  scroll_stuck: 'defect', request_storm: 'defect', gone_on_phone: 'defect', hidden_until_hover: 'defect',
  control_unreachable: 'defect', not_sized_for_phones: 'defect', zoom_locked: 'advice',
  // Found by holding the page to what it says about itself.
  wrong_order: 'defect', picks_another: 'defect', copies_wrong: 'defect', hidden_under_header: 'defect',
  does_not_add_up: 'defect', enter_does_another: 'defect', back_ignored: 'defect', choice_ignored: 'defect',
  limit_only_on_page: 'defect', still_signed_in: 'defect',
  // Found by working the way some people do.
  lost_under_setting: 'defect', typed_is_changed: 'defect', typing_swallowed: 'defect', enter_while_composing: 'defect',
  slow_press_ignored: 'defect', selects_hidden: 'defect', count_mismatch: 'defect', limit_disagrees: 'defect',
  file_kept: 'defect', clock_drifts: 'defect', not_kept: 'defect', slider_off: 'defect', cannot_drop_last: 'defect',
  new_tab_ignored: 'defect', left_behind: 'defect', stale_until_reload: 'defect', filter_keeps_page: 'defect',
  mouse_only: 'defect', dead_link: 'defect',
  // What a careful designer would send back. None of these can fail a check.
  button_wraps: 'advice', thin_small_text: 'advice', out_of_line: 'advice', animates_layout: 'advice',
  almost_a_token: 'advice', under_browser_bar: 'advice', poor_preview: 'advice',
} as const satisfies Record<string, Severity>;
export type UIKind = keyof typeof UI_KINDS;

export type Condition =
  | 'api_error' | 'api_hang' | 'offline' | 'text_long' | 'text_large'
  /** The engine really broke the database while the page was open. */
  | 'database_down';

/** One reading, before findings are merged across viewports and users. */
export interface UIObservation {
  readonly kind: UIKind;
  readonly severity: Severity;
  /** url is the raw address. inspect.ts reduces and scrubs it before reporting. */
  readonly url: string;
  /** control is the accessible name or the visible text of what is responsible. */
  readonly control?: string;
  readonly confidence: 'high' | 'medium';
  readonly detail: string;
  readonly fix: string;
  readonly measured: Readonly<Record<string, number | string>>;
}

/** What one part of the inspection produced. missing names what it could not
 *  check and why, so a gap never reads as a clean page. */
export interface Reading {
  readonly observations: readonly UIObservation[];
  readonly missing: readonly string[];
  /** tried is how many presses it made, to tell one that failed from a check that
   *  has not looked. */
  readonly tried?: number;
}

/** Opens a fresh page in a fresh context that is already signed in, with the
 *  runtime watcher attached. The caller closes it. */
export interface OpenedPage { readonly pw: PWPage; readonly close: () => Promise<void> }
export interface OpenOptions {
  readonly viewport: Viewport;
  readonly colorScheme?: 'light' | 'dark';
  readonly reducedMotion?: 'reduce' | 'no-preference';
  /** timezone is where the person is, for a page that shows a day. */
  readonly timezone?: string;
}
export type OpenPage = (options: OpenOptions) => Promise<OpenedPage>;

/** How often the simulated population met a finding. */
export interface UserRate {
  readonly affected: number;
  readonly exposed: number;
  /** low and high are the Wilson 95 percent interval on the rate. */
  readonly low: number;
  readonly high: number;
  /** first is the index of the first user who met it, which replays it. */
  readonly first: number;
}

export interface UIFinding extends UIObservation {
  readonly viewports: readonly string[];
  readonly condition?: Condition;
  readonly users?: UserRate;
  readonly reproduction: readonly string[];
  /** extra is true for what only the time left over found. Another machine
   *  might not have, so it is shown and does not decide the verdict. */
  readonly extra?: boolean;
}

/** The `ui` field of the job document. */
export interface UIJobDoc {
  readonly seed: string;
  readonly startPaths?: readonly string[];
  readonly persona?: string;
  /** changed are the routes the change under review touches. They are looked at
   *  first and the walks begin there. Absent means nobody said. */
  readonly changed?: readonly string[];
  /** everywhere is true when the change reaches the application and cannot be tied
   *  to pages. Every place on the map then decides. */
  readonly everywhere?: boolean;
  /** hosts are the ones the manifest names, and the only ones an error may be
   *  reported as naming. */
  readonly hosts?: readonly string[];
  /** hostKey hashes the host names an error holds, so that the engine can ask for
   *  one it knows. It is made for one run and is never reported. */
  readonly hostKey?: string;
  /** routes is every route the code declares, to name the ones nobody reached. */
  readonly routes?: readonly string[];
  readonly maxPages?: number;
  /** maxWalks ends the walks early. Absent, they go on until the time is spent. */
  readonly maxWalks?: number;
  readonly users?: number;
  readonly stepsPerUser?: number;
  readonly viewports?: readonly Viewport[];
  readonly conditions?: readonly Condition[];
  /** maxMs is when the time left over ends. What decides the verdict may go past
   *  it, and is stopped at three times as long. */
  readonly maxMs?: number;
  /** outage is where to ask the engine to stop the real database and to start
   *  it again. Absent when the runtime cannot, and the report says so. */
  readonly outage?: { readonly url: string; readonly token: string };
}

/** The `ui` field of the result document. */
export interface UIReport {
  readonly seed: string;
  readonly persona: string;
  /** fail when the work that is always done found a defect, blocked when it could
   *  not be finished, and skipped when what answers is data rather than a page. */
  readonly verdict: 'pass' | 'fail' | 'blocked' | 'skipped';
  readonly detail: string;
  readonly findings: readonly UIFinding[];
  readonly pages: readonly string[];
  readonly conditions: readonly Condition[];
  readonly users: number;
  readonly map: { readonly states: number; readonly transitions: number; readonly flows: readonly string[]; readonly unreached: readonly string[]; readonly refused: readonly string[];
    /** linked is every place a read page links to. opened and notOpened add up to it. */
    readonly linked: number; readonly opened: number; readonly notOpened: readonly { readonly why: string; readonly places: number }[] };
  /** walks says how far past the map the run went before its budget ended. */
  readonly walks: { readonly taken: number; readonly longest: number; readonly unseen: number; readonly ended: string };
  /** unfinished names what the verdict needs and does not have. Anything in it
   *  means the change was not judged, whatever else was found. */
  readonly unfinished: readonly string[];
  /** leftOut says in one sentence what the time left over did not reach. */
  readonly leftOut: string;
  /** coreOnly are the places that decide and were given the core checks alone,
   *  because the full set goes to the nearest. */
  readonly coreOnly: readonly string[];
  readonly missing: readonly string[];
  /** decidedMs is how long the work that decides the verdict took. */
  readonly decidedMs: number;
  readonly durationMs: number;
}
