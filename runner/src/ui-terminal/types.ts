// The vocabulary of an inspection of a command line program.
//
// It says what ../ui/types.ts says about a page: a finding is a measurement and
// never an opinion, a defect is something the program did wrong whoever is
// using it, and advice is a cost some people pay. The report has the shape the
// inspection of a page has, so one reader serves both.

import type { Severity } from '../ui/types.ts';

export const TERMINAL_KINDS = {
  crashed: 'defect', hangs: 'defect', interrupt_ignored: 'defect', terminal_left_broken: 'defect',
  wrong_exit_status: 'defect', option_does_not_work: 'defect', command_does_not_work: 'defect',
  option_ignored: 'defect', alias_differs: 'defect', output_not_as_promised: 'defect',
  raw_value_shown: 'defect', raw_error: 'defect', text_mangled: 'defect', text_overlap: 'defect',
  blank_screen: 'defect', resize_ignored: 'defect', selection_lost: 'defect', dead_key: 'defect',
  quit_does_not_work: 'defect', key_misread: 'defect', backspace_broken: 'defect', secret_shown: 'defect',
  escapes_when_piped: 'defect', unclear_answer_accepted: 'defect', default_answer_wrong: 'defect',
  asks_forever: 'defect', failure_hidden: 'defect', silent_failure: 'defect', stuck_loading: 'defect',
  request_storm: 'defect', missing_ignored: 'defect', bad_value_accepted: 'defect', answer_misread: 'defect', not_kept: 'defect', typed_is_changed: 'defect', count_wrong: 'defect', wrong_order: 'defect', example_does_not_work: 'defect', last_line_lost: 'defect',
  no_color_ignored: 'advice', text_cut: 'advice', no_timeout: 'advice', interrupted_as_success: 'advice',
  error_on_stdout: 'advice', help_exits_nonzero: 'advice', typo_ignored: 'advice', wrong_plural: 'advice', paste_lost: 'advice', refusal_says_nothing: 'advice',
} as const satisfies Record<string, Severity>;
export type TerminalKind = keyof typeof TERMINAL_KINDS;

/** One thing seen, before the same thing seen elsewhere is folded into it. */
export interface TerminalObservation {
  readonly kind: TerminalKind;
  /** url is the invocation as a person would type it. The name is the page's. */
  readonly url: string;
  /** control is the option, key, command or question that is responsible. */
  readonly control?: string;
  /** severity is given when a measurement says better than the kind does. */
  readonly severity?: Severity;
  readonly confidence?: 'high' | 'medium';
  readonly detail: string;
  readonly fix: string;
  readonly measured?: Readonly<Record<string, string | number>>;
  readonly condition?: string;
  /** terminal is its size, "80 by 24", when a size was part of it. */
  readonly terminal?: string;
  readonly reproduction: readonly string[];
}

export interface TerminalFinding {
  readonly kind: TerminalKind;
  readonly severity: Severity;
  readonly url: string;
  readonly control?: string;
  readonly viewports: readonly string[];
  readonly condition?: string;
  readonly confidence: 'high' | 'medium';
  readonly detail: string;
  readonly fix: string;
  readonly measured: Readonly<Record<string, string | number>>;
  readonly reproduction: readonly string[];
}

export interface TerminalReport {
  readonly surface: 'terminal';
  readonly seed: string;
  readonly persona: '';
  readonly verdict: 'pass' | 'fail' | 'blocked' | 'skipped';
  readonly detail: string;
  readonly findings: readonly TerminalFinding[];
  /** pages are the invocations and screens that were looked at. */
  readonly pages: readonly string[];
  readonly conditions: readonly string[];
  readonly users: 0;
  readonly map: { readonly states: number; readonly transitions: number; readonly flows: readonly string[]; readonly unreached: readonly string[]; readonly refused: readonly string[] };
  readonly walks: { readonly taken: 0; readonly longest: 0; readonly unseen: 0; readonly ended: 'finished' | 'stopped' };
  /** unfinished names what the verdict needs and the run did not get to. */
  readonly unfinished: readonly string[];
  readonly leftOut: string;
  readonly missing: readonly string[];
  readonly durationMs: number;
}
