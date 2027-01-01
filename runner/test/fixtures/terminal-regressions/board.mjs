// A program that takes over the screen. Healthy as it stands.
const FAULTS = new Set([process.env.TEST_FAULT]);
const bad = (name) => FAULTS.has(name);
if (!process.stdin.isTTY || !process.stdout.isTTY) {
  if (bad('no_terminal_trace')) process.stdin.setRawMode(true);
  console.error('board needs a terminal'); process.exit(2);
}
const base = process.env.AF_BASE_URL;
let items = ['Water the tomatoes in the greenhouse', 'Call the plumber about the kitchen', 'Return the library books on Friday', 'Fix the gate', 'Look for the lost umbrella upstairs', 'Oil the bicycle', 'Paint the fence behind the shed', 'Sharpen the knives'];
let at = 0; let top = 0; let mode = 'list'; let field = ''; let note = ''; let marked = new Set(); let state = 'ready'; let asked = false;
const out = (t) => process.stdout.write(t);
const colour = (c, t) => (process.env.NO_COLOR && !bad('no_color') ? t : `\u001b[${c}m${t}\u001b[0m`);
const wide = (c) => (/[\u1100-\u115f\u2e80-\ua4cf\uac00-\ud7a3\uf900-\ufaff\ufe30-\ufe6f\uff00-\uff60]/.test(c) ? 2 : /\p{M}/u.test(c) ? 0 : 1);
function fit(text, room) {
  if (bad('overflow')) return text;
  if (room <= 0) return '';
  let used = 0; let s = ''; const all = [...text]; const total = all.reduce((n, c) => n + wide(c), 0);
  if (total <= room) return text;
  for (const c of all) { if (used + wide(c) > room - 1) break; s += c; used += wide(c); }
  return `${s}\u2026`;
}
let size = { rows: process.stdout.rows, cols: process.stdout.columns };
function draw() {
  if (!bad('stale_size')) size = { rows: process.stdout.rows, cols: process.stdout.columns };
  const { rows, cols } = size; out('\u001b[2J\u001b[H');
  if (rows < 6 || cols < 24) { out(fit('Too small', cols)); return; }
  const line = (r, t) => out(`\u001b[${r};1H${t}`);
  line(1, colour('1;36', fit('Board', cols)));
  if (state !== 'ready') { line(3, fit(state, cols)); line(rows, fit('q quit', cols)); return; }
  if (mode === 'help') { line(3, fit('This board keeps a list of small jobs.', cols)); line(rows, fit('esc back  q quit', cols)); return; }
  if (mode === 'detail') { line(3, fit(`Job: ${bad('undefined_detail') ? items[at + 1] : items[at]}`, cols)); line(4, fit(marked.has(at) ? 'It is done.' : 'It is open.', cols)); line(rows, fit('esc back  q quit', cols)); return; }
  const space = rows - 5; if (!bad('no_scroll')) { if (at < top) top = at; if (at >= top + space) top = at - space + 1; }
  if (!items.length) line(3, fit('No jobs yet.', cols));
  items.slice(top, top + space).forEach((t, i) => { const n = top + i; line(3 + i, `${n === at ? '>' : ' '} ${marked.has(n) ? '[x]' : '[ ]'} ${fit(t, cols - 7)}`); });
  if (mode === 'add') { line(rows - 1, fit(`New job: ${field}`, cols)); line(rows, fit('enter save  esc cancel', cols)); } else { line(rows - 1, fit(note, cols)); line(rows, fit(`j/k move  enter open  space toggle  n new  ? help${bad('ghost_key') ? '  f filter' : ''}  q quit`, cols)); }
}
function leave(code) { if (!bad('leaves_alt')) out('\u001b[?25h\u001b[?1049l'); process.stdin.setRawMode(false); process.exit(code); }
if (!bad('late_alt')) out('\u001b[?1049h\u001b[?25l');
process.stdin.setRawMode(true); process.stdin.resume(); process.stdin.setEncoding('utf8');
if (!bad('resize_deaf')) process.stdout.on('resize', draw);
const KEYS = { '\u001b[A': 'up', '\u001b[B': 'down', '\u001bOA': 'up', '\u001bOB': 'down', '\r': 'enter', '\u001b': 'esc', '\u007f': 'back', '\u0003': 'ctrl-c' };
const segments = new Intl.Segmenter('en', { granularity: 'grapheme' });
function split(chunk) {
  const keys = []; let rest = chunk;
  while (rest) {
    // eslint-disable-next-line no-control-regex
    const seq = bad('arrow_is_escape') ? null : /^\u001b(?:\[[0-9;?]*[ -/]*[@-~]|O[A-Z])/.exec(rest);
    if (seq) { keys.push(seq[0]); rest = rest.slice(seq[0].length); continue; }
    const one = [...segments.segment(rest)][0].segment; keys.push(one); rest = rest.slice(one.length);
  }
  return keys;
}
function key(raw) {
  const k = KEYS[raw] ?? raw;
  if (k === 'ctrl-c') { if (!bad('deaf')) leave(130); return; }
  if (mode === 'add') {
    if (bad('letters_are_commands') && k === 'q') leave(0);
    if (k === 'esc') { mode = 'list'; field = ''; } else if (k === 'enter') { if (field.trim()) { if (!bad('forgets')) { items.push(field.trim()); at = items.length - 1; } note = bad('forgets') ? '' : 'Saved.'; } mode = 'list'; field = ''; if (bad('forgets')) { at = 0; top = 0; } } else if (k === 'back') field = bad('byte_backspace') ? Buffer.from(field, 'utf8').subarray(0, -1).toString('utf8') : [...segments.segment(field)].slice(0, -1).map((x) => x.segment).join('');
    else if (!raw.startsWith('\u001b') && raw >= ' ') field += raw;
    return;
  }
  note = '';
  if (k === 'q') { if (bad('quit_dead')) return; leave(bad('quit_status') ? 1 : 0); }
  if (state !== 'ready') return;
  if (mode !== 'list') { if (k === 'esc') mode = 'list'; return; }
  if (k === 'j' || k === 'down') at = bad('runs_off') ? at + 1 : Math.min(Math.max(items.length - 1, 0), at + 1);
  if (k === 'k' || k === 'up') at = Math.max(0, at - 1);
  if (k === 'enter' && items.length) mode = 'detail';
  if (k === ' ' && items.length && !bad('toggle_dead')) { if (marked.has(at)) marked.delete(at); else marked.add(at); }
  if (k === 'n') mode = 'add';
  if (k === '?') mode = 'help';
}
process.stdin.on('data', (chunk) => { for (const k of bad('no_paste') ? [chunk.length > 6 ? chunk[0] : chunk] : split(chunk)) key(k); draw(); });
draw();
if (base && !asked) {
  asked = true;
  const wait = AbortSignal.timeout(4000);
  if (!bad('failure_hidden')) state = 'Loading...';
  draw();
  fetch(`${base}/jobs`, { signal: wait }).then(async (r) => { if (!r.ok) throw new Error(String(r.status)); const all = await r.json(); if (!Array.isArray(all)) throw new Error('not a list'); items = [...items, ...all]; state = 'ready'; }).catch(() => { if (bad('stuck')) return; if (bad('failure_hidden')) items = []; else state = 'The jobs could not be loaded. Check the server and start again.'; }).finally(draw);
}
