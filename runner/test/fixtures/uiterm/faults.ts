// Each fault is turned on in a program that is otherwise healthy. The inspection
// has to say that one thing, and about the healthy one nothing.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { inspectWith, type Which } from './check.ts';

const FAULTS: Record<Which, Record<string, string>> = {
  parcels: {
    ghost_command: 'command_does_not_work', ghost_option: 'option_does_not_work', short_alias: 'option_does_not_work', ghost_choice: 'option_does_not_work', zero_on_error: 'wrong_exit_status', error_on_stdout: 'error_on_stdout',
    damaged_trace: 'crashed', damaged_hidden: 'failure_hidden', save_hidden: 'failure_hidden', number_unchecked: 'bad_value_accepted', typo: 'typo_ignored', no_color: 'no_color_ignored', piped_colour: 'escapes_when_piped',
    reverse_ignored: 'option_ignored', limit_ignored: 'option_ignored', equals_ignored: 'option_ignored', json_broken: 'output_not_as_promised', old_version: 'output_not_as_promised', plural: 'wrong_plural', cut: 'text_cut',
    done_nothing: 'missing_ignored', off_by_one: 'missing_ignored', add_nothing: 'raw_value_shown', long_trace: 'crashed', search_pattern: 'crashed', no_address: 'crashed', mangles: 'text_mangled', drops_comma: 'typed_is_changed', forgets: 'not_kept',
    count_off: 'count_wrong', text_order: 'wrong_order', token_shown: 'secret_shown', hang_deaf: 'interrupt_ignored', no_timeout: 'no_timeout', offline_quiet: 'silent_failure', server_error_hidden: 'failure_hidden', html_trace: 'crashed', help_status: 'help_exits_nonzero', unknown_command_ok: 'typo_ignored',
  },
  seating: {
    default_lost: 'default_answer_wrong', number_trace: 'crashed', number_unchecked: 'bad_value_accepted', range_unchecked: 'bad_value_accepted', date_unchecked: 'bad_value_accepted', maybe_is_yes: 'unclear_answer_accepted', enter_is_yes: 'default_answer_wrong', capital_is_no: 'answer_misread',
    deaf: 'interrupt_ignored', password_echo: 'secret_shown', password_printed: 'secret_shown', ansi_left: 'terminal_left_broken', eof_forever: 'asks_forever', eof_trace: 'crashed', interrupt_trace: 'crashed',
  },
  board: {
    no_terminal_trace: 'crashed', undefined_detail: 'raw_value_shown', no_color: 'no_color_ignored', overflow: 'text_overlap', stale_size: 'resize_ignored', resize_deaf: 'resize_ignored', no_scroll: 'selection_lost', runs_off: 'selection_lost', ghost_key: 'dead_key', toggle_dead: 'dead_key', leaves_alt: 'terminal_left_broken',
    arrow_is_escape: 'key_misread', letters_are_commands: 'key_misread', deaf: 'interrupt_ignored', forgets: 'not_kept', byte_backspace: 'backspace_broken', quit_dead: 'quit_does_not_work', quit_status: 'wrong_exit_status', no_paste: 'paste_lost', failure_hidden: 'failure_hidden', stuck: 'stuck_loading',
  },
};
/** What a fault brings with it: one that is the same fault seen another way. */
const ALSO: Record<string, readonly string[]> = { piped_colour: ['no_color_ignored'], hang_deaf: ['no_timeout'], ansi_left: ['no_color_ignored'],
  // It takes whatever int() takes, so the range goes with the check.
  number_trace: ['bad_value_accepted'] };

/** Faults that can stand beside each other. One by one is half an hour, so that
 *  is for UITERM_ONE_BY_ONE, and every change to a detector is worth it. */
const TOGETHER: Record<Which, readonly (readonly string[])[]> = {
  parcels: [
    ['ghost_command', 'ghost_option', 'short_alias', 'damaged_trace', 'no_color', 'reverse_ignored', 'old_version', 'cut', 'off_by_one', 'add_nothing', 'mangles', 'offline_quiet'],
    ['ghost_choice', 'damaged_hidden', 'typo', 'piped_colour', 'limit_ignored', 'json_broken', 'done_nothing', 'long_trace', 'plural', 'server_error_hidden', 'help_status', 'unknown_command_ok'],
    ['save_hidden', 'number_unchecked', 'equals_ignored', 'search_pattern', 'drops_comma', 'count_off', 'token_shown', 'html_trace', 'no_address', 'text_order', 'hang_deaf', 'no_timeout'],
    ['zero_on_error'], ['error_on_stdout', 'forgets'],
  ],
  seating: [['default_lost', 'number_unchecked', 'maybe_is_yes', 'deaf', 'password_printed', 'ansi_left', 'eof_forever'], ['number_trace', 'date_unchecked', 'enter_is_yes', 'password_echo', 'interrupt_trace'], ['range_unchecked', 'capital_is_no', 'eof_trace']],
  board: [
    ['no_terminal_trace', 'undefined_detail', 'no_color', 'overflow', 'no_scroll', 'ghost_key', 'letters_are_commands', 'deaf', 'quit_status', 'failure_hidden'],
    ['resize_deaf', 'runs_off', 'toggle_dead', 'leaves_alt', 'arrow_is_escape', 'forgets', 'byte_backspace', 'stuck'], ['stale_size', 'quit_dead', 'no_paste'],
  ],
};

const elsewhere = process.platform !== 'linux' ? 'only Linux can keep a program in' : false;
export function proveEvery(which: Which): void {
  test(`${which} as it should be has nothing said about it`, { timeout: 900_000, skip: elsewhere }, async () => {
    const r = await inspectWith(which); assert.deepEqual(r.findings.map((f) => `${f.kind}: ${f.detail}`), []); assert.equal(r.verdict, 'pass', r.detail); assert.deepEqual(r.unfinished, []);
  });
  test(`every fault of ${which} is found, and nothing else`, { timeout: 3_600_000, skip: elsewhere }, async (t) => {
    const all = Object.keys(FAULTS[which]); const groups = process.env['UITERM_ONE_BY_ONE'] ? all.map((f) => [f]) : TOGETHER[which];
    assert.deepEqual([...groups.flat()].sort(), [...all].sort(), 'a fault that is in no group is a detector nobody tests');
    for (const group of groups) await t.test(group.join(' and '), async () => {
      const r = await inspectWith(which, ...group); const kinds = [...new Set(r.findings.map((f) => f.kind as string))];
      const want = [...new Set(group.map((f) => FAULTS[which][f]!))]; const also = group.flatMap((f) => ALSO[f] ?? []);
      assert.deepEqual(want.filter((k) => !kinds.includes(k)), [], `not found. It found ${r.findings.map((f) => `${f.kind} (${f.control ?? f.url})`).join(', ') || 'nothing'}. ${r.missing.join(' ')}`);
      assert.deepEqual(kinds.filter((k) => !want.includes(k) && !also.includes(k)), [], 'something was called what it is not');
    });
  });
}
