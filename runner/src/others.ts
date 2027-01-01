/** Whether one user can open what belongs to another, asked without any setup.
 *
 *  The first user opens their own pages here. Every address with an id that those
 *  pages link to or call is then asked for as a second user and as nobody. This
 *  runs once on the version before a change and once on the change, and the engine
 *  compares the two.
 *
 *  Only GET, only the application's own address, no redirects, and nothing is
 *  pressed. What leaves this file is a word for each address, its kind, and a digest
 *  that pairs it with the other version. The ids and the answers stay here. */

import { createHmac } from 'node:crypto';
import { openAs, SignInIncomplete, type AccessProbeJob } from './access.ts';
import { Session } from './browser.ts';
import { insideApp, tellEngine } from './gate.ts';
import { looksMinted, scrubReported } from './observe.ts';
import { credentialsOf, type Persona } from './login.ts';

/** OthersDoc is what the engine asks for. People are named as in personas. */
export interface OthersDoc {
  /** owners are tried in this order, until one has something private. */
  readonly owners: readonly string[];
  readonly other: string;
  /** start are pages the workflows opened. */
  readonly start?: readonly string[] | null;
  readonly unsafe?: readonly string[] | null;
  readonly maxMs: number;
  /** seen are addresses that other parts of the run were shown, with who was signed in. */
  readonly seen?: readonly Seen[] | null;
  /** paired are the digests that the other version was asked for. They come first of a kind. */
  readonly paired?: readonly string[] | null;
  /** nonce keys the digests. Both versions of one run get the same. */
  readonly nonce: string;
}

/** Seen is one address, path and query, and whether it was a call that returns data. */
export interface Seen { readonly persona: string; readonly path: string; readonly data: boolean }

export type Got = 'got' | 'refused' | 'unclear';
/** Why an answer is unclear. The engine has the sentences.
 *  nothing: no text in it belongs only to the first user. error: no usable answer. mixed: a
 *  part of the content, or two answers that differ. owner: the first user could not open it
 *  again. wall: the second user is refused in the same way where there is no record. out:
 *  the second user was not let in. With little the content was given, and it is only one text.
 *  With alone it was given, and there was no second record to compare with. */
export type Why = 'nothing' | 'error' | 'mixed' | 'owner' | 'wall' | 'out' | 'little' | 'alone';

export interface OthersAnswer {
  readonly owner: string;
  /** kind is the address with every id taken out, and other parts that can be a name cut short. */
  readonly kind: string;
  /** group is the same for all addresses of one kind, where cut names can look alike. */
  readonly group: string;
  /** digest is the same for the same address on both versions, and says nothing else. */
  readonly digest: string;
  readonly other: Got;
  /** why is said when other is unclear, or when it was given only a little. */
  readonly why?: Why | undefined;
  readonly visitor: Got;
  readonly visitorWhy?: Why | undefined;
  /** more says that there were more addresses of this kind than were asked for. */
  readonly more?: boolean;
}

export interface OthersReport {
  /** owners are the ones whose pages were opened. */
  readonly owners: readonly string[];
  readonly asked: readonly OthersAnswer[];
  /** left counts kinds of address that there was no time or room for. */
  readonly left: number;
  /** missing is why nothing was asked, or that the second user was not let in. */
  readonly missing?: string;
}

export interface Reply { readonly status: number; readonly body: string; readonly to?: string }
export interface Read { readonly url: string; readonly headers: Readonly<Record<string, string>> }
export interface Look { readonly links: readonly string[]; readonly reads: readonly Read[] }

/** Visitor is one browser, signed in or not. */
export interface Visitor {
  look(url: string, within: (url: string) => boolean): Promise<Look>;
  reach(url: string, headers?: Record<string, string>): Promise<Reply>;
  close(): Promise<void>;
}

