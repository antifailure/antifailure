// What a program says it can do, read from what it shows a person: its help,
// and the key hints on its screens.

export interface Option { readonly names: readonly string[]; readonly value?: string; readonly optional: boolean; readonly choices: readonly string[]; readonly description: string }
export interface Command { readonly name: string; readonly args: string; readonly description: string }
export interface Help { readonly options: readonly Option[]; readonly commands: readonly Command[]; readonly usages: readonly string[] }

const SCRIPT = /^(?:node|nodejs|deno|bun|tsx|ts-node|python[\d.]*|pypy[\d.]*|ruby|perl|php|sh|bash|zsh|dash|java|dotnet|lua|Rscript)(?:\.exe)?$/i;
const RUNS_NEXT = /^(?:npx|bunx|uvx|pnpx)$/;
/** Flags of an interpreter that take a word of their own. */
const TAKES = new Set(['-r', '--require', '--import', '--loader', '--experimental-loader', '-I', '-W', '-X', '-cp', '-classpath', '--config', '--env-file']);

/** split parts the program from what it was asked to do, so the same program
 *  can be asked something else. */
export function split(command: string, args: readonly string[]): { readonly base: readonly string[]; readonly rest: readonly string[] } {
  const name = command.split(/[\\/]/).at(-1)!; const cut = (n: number) => ({ base: args.slice(0, n), rest: args.slice(n) });
  const next = (from: number) => { let i = from; while (i < args.length && args[i]!.startsWith('-')) { if (args[i] === '-m' || args[i] === '-jar') return i + 2; i += TAKES.has(args[i]!) ? 2 : 1; } return Math.min(i + 1, args.length); };
  if (RUNS_NEXT.test(name)) return cut(next(0));
  const runner = /^(?:go|cargo|npm|pnpm|yarn|uv|poetry|bundle|deno|bun|dotnet|mix|just|make)$/.test(name) && /^(?:run|exec)$/.test(args[0] ?? '');
  if (runner) {
    const dash = args.indexOf('--');
    if (dash > 0) return cut(dash + 1);
    return name === 'cargo' ? cut(args.length) : cut(next(1));
  }
  if (SCRIPT.test(name)) {
    // Code given on the command line is not a program that has a help.
    if (args.some((a, i) => (a === '-c' || a === '-e') && args.slice(0, i).every((b) => b.startsWith('-')))) return cut(args.length);
    return cut(next(0));
  }
  return cut(0);
}

const OPT = /^(\s{1,12}|)((?:-{1,2}[\w?][\w.-]*|--\[no-\][\w-]+)(?:(?:[ =]?(?:<[^>\n]+>|\[[^\]\n]+\]|\{[^}\n]+\}|[A-Z][A-Z0-9_|-]*(?![a-z])|(?:string|int|number|duration|strings|stringArray|uint|float|file|path)(?=\s{2,}|$)))?(?:\s*[,/|]\s*|\s+(?=--))(?:-{1,2}[\w?][\w.-]*))*)([ =]?(?:<[^>\n]+>|\[[^\]\n]+\]|\{[^}\n]+\}|[A-Z][A-Z0-9_|-]*(?![a-z])|(?:string|int|number|duration|strings|stringArray|uint|float|file|path)(?=\s{2,}|\s*$)))?(?:\s{2,}|\s*:\s+|\t+|\s*$|\s+[-\u2013\u2014]\s+)(.*)$/;
const SECTION = /^\s{0,2}([A-Z][\w ]*):?\s*$|^\s{0,2}([\w ]+):\s*$/;

/** parseHelp reads the layouts that help is written in. A name only mentioned in
 *  a sentence is not one the program documents. */
