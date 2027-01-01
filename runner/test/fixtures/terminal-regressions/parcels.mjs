// A program with commands and options. Healthy as it stands. The test turns on
// one fault at a time by naming it in FAULTS, and nothing else differs.
import { existsSync, mkdirSync, readFileSync, renameSync, writeFileSync } from 'node:fs';
import { homedir } from 'node:os';
import { join } from 'node:path';

const FAULTS = new Set([process.env.TEST_FAULT]);
const bad = (name) => FAULTS.has(name);
const dir = join(homedir(), '.parcels'); const file = join(dir, 'parcels.json');
const HELP = `parcels 2.1.0: keep track of parcels

Usage: parcels <command> [options]

Commands:
  add <text>       note a parcel
  list             show every parcel
  search <words>   show the parcels that match
  done <id>        mark a parcel as arrived
  remove <id>      take a parcel off the list
  remote           show the parcels the server knows${bad('ghost_command') ? '\n  stats            count the parcels' : ''}

Options:
  -n, --limit <n>    show at most this many
  --format <kind>    one of: text, json, csv
  -r, --reverse      newest first
  --token <token>    the token for the server${bad('ghost_option') ? '\n  --since <date>     only parcels after a day' : ''}
  -V, --version      show the version
  -h, --help         show this
`;
class Usage extends Error {}
const fail = (text) => { if (bad('error_on_stdout')) console.log(`error: ${text}`); else console.error(`error: ${text}`); process.exit(bad('zero_on_error') ? 0 : 1); };
process.stdout.on('error', (e) => { if (e.code === 'EPIPE') process.exit(0); throw e; });
function load() {
  if (!existsSync(file)) return [];
  const text = readFileSync(file, 'utf8');
  if (bad('damaged_trace')) return JSON.parse(text);
  try { return JSON.parse(text); } catch { if (bad('damaged_hidden')) return []; return fail(`${file} is damaged and was left as it is`); }
}
function save(all) {
  try { mkdirSync(dir, { recursive: true }); writeFileSync(`${file}.new`, JSON.stringify(all)); renameSync(`${file}.new`, file); } catch (e) { if (!bad('save_hidden')) fail(`could not save: ${e.code}`); }
}
function parse(argv) {
  const o = { format: 'text', words: [] };
  for (let i = 0; i < argv.length; i++) {
    const a = argv[i]; const [name, inline] = a.startsWith('--') && a.includes('=') ? [a.slice(0, a.indexOf('=')), a.slice(a.indexOf('=') + 1)] : [a, undefined];
    const value = () => { const v = inline ?? argv[++i]; if (v === undefined) throw new Usage(`${name} needs a value`); return v; };
    if (name === '--limit' || (name === '-n' && !bad('short_alias'))) { const v = value(); o.limit = Number(v); if (!bad('number_unchecked') && !/^\d+$/.test(v)) throw new Usage(`--limit needs a whole number, not ${v}`); }
    else if (name === '--format' && inline !== undefined && bad('equals_ignored')) { /* The fault. */ }
    else if (name === '--format') { o.format = value(); const kinds = bad('ghost_choice') ? ['text', 'json'] : ['text', 'json', 'csv']; if (!kinds.includes(o.format)) throw new Usage(`unsupported format ${o.format}`); }
    else if (name === '-r' || name === '--reverse') o.reverse = true;
    else if (name === '--token') o.token = value();
    else if (name === '-V' || name === '--version') o.version = true;
    else if (name === '-h' || name === '--help') o.help = true;
    else if (a.startsWith('-') && a.length > 1 && !/\s/.test(a)) { if (!bad('typo')) throw new Usage(`unknown option ${name}`); }
    else o.words.push(a);
  }
  return o;
}
const paint = (t) => ((process.stdout.isTTY && (!process.env.NO_COLOR || bad('no_color'))) || bad('piped_colour') ? `\u001b[32m${t}\u001b[0m` : t);
const quoted = (t) => (/[",\n]/.test(t) ? `"${t.replaceAll('"', '""')}"` : t);
function show(all, o) {
  let rows = [...all]; if (bad('text_order')) rows.sort((a, b) => (String(a.id) < String(b.id) ? -1 : 1)); if (o.reverse && !bad('reverse_ignored')) rows.reverse();
  if (o.limit !== undefined && !bad('limit_ignored')) rows = rows.slice(0, o.limit);
  if (o.format === 'json') { if (bad('json_broken')) console.log(`${rows.length} parcels`); console.log(JSON.stringify(rows)); return; }
  if (o.format === 'csv') { console.log('id,text,arrived'); for (const p of rows) console.log(`${p.id},${quoted(p.text)},${p.done}`); return; }
  if (rows.length === 0) { console.log('No parcels yet.'); return; }
  const width = process.stdout.isTTY && bad('cut') ? process.stdout.columns - 12 : Infinity;
  for (const p of rows) console.log(`${paint(String(p.id).padStart(3))}  ${p.done ? '[x]' : '[ ]'} ${p.text.slice(0, width)}`);
  console.log(`${rows.length + (bad('count_off') ? 1 : 0)} ${rows.length === 1 && !bad('plural') ? 'parcel' : 'items'}`);
}
async function remote(o) {
  const base = process.env.AF_BASE_URL; if (!base && !bad('no_address')) return fail('AF_BASE_URL is not set');
  const wait = new AbortController(); const timer = bad('no_timeout') || bad('hang_deaf') ? undefined : setTimeout(() => wait.abort(), 5000);
  let r;
  if (bad('hang_deaf')) process.on('SIGINT', () => undefined);
  const where = new URL('/parcels', base);
  try { r = await fetch(where, { signal: wait.signal, headers: o.token ? { authorization: `Bearer ${o.token}` } : {} }); } catch { if (bad('offline_quiet')) process.exit(1); return fail('the server could not be reached'); } finally { clearTimeout(timer); }
  if (!r.ok) { if (bad('server_error_hidden')) { console.log('No parcels yet.'); return; } return fail(`the server answered ${r.status}`); }
  let all; if (bad('html_trace')) all = await r.json(); else try { all = await r.json(); if (!Array.isArray(all)) throw new Error('not a list'); } catch { return fail('the server sent something that is not a list of parcels'); }
  for (const p of all) console.log(`${p.id}  ${p.text}`);
}
async function main() {
  const o = parse(process.argv.slice(2)); const [command, ...words] = o.words;
  if (o.token && bad('token_shown')) console.log(`token ${o.token}`);
  if (o.version) { console.log(bad('old_version') ? 'parcels 2.0.0' : 'parcels 2.1.0'); return; }
  if (o.help) { console.log(HELP); process.exit(bad('help_status') ? 1 : 0); }
  if (!command) { console.error(HELP); process.exit(2); }
  const text = words.join(' ');
  if (command === 'add') {
    if (!text.trim() && !bad('add_nothing')) return fail('add needs a text');
    if (text.length > 2000 && bad('long_trace')) throw new RangeError('text too long');
    const all = load(); const kept = bad('mangles') ? Buffer.from(text, 'utf8').toString('latin1') : bad('drops_comma') ? text.split(',')[0] : words.length ? text : undefined;
    const p = { id: all.length + 1, text: kept, done: false }; if (!bad('forgets')) save([...all, p]);
    console.log(`Added ${bad('add_nothing') ? words[0] : p.text} as number ${p.id}.`); return;
  }
  if (command === 'list') return show(load(), o);
  if (command === 'search') { if (!text) return fail('search needs some words'); if (bad('search_pattern') && /^[(*]$/.test(text)) throw new SyntaxError(`Invalid regular expression: /${text}/`); return show(load().filter((p) => p.text.includes(text)), o); }
  if (command === 'done') { const all = load(); const p = bad('off_by_one') ? all.at(Number(words[0]) - 1) : all.find((x) => String(x.id) === words[0]); if (!p) { if (bad('done_nothing')) { console.log(`Marked ${words[0]}.`); return; } return fail(`there is no parcel ${words[0] ?? ''}`); } p.done = true; save(all); console.log(`Parcel ${p.id} has arrived.`); return; }
  if (command === 'remove') { save(load().filter((x) => String(x.id) !== words[0])); console.log('Taken off.'); return; }
  if (command === 'remote') return remote(o);
  if (bad('unknown_command_ok')) return;
  return fail(`unknown command ${command}`);
}
main().catch((e) => { if (e instanceof Usage) return fail(e.message); throw e; });