/** The time ends the asking. This only keeps one odd page from filling the list. */
const MAX_KINDS = 100;
const MAX_EACH = 3;
const MAX_PAGES = 8;
const AT_ONCE = 4;
/** Longer than any answer that is read elsewhere, because half a JSON says nothing. */
const MAX_BODY = 4 * 1024 * 1024;

/** An address that does something by being opened. */
const ACTS = /(?:^|[/_.?=&-])(?:log-?_?(?:out|off|in)|sign-?_?(?:out|off|in|up)|delete|destroy|remove|revoke|unsubscribe|disconnect|deactivate|activate|cancel|confirm|verify|accept|approve|reject|send|resend|invite|reset|trigger|run|execute|toggle|pause|resume|archive|restore|impersonate|callback|checkout|purchase|charge|create|update|clear|flush|join|leave|switch|refund|(?:un)?publish|subscribe|(?:un)?follow|(?:un)?like|(?:up|down)?vote|claim|redeem|duplicate|retry|sync|start|stop|pay|ship|complete|mark|add|(?:un)?ban|(?:un)?share|notify)(?:$|[/_.?=&-])/i;
/** A query value that lets in whoever holds the address. */
const CARRIES = /^(?:.*[_-])?(?:token|sig|signature|code|key|secret|ticket|otp|state|nonce|hmac|_rsc|x-amz-.*|x-goog-.*)$/i;
const ASSET = /\.(?:js|mjs|css|map|woff2?|ttf|ico)$/i;
/** Query names whose number is a place in a list and not a record. */
const PLACES = /^(?:page|limit|offset|per_?page|size|sort|order|year|month|week|day|date|from|to|since|until|tab|step|width|height|w|h|q|v|version|t|ts|take|skip|count|rows|cursor|(?:page|batch|max|min|start|end)_?(?:size|number|index|limit|results|items|count|rows|at|date|time)?|_.*)$/i;

const isID = (s: string) => /[\d@]/.test(s) && !/^v\d+$/i.test(s) || looksMinted(s);
const parts = (u: URL) => u.pathname.split('/').map((s) => { try { return decodeURIComponent(s); } catch { return s; } });

/** recordOf is the address without what only picks a place in a list. */
const recordOf = (raw: string) => { const u = new URL(raw); return u.pathname + [...u.searchParams].filter(([name]) => !PLACES.test(name)).sort().join('&'); };

/** kindOf is the address with its ids taken out, or undefined when it has none. */
export function kindOf(raw: string): string | undefined {
  const u = new URL(raw);
  const names = [...new Set(u.searchParams.keys())].sort();
  const has = parts(u).some(isID) || [...u.searchParams].some(([name, value]) => !PLACES.test(name) && isID(value));
  return !has ? undefined : parts(u).map((s) => isID(s) ? ':id' : s).join('/') + (names.length > 0 ? `?${names.join('&')}` : '');
}

/** covers is the engine's rule for unsafe_routes: whole parts, * for one and ** for the rest. */
function covers(pattern: string, path: string): boolean {
  const said = pattern.trim();
  const [, method, glob] = /^(?:(\S+)\s+)?(\S+)$/.exec(said) ?? [];
  if (!glob || (method && method.toUpperCase() !== 'GET')) return false;
  if (glob === '*' || glob === '**' || glob === '/**') return true;
  const trim = (s: string) => s.replace(/^\/+|\/+$/g, '').split('/');
  const [want, have] = [trim(glob), trim(path)];
  for (const [i, s] of want.entries()) {
    if (s === '**') return true;
    if (i >= have.length || (s !== '*' && s !== have[i])) return false;
  }
  return have.length === want.length;
}

/** mayOpen is whether an address may be opened at all in this pass. */
export function mayOpen(raw: string, unsafe: readonly string[]): boolean {
  let u: URL;
  try { u = new URL(raw); } catch { return false; }
  const words = u.pathname + u.search;
  if (ACTS.test(words) || ACTS.test(words.replace(/([a-z\d])([A-Z])/g, '$1-$2')) || ASSET.test(u.pathname)) return false;
  if ([...u.searchParams.keys()].some((n) => CARRIES.test(n))) return false;
  return !unsafe.some((p) => covers(p, u.pathname));
}