export function parseHelp(text: string, self = ''): Help {
  const options: Option[] = []; const commands = new Map<string, Command>(); const usages: string[] = [];
  let section = ''; let inUsage = false;
  const mine = self.split(/[\\/]/).at(-1)!.replace(/\.\w+$/, '');
  const add = (name: string, args: string, description: string) => { if (/^[a-z][\w:-]*$/.test(name) && !commands.has(name)) commands.set(name, { name, args: args.trim(), description: description.trim() }); };
  const all = text.split(/\r?\n/);
  for (const [i, line] of all.entries()) {
    const usage = /^\s*usage:?\s*(.*)$/i.exec(line);
    if (usage) { inUsage = true; section = 'usage'; if (usage[1]) usages.push(usage[1]); continue; }
    if (!line.trim()) { inUsage = false; continue; }
    const o = OPT.exec(line);
    if (o && !/^examples?$/i.test(section)) {
      const names = [...o[2]!.matchAll(/(?<![\w-])-{1,2}(?:\[no-\])?[\w?][\w.-]*/g)].map((m) => m[0]);
      const inner = /(?:[ =])(<[^>]+>|\[[^\]]+\]|\{[^}]+\}|[A-Z][A-Z0-9_|-]*)/.exec(o[2]!)?.[1];
      const raw = (o[3] ?? inner ?? '').trim().replace(/^=/, ''); let description = o[4]!.trim();
      if (!description && /^\s{6,}\S/.test(all[i + 1] ?? '')) description = all[i + 1]!.trim();
      const value = raw.replace(/^[[<{=]+|[\]>}]+$/g, '');
      const listed = /^\{/.test(raw) || /\|/.test(value) ? value.split(/[|,]/) : /(?:one of|choices:?|either|:)\s*\(?((?:[\w-]+(?:\s*[,|/]\s*(?:or )?|\s+or\s+)){1,}[\w-]+)/i.exec(description)?.[1]?.split(/\s*[,|/]\s*(?:or )?|\s+or\s+/) ?? [];
      const flag = listed.length === 2 && listed.every((c) => /^(?:true|false)$/.test(c.trim()));
      const wide = names.flatMap((n) => (n.startsWith('--[no-]') ? [`--${n.slice(7)}`] : [n]));
      options.push({ names: wide, ...(raw && !flag ? { value } : {}), optional: raw.startsWith('['), choices: raw && !flag ? listed.map((c) => c.trim()).filter(Boolean) : [], description });
      continue;
    }
    const s = SECTION.exec(line);
    if (s && !inUsage) { section = (s[1] ?? s[2]!).trim().toLowerCase(); continue; }
    if (inUsage) { usages.push(line.trim()); }
    const body = line.trim();
    // "notes add <text>   add a note": the program's own name and then a command.
    const own = mine && new RegExp(`^(?:\\$ )?${mine.replace(/[.*+?^${}()|[\]\\]/g, '\\$&')}\\s+([a-z][\\w:-]*)((?:\\s(?:<[^>]+>|\\[[^\\]]+\\]|[A-Z][A-Z_]*|\\.\\.\\.))*)(?:\\s{2,}(.*)|\\s*$)`).exec(body);
    if (own && !/^examples?$/.test(section)) { add(own[1]!, own[2]!, own[3] ?? ''); continue; }
    if (/command|action|verb/.test(section)) {
      const c = /^\s{1,8}([a-z][\w:-]*)(?:,\s*[a-z][\w-]*)*((?:\s(?:<[^>]+>|\[[^\]]+\]|[A-Z][A-Z_]*|\.\.\.))*)(?:\s{2,}|\t+|\s+[-:\u2013\u2014]\s+|\s*$)(.*)$/.exec(line);
      if (c) add(c[1]!, c[2]!, c[3]!);
    }
  }
  // argparse and hand written help name the commands in the usage: x {a,b} or x <a|b>.
  for (const u of usages) for (const m of u.matchAll(/(?:\{([a-z][\w-]*(?:,[a-z][\w-]*)+)\}|[<(]([a-z][\w-]*(?:\|[a-z][\w-]*)+)[>)])/g)) {
    if (/-{1,2}[\w-]+[ =]$/.test(u.slice(0, m.index))) continue;
    for (const n of (m[1] ?? m[2]!).split(/[,|]/)) add(n, '', '');
  }
  return { options: options.filter((o, i) => options.findIndex((p) => p.names.some((n) => o.names.includes(n))) === i), commands: [...commands.values()].filter((c) => c.name !== 'help'), usages };
}
/** examples are the command lines a help shows for a person to copy. */
export function examples(text: string, self: string): string[][] {
  const mine = self.split(/[\\/]/).at(-1)!.replace(/\.\w+$/, ''); const out: string[][] = []; let on = false;
  for (const line of text.split('\n')) {
    if (/^\s*(?:[Ee]xamples?|EXAMPLES?)\b/.test(line)) on = true;
    const m = on && new RegExp(`(?:^|\\s|\\$ |: )${mine.replace(/[.*+?^${}()|[\]\\]/g, '\\$&')}(?:\\.\\w+)? ([^#\\n]*?)(?:\\s{2,}.*)?$`).exec(line);
    // A line for a shell is not one for this program alone.
    if (m && !/[|<>&;$`*]/.test(m[1]!)) out.push([...m[1]!.trim().matchAll(/"([^"]*)"|'([^']*)'|(\S+)/g)].map((w) => w[1] ?? w[2] ?? w[3]!));
  }
  return out.filter((e) => e.length > 0).slice(0, 12);
}
export const looksLikeHelp = (text: string, h: Help) => /\busage\b/i.test(text) || h.options.length + h.commands.length >= 2;

/** required are the things a command cannot do without, from its usage. */
export function required(args: string): string[] {
  return [...args.replace(/\[[^\]]*\]/g, '').matchAll(/<([^>]+)>|\b([A-Z][A-Z_]{1,})\b/g)].map((m) => (m[1] ?? m[2]!).toLowerCase());
}

export interface Hint { readonly keys: readonly string[]; readonly label: string; readonly moves: boolean; readonly quits: boolean }
const VERB = ('quits?|exits?|leaves?|close[sd]?|backs?|cancels?|opens?|selects?|choose|picks?|move[sd]?|ups?|downs?|left|right|navigates?|scrolls?|search(?:es)?|finds?|filters?|helps?|new|adds?|creates?|edits?|renames?|toggles?|marks?|checks?|tick|done|sorts?|refresh(?:es)?|reloads?|next|prev(?:ious)?|saves?|views?|shows?|hides?|details?|switch(?:es)?|tabs?|expands?|collapses?|deletes?|removes?|clears?|copy|copies|pauses?|resumes?|starts?|stops?|submits?|sends?|confirms?|continues?|undo|redo|top|bottom|menu|page|pg|jumps?|go|all|order|archives?|publish(?:es)?|deploys?|increase|decrease|star|pin|complete[sd]?|cycles?|focus|enter|read|unread|reply|play|zoom|theme|settings|info|stats?|summary|log|total|month|day|today|week').split('|').map((v) => (/^[a-z]/.test(v) ? `[${v[0]!.toUpperCase()}${v[0]}]${v.slice(1)}` : v)).join('|');
const KEY = '(?:[Uu]p/[Dd]own|[Ll]eft/[Rr]ight|\\^[A-Za-z]|(?:[Cc]trl|CTRL|C)[-+ ][A-Za-z]|[Ee]nter|ENTER|[Rr]eturn|\u23ce|\u21b5|[Ee]sc(?:ape)?|ESC|[Tt]ab|TAB|[Ss]pace(?:bar)?|SPACE|[Bb]ackspace|[Dd]el(?:ete)?|[Pp]g ?(?:[Uu]p|[Dd]n)|[Hh]ome|[Ee]nd|F\\d{1,2}|[Aa]rrows?(?: keys)?|\u2191[/ ]?\u2193|\u2191|\u2193|\u2190[/ ]?\u2192|[\u2190\u2192]|[A-Za-z0-9?/+*:.,=<>-])';
const HINT = new RegExp(`(?<![\\w'\u2019-])(?:([\\[(<]?)(${KEY}(?:(?:\\s?[/,|]\\s?|\\s(?:and|or)\\s)${KEY})*)([\\])>]?))(?:\\s?[:=\u2192-]\\s?|\\s+(?:to |for )?)((?:${VERB})(?:\\s(?!\\s)[a-z][\\w'-]*){0,3})(?![\\w])`, 'g');
const NAMED: Record<string, string[]> = {
  enter: ['<enter>'], return: ['<enter>'], '\u23ce': ['<enter>'], '\u21b5': ['<enter>'], esc: ['<esc>'], escape: ['<esc>'], tab: ['<tab>'], space: ['<space>'], spacebar: ['<space>'], backspace: ['<backspace>'],
  del: ['<delete>'], delete: ['<delete>'], pgup: ['<pageup>'], pgdn: ['<pagedown>'], home: ['<home>'], end: ['<end>'], arrow: ['<down>', '<up>'], arrows: ['<down>', '<up>'], 'arrow keys': ['<down>', '<up>'],
  '\u2191': ['<up>'], '\u2193': ['<down>'], '\u2190': ['<left>'], '\u2192': ['<right>'],
};
const entry = (k: string): string[] => {
  const low = k.toLowerCase().trim(); if (Object.hasOwn(NAMED, low)) return NAMED[low]!;
  if (low === 'up/down') return ['<down>', '<up>'];
  if (low === 'left/right') return ['<right>', '<left>'];
  if (/^\u2191[/ ]?\u2193$/.test(low)) return ['<down>', '<up>'];
  if (/^\u2190[/ ]?\u2192$/.test(low)) return ['<right>', '<left>'];
  const c = /^(?:\^|(?:ctrl|c)[-+ ])([a-z])$/.exec(low); if (c) return [`<ctrl-${c[1]}>`];
  if (/^f\d{1,2}$/.test(low)) return [`<${low}>`];
  if (/^pg ?up$/.test(low)) return ['<pageup>'];
  if (/^pg ?dn$/.test(low)) return ['<pagedown>'];
  return k.length === 1 ? [k] : [];
};
/** keyHints are the keys a screen tells a person about. One hint alone, in the
 *  middle of a sentence, is prose: "a new day" does not say to press a. */
export function keyHints(screen: string): Hint[] {
  const out: Hint[] = [];
  for (const line of screen.split('\n')) {
    const row: Hint[] = []; let bracketed = false; let end = 0; let covered = 0;
    HINT.lastIndex = 0;
    for (let m = HINT.exec(line); m; m = HINT.exec(line)) {
      const [whole, open, keys, close] = m;
      // The next hint may begin inside the words taken for this one's label.
      const label = m[4]!.replace(new RegExp(`\\s(?:${KEY})$`), '').trim().toLowerCase();
      HINT.lastIndex = m.index + whole.length - (m[4]!.length - label.length);
      const names = /^(?:up\/down|left\/right)$/i.test(keys!) ? entry(keys!) : keys!.split(/\s?[/,|]\s?|\s(?:and|or)\s/).flatMap((k) => entry(k));
      const list = keys === '/' ? ['/'] : keys === ',' ? [','] : names;
      if (list.length === 0) continue;
      const named = list.some((k) => k.startsWith('<')); const marked = (!!open && !!close) || /[:=]/.test(whole.slice(open!.length + keys!.length + close!.length, open!.length + keys!.length + close!.length + 2));
      const pressed = /\b(?:press|type|hit|use)\s+$/i.test(line.slice(0, m.index));
      bracketed ||= named || marked || pressed; covered += whole.length; end = m.index + whole.length;
      row.push({ keys: list, label, moves: /^(?:moves?|ups?|downs?|navigates?|scrolls?|selects?|choose|left|right|next|prev(?:ious)?)\b/.test(label) && list.length > 1, quits: /^(?:quits?|exits?|leaves?)\b/.test(label) });
    }
    // (q)uit and [q]uit, the letter inside the word.
    for (const m of line.matchAll(/(?<!\w)[[(]([A-Za-z])[\])]([a-z]{2,})/g)) { const word = m[1]!.toLowerCase() + m[2]!; if (new RegExp(`^(?:${VERB})$`).test(word)) { row.push({ keys: [m[1]!], label: word, moves: false, quits: /^(?:quit|exit)/.test(word) }); bracketed = true; } }
    if (row.length >= 2 || (row.length === 1 && bracketed && (covered >= line.trim().length * 0.4 || end > 0 && row[0]!.quits))) out.push(...row);
  }
  return out.filter((h, i) => out.findIndex((o) => o.keys.join() === h.keys.join()) === i);
}