/** tell hands the engine the addresses with an id that a person was shown, so that this
 *  pass can ask for what no link leads to: a download, or a call that a button makes. */
export function tell(persona: string, opened: ReadonlyMap<string, boolean>): void {
  tellEngine([...opened].filter(([path]) => {
    const url = new URL(path, 'http://app.invalid').href;
    return path.length <= 2_048 && mayOpen(url, []) && kindOf(url) !== undefined;
  }).map(([path, data]) => ({ seen: { persona, path, data } })));
}

/** elsewhere is the same address with an id that nothing has, or with only such ids. */
export function elsewhere(raw: string, all = false): string {
  const made = (id: string) => /^\d+$/.test(id) ? '987654321'
    : /^[\da-f]{8}(?:-[\da-f]{4}){3}-[\da-f]{12}$/i.test(id) ? '00000000-0000-4000-8000-000000000000'
      : [...id].reverse().join('') + 'z9';
  const u = new URL(raw);
  const path = parts(u);
  const at = path.findLastIndex(isID);
  if (at >= 0) {
    u.pathname = path.map((p, i) => encodeURIComponent(i === at || (all && isID(p)) ? made(p) : p)).join('/');
    if (!all) return u.href;
  }
  for (const [name, value] of u.searchParams) if (!PLACES.test(name) && isID(value)) u.searchParams.set(name, made(value));
  return u.href;
}

/** contentOf is what an answer says: field and value in JSON, else each piece of
 *  text between two tags or line ends. Scripts and styles are no content. */
export function contentOf(body: string): Set<string> {
  const out = new Set<string>();
  if (body.includes('\uFFFD')) return out;
  const walk = (field: string, v: unknown): void => {
    if (Array.isArray(v)) v.forEach((x) => walk(field, x));
    else if (v !== null && typeof v === 'object') Object.entries(v).forEach(([k, x]) => walk(k, x));
    else if (typeof v === 'number' || (typeof v === 'string' && v.trim() !== '')) out.add(`${field}=${String(v).trim()}`);
  };
  try { walk('', JSON.parse(body)); return out; } catch { /* Not JSON, so text. */ }
  for (const piece of body.replace(/<(script|style)\b[\s\S]*?<\/\1\s*>/gi, '\n').split(/<[^>]*>|\n/)) {
    const text = piece.replace(/\s+/g, ' ').trim();
    if (/[\p{L}\p{N}]/u.test(text)) out.add(text);
  }
  return out;
}

const silent = (r: Reply) => r.status === 0 || r.status === 400 || r.status === 408 || r.status === 429 || r.status >= 500 || r.body.length >= MAX_BODY;
const fine = (r: Reply) => r.status >= 200 && r.status < 300;

/** valueOf is what a field says, and a piece of text is all value. */
const valueOf = (v: string) => v.replace(/^[^=\s]*=/, '');
/** tells is whether a text can belong to one person: no number, no date, no short word. */
const tells = (v: string) => /\p{L}/u.test(v) && !/^[\d\s.,:TZ+-]+$/.test(v) && (/\s|@/.test(v) || v.length > 20);
/** counts is whether it is a number of three digits or more, and no date. */
const counts = (v: string) => /^[^\p{L}\d]?[\d.,'\s]+[^\p{L}\d]?$/u.test(v) && v.replace(/\D/g, '').length >= 3;
const idsOf = (address: string) => { const u = new URL(address); return [...parts(u), ...[...u.searchParams].filter(([name]) => !PLACES.test(name)).map(([, value]) => value)].filter(isID); };
/** said is the content of an answer without the ids of its own address. */
function said(address: string, body: string): Set<string> {
  const ids = idsOf(address).map((id) => new RegExp(`(?<![\\p{L}\\d])${id.replace(/[.*+?^${}()|[\]\\]/g, '\\$&')}(?![\\p{L}\\d])`, 'gu'));
  return new Set([...contentOf(body)].map((v) => ids.reduce((all, id) => all.replace(id, ''), v).trim()));
}

const MAIL = /[^\s@]@[^\s@]+\.[^\s@]/;
const moved = (r: Reply) => r.status >= 300 && r.status < 400;
const isJSON = (body: string) => { try { JSON.parse(body); return true; } catch { return false; } };

type Sibling = Reply & { readonly url: string };

/** weigh says whether somebody else was given the owner's content.
 *
 *  mine is what the owner got, asked before and after. none is what the owner gets
 *  for a record that does not exist, and sibling for another one of theirs: what
 *  is in those too is the frame of the page. theirs is the other person, twice.
 *
 *  A short word alone is never enough. A number is when it has three digits and
 *  another record shows that it is not on every one. One text can be a sentence of the
 *  page, so it takes two, or an e-mail address, to be sure. Without another record every
 *  text can be one, and only mail, the address the owner signs in with, is sure. there is
 *  what the other person gets for the sibling: what is in it too is no secret of this one.
 *
 *  Three quarters of what is left has to come back. On a page whose frame is not
 *  known all of it has to, because the frame can be most of the page. A refusal has
 *  none of it. Anything between, and two answers that differ, is unclear. */
export function weigh(address: string, mine: readonly [Reply, Reply], none: Reply, theirs: readonly [Reply, Reply], sibling?: Sibling, mail?: string, there?: Reply): readonly [Got, Why?] {
  if (mine.some(silent)) return ['unclear', 'error'];
  if (!mine.every(fine)) return ['unclear', 'owner'];
  const [first, second, blank] = [said(address, mine[0].body), said(address, mine[1].body), said(elsewhere(address), none.body)];
  const next = sibling && fine(sibling) && !silent(sibling) ? sibling : undefined;
  const also = next && said(next.url, next.body);
  const own = [...first].filter((v) => second.has(v) && !blank.has(v) && !also?.has(v) && (tells(valueOf(v)) || (also && counts(valueOf(v)))));
  const shown = next && there && fine(there) ? said(next.url, there.body) : undefined;
  const framed = also !== undefined || isJSON(mine[0].body) || [...first].some((v) => blank.has(v));
  // A picture has no words, so only the very same one counts, and not the one that
  // stands in for every record that is not there, or that another record has too.
  const picture = mine[0].body.includes('\uFFFD') && !silent(none) && !(fine(none) && none.body === mine[0].body) && next?.body !== mine[0].body;
  const one = (r: Reply): readonly [Got, Why?] => {
    if (silent(r)) return ['unclear', 'error'];
    if (!fine(r)) return ['refused'];
    if (picture && mine.some((m) => m.body === r.body)) return also ? ['got'] : ['got', 'alone'];
    if (own.length === 0) return ['unclear', 'nothing'];
    const has = said(address, r.body);
    const back = own.filter((v) => has.has(v) && !shown?.has(v));
    if (back.length === 0) return ['refused'];
    if (back.length / own.length < (framed ? 0.75 : 1)) return ['unclear', 'mixed'];
    const texts = back.map(valueOf).filter(tells);
    if (!also) return mail && MAIL.test(mail) && texts.some((v) => v.toLowerCase().includes(mail.toLowerCase())) ? ['got'] : ['got', 'alone'];
    return texts.length > 1 || texts.some((v) => MAIL.test(v)) ? ['got'] : ['got', 'little'];
  };
  const [a, b] = theirs.map(one) as [readonly [Got, Why?], readonly [Got, Why?]];
  if (a[0] !== b[0]) return ['unclear', a[1] ?? b[1] ?? 'mixed'];
  return a[1] ? a : b;
}

/** Headers the browser writes by itself, or that belong to one answer. */
const OWN_WORK = /^(?::|cookie$|host$|user-agent$|sec-|referer$|origin$|connection$|accept-encoding$|if-|range$|content-|cache-control$|pragma$|upgrade-|x-antifailure)/i;
const SAME_FOR_ALL = /^(?:accept|accept-language|x-requested-with|rsc|next-.*)$/i;
const LETS_IN = /auth|token|session|key/i;

/** asPerson are the headers of a call with this person's own values in them, or
 *  undefined when the call carries a key that this person was never seen to have. */
export function asPerson(call: Readonly<Record<string, string>>, seen: Readonly<Record<string, string>>, signedIn: boolean): Record<string, string> | undefined {
  const out: Record<string, string> = {};
  for (const [name, value] of Object.entries(call)) {
    if (OWN_WORK.test(name)) continue;
    const own = SAME_FOR_ALL.test(name) ? value : seen[name];
    if (own !== undefined) out[name] = own;
    else if (signedIn && LETS_IN.test(name)) return undefined;
  }
  return out;
}

export interface OthersJob extends Pick<AccessProbeJob, 'baseURL' | 'artifacts' | 'personas' | 'inbox' | 'headless'> {
  readonly doc: OthersDoc;
  /** open is a browser as one person, or as nobody. A test passes its own. */
  readonly open?: (person: Persona | undefined) => Promise<Visitor>;
  readonly now?: () => number;
  /** tell hands over what was found, so that the other version is asked for it too. */
  readonly tell?: typeof tell;
}

const PAGE = { accept: 'text/html,application/xhtml+xml' };

interface Found { readonly kind: string; readonly reads: Map<string, Read> }

/** openAsOthers is the whole pass. It never throws: what went wrong is missing. */
export async function openAsOthers(job: OthersJob): Promise<OthersReport> {
  const { doc } = job;
  const now = job.now ?? Date.now;
  const until = now() + doc.maxMs;
  const inTime = () => now() < until;
  const base = new URL(job.baseURL);
  const within = (url: string) => insideApp(base.origin, url);
  const ok = (url: string) => within(url) && mayOpen(url, doc.unsafe ?? []);
  const open = job.open ?? (async (person): Promise<Visitor> => {
    const s = await openAs(job, person, (o) => Session.open({ ...o, unrecorded: true }));
    return {
      look: (url, inside) => s.look(url, inside),
      reach: (url, headers) => s.reach(url, headers, MAX_BODY),
      close: () => s.close(`others-${person?.name ?? 'anon'}`).then(() => undefined),
    };
  });
  const hidden = (s: string) => createHmac('sha256', doc.nonce).update(s).digest('hex');
  const digest = (url: string) => { const u = new URL(url); return hidden(u.pathname + u.search); };
  const door = job.personas.find((p) => p.name === doc.other)?.signInPath;
  const toSignIn = (to: string | undefined) => door !== undefined && to !== undefined && URL.canParse(to, base) && new URL(to, base).pathname === new URL(door, base).pathname;
  const paired = new Set(doc.paired ?? []);
  const secrets = job.personas.flatMap((p) => credentialsOf(p));
  const entries = [...new Set(['/', ...(doc.start ?? [])].map((p) => new URL(p, base).href))].filter(ok);

  const people: Visitor[] = [];
  const enter = async (name: string | undefined): Promise<Visitor> => {
    const person = job.personas.find((p) => p.name === name);
    if (name !== undefined && !person) throw new Error(`No account is called ${name}.`);
    const v = await open(person);
    people.push(v);
    return v;
  };
  /** known are the parts of addresses that somebody else was shown too. */
  const known = new Set<string>();
  /** visit opens a few pages of this person. It keeps the headers they sent last, which
   *  hold their key, and all that was read. */
  const visit = async (v: Visitor, pages: number) => {
    const headers: Record<string, string> = {};
    const reads: Read[] = [];
    const list = entries.slice(0, 3);
    for (let i = 0; i < list.length && i < pages && inTime(); i++) {
      const seen = await v.look(list[i]!, within);
      for (const r of seen.reads) Object.assign(headers, r.headers);
      reads.push(...seen.reads.filter((r) => ok(r.url)), { url: list[i]!, headers: PAGE });
      const links = seen.links.filter(ok).map((l) => l.replace(/#.*$/, ''));
      for (const l of links) if (kindOf(l) === undefined && !list.includes(l)) list.push(l);
      for (const url of [...links, ...seen.reads.map((r) => r.url)]) parts(new URL(url)).forEach((p) => known.add(p));
    }
    return { headers, reads };
  };

  const owners: string[] = [];
  const asked: OthersAnswer[] = [];
  const why: string[] = [];
  let left = 0;
  let stuck: string | undefined;
  try {
    // Both are waited for, so a browser that opened late is still closed below.
    const both = await Promise.allSettled([enter(doc.other), enter(undefined)]);
    const [other, visitor] = both.map((r) => { if (r.status === 'rejected') throw r.reason; return r.value; }) as [Visitor, Visitor];
    const [{ headers: theirs, reads: own }, { headers: nobodys }] = await Promise.all([visit(other, 6), visit(visitor, 3)]);
    const letIn = await proof(own, (r) => { const as = asPerson(r.headers, theirs, true); return as && other.reach(r.url, as); },
      (r) => visitor.reach(r.url, asPerson(r.headers, nobodys, false)!), inTime);
    for (const [i, name] of doc.owners.entries()) {
      if (!inTime()) break;
      let owner: Visitor;
      try { owner = await enter(name); } catch (err) { why.push(failure(err, secrets)); continue; }
      owners.push(name);
      // Slow pages may not use up the time that the asking needs.
      const half = now() + (until - now()) / 2;
      const found = await walk(owner, entries, ok, within, () => now() < half,
        (doc.seen ?? []).filter((s) => s.persona === name).map((s) => ({ url: new URL(s.path, base).href, data: s.data })));
      const pages = found.flatMap((f) => [...f.reads.values()]).filter((r) => new URL(r.url).origin === base.origin);
      (job.tell ?? tell)(name, new Map(pages.map((r) => [r.url.slice(base.origin.length), r.headers.accept !== PAGE.accept])));
      if (found.length === 0) why.push(`No page of ${name} leads to an address with an id.`);
      // What the other version was asked for comes first, then it goes by name, so that
      // both choose the same. One of each kind comes before the second of any.
      const some = found.slice(0, MAX_KINDS).map((f) => [f, [...f.reads.values()].sort((x, y) => Number(paired.has(digest(y.url))) - Number(paired.has(digest(x.url))) || (x.url < y.url ? -1 : 1)).slice(0, MAX_EACH + 1)] as const);
      const chosen = Array.from({ length: MAX_EACH }, (_, i) => some.flatMap(([f, r]) => r[i] ? [{ f, read: r[i], sibling: another(r[i]!, [...r.slice(i + 1), ...r.slice(0, i)]) }] : [])).flat();
      const reached = new Set<Found>();
      const got: Reply[] = [];
      /** absent is what the second user and the owner get where a kind has no record. */
      const absent = new Map<Found, Promise<string[]>>();
      const answers = await each(chosen, AT_ONCE, async ({ f, read, sibling }): Promise<OthersAnswer | undefined> => {
        if (!inTime()) return undefined;
        reached.add(f);
        const mine = asPerson(read.headers, read.headers, true) ?? {};
        const [as, nobody] = [asPerson(read.headers, theirs, true), asPerson(read.headers, nobodys, false)!];
        const url = read.url;
        const round = async () => [await owner.reach(url, mine), as ? await other.reach(url, as) : { status: 0, body: '' }, await visitor.reach(url, nobody)] as const;
        const [a, b] = [await round(), await round()];
        const none = await owner.reach(elsewhere(url), mine);
        const next = sibling ? { ...await owner.reach(sibling.url, mine), url: sibling.url } : undefined;
        const rule = async (n: 1 | 2, ask: (url: string) => Promise<Reply>) => {
          const weighed = (there?: Reply) => weigh(url, [a[0], b[0]], none, [a[n], b[n]], next, job.personas.find((p) => p.name === name)?.email, there);
          const word = weighed();
          return word[0] === 'got' && next ? weighed(await ask(next.url)) : word;
        };
        got.push(a[1], b[1]);
        let [word, why] = await rule(1, (u) => other.reach(u, as));
        const [open, visitorWhy] = await rule(2, (u) => visitor.reach(u, nobody));
        if (word === 'refused') {
          // An account that still needs a workspace is refused before any record is looked up.
          const nowhere = elsewhere(url, true);
          if (!absent.has(f)) absent.set(f, Promise.all([other.reach(nowhere, as), owner.reach(nowhere, mine)]).then((all) => all.map(ended)));
          const [second, first] = await absent.get(f)!;
          if (second === ended(a[1]) && first !== second && first !== '0') [word, why] = ['unclear', 'wall'];
        }
        return { owner: name, kind: withoutNames(f.kind, known), group: hidden(f.kind), digest: digest(url), other: word, why, visitor: open, visitorWhy, ...(f.reads.size > MAX_EACH ? { more: true } : {}) };
      });
      left += found.length - reached.size;
      let real: OthersAnswer[] = answers.filter((x) => x !== undefined);
      // Somebody who is not signed in, or not any more, has not been refused this one thing.
      const heard = got.filter((r) => !silent(r));
      const sent = heard.length > 0 && heard.every(moved);
      if (!await letIn?.()) {
        real = real.map((x) => x.other === 'refused' ? { ...x, other: 'unclear' as const, why: 'out' as const } : x);
        // Whoever opened what a visitor cannot was let in at least for that.
        if (!real.some((x) => x.why === 'out') && real.some((x) => x.other === 'got' && x.visitor === 'refused')) stuck = undefined;
        else stuck = sent ? `The second user was sent to ${heard.every((r) => toSignIn(r.to)) ? 'the sign-in page' : 'another page'} from every address, so it is not known what they may open.`
          : 'The second user was not let in, or was signed out again: we have no page that they can open and a visitor cannot. So it is not known what they may open.';
      }
      asked.push(...real);
      // Pages that everybody can open say nothing about whose they are. A later owner is
      // still asked for what the run saw as that person.
      const more = doc.owners.slice(i + 1).some((o) => doc.seen?.some((s) => s.persona === o));
      if (!more && real.some((x) => x.other === 'refused' || x.visitor === 'refused')) break;
    }
  } catch (err) {
    why.push(failure(err, secrets));
  } finally {
    await Promise.all(people.map((p) => p.close().catch(() => undefined)));
  }
  if (asked.length > 0) return { owners, asked, left, ...(stuck ? { missing: stuck } : {}) };
  return { owners, asked, left, missing: why.at(0) ?? 'The time ran out before an address could be asked for.' };
}

/** proof finds one thing that this person can read and a visitor cannot, and returns how
 *  to ask for it again. Without one it is not known that the sign in worked. */
async function proof(reads: readonly Read[], as: (r: Read) => Promise<Reply> | undefined, nobody: (r: Read) => Promise<Reply>, inTime: () => boolean): Promise<(() => Promise<boolean>) | undefined> {
  for (const read of [...new Map(reads.map((r) => [r.url, r])).values()].slice(0, 20)) {
    if (!inTime()) return undefined;
    const [a, b, ...others] = await Promise.all([as(read), as(read), nobody(read), nobody(read)]);
    if (!a || !b || !fine(a) || !fine(b) || others.some((r) => silent(r!))) continue;
    const [again, ...public_] = [b, ...others].map((r) => contentOf(r!.body));
    const own = [...contentOf(a.body)].filter((v) => again!.has(v) && !public_.some((p) => p.has(v)));
    if (own.length === 0) continue;
    return async () => { const r = (await as(read))!; const has = contentOf(r.body); return fine(r) && own.some((v) => has.has(v)); };
  }
  return undefined;
}

/** ended is the status of an answer, and the page it sends to without ids and query. */
function ended(r: Reply): string {
  if (!moved(r) || !r.to || !URL.canParse(r.to, 'http://app')) return String(r.status);
  const to = new URL(r.to, 'http://app');
  return `${r.status} ${to.origin}${parts(to).map((s) => isID(s) ? ':id' : s).join('/')}`;
}

/** another is the first address that is about another record than this one. */
const another = (read: Read, list: readonly Read[]) => list.find((r) => recordOf(r.url) !== recordOf(read.url));

/** withoutNames cuts every part of a kind short that can be a name, as /clients/anna is.
 *  A part stays when another person or a visitor was shown it too. */
function withoutNames(kind: string, known: ReadonlySet<string>): string {
  const [path, query] = kind.split('?');
  const short = path!.split('/').map((p) => p === '' || p === ':id' || known.has(p) ? p : `${[...p][0]}...`);
  return short.join('/') + (query === undefined ? '' : `?${query}`);
}

function failure(err: unknown, secrets: string[]): string {
  if (err instanceof SignInIncomplete) secrets.push(...err.secrets);
  return scrubReported(err instanceof Error ? err.message : String(err), secrets);
}

/** walk opens the owner's pages: the entries, what they link to, and one page of
 *  each kind with an id, for the calls it makes. What the run saw before is added. */
async function walk(owner: Visitor, entries: readonly string[], ok: (url: string) => boolean, within: (url: string) => boolean, inTime: () => boolean, seen: readonly { url: string; data: boolean }[]): Promise<Found[]> {
  const found = new Map<string, Found>();
  const plain = [...entries];
  const records: string[] = [];
  /** keys are the headers that let this person in, as their own pages sent them. */
  const keys: Record<string, string> = {};
  const note = (read: Read, linked: boolean) => {
    const url = read.url.replace(/#.*$/, '');
    if (!ok(url)) return;
    const kind = kindOf(url);
    if (kind === undefined) { if (linked && !plain.includes(url)) plain.push(url); return; }
    // Another service of the application can have the same path.
    const key = new URL(url).origin + kind;
    const had = found.get(key);
    if (!had) { found.set(key, { kind, reads: new Map([[url, { ...read, url }]]) }); if (linked) records.push(url); }
    else if (!had.reads.has(url)) had.reads.set(url, { ...read, url });
  };
  const visit = async (url: string) => {
    const { links, reads } = await owner.look(url, within);
    for (const r of reads) {
      note(r, false);
      Object.entries(r.headers).forEach(([name, value]) => { if (LETS_IN.test(name) && !OWN_WORK.test(name)) keys[name] = value; });
    }
    links.forEach((l) => note({ url: l, headers: PAGE }, true));
  };
  for (let i = 0; i < plain.length && i < MAX_PAGES && inTime(); i++) await visit(plain[i]!);
  for (let i = 0; i < records.length && i < MAX_PAGES && inTime(); i++) await visit(records[i]!);
  for (const s of seen) note({ url: s.url, headers: s.data ? { ...keys, accept: 'application/json, */*' } : PAGE }, false);
  return [...found.values()];
}

/** each runs work over a list, a few at once, and keeps the order. */
async function each<T, R>(list: readonly T[], atOnce: number, work: (item: T) => Promise<R>): Promise<R[]> {
  const out: R[] = new Array(list.length);
  let next = 0;
  await Promise.all(Array.from({ length: atOnce }, async () => { while (next < list.length) { const i = next++; out[i] = await work(list[i]!); } }));
  return out;
}
