// Where an inspection begins, and whether there is an interface to inspect at all.
//
// An application that answers with data has none, and judging its JSON as a page would
// invent defects. Its first address often says so badly: a framework answers "/" with a
// bare page that says not found, and that page is the framework's and not anybody's
// interface. So when the first address is missing and leads nowhere, the addresses the
// project's own workflows start from are asked instead, and then the pages its code lists.
//
// A home page that a change has broken looks the same from outside. It is told apart by
// what the project says: a workflow that starts there, or a page there in the code.
import { SIGNS_OUT } from '../names.ts';
import { reduceURL } from '../observe.ts';
import { NotOpened } from './limit.ts';
import { UI_KINDS, type OpenedPage, type UIObservation } from './types.ts';

/** Answer is what one address said. */
export interface Answer { readonly url: string; readonly status: number; readonly type: string; readonly leads: boolean }

export interface Beginning {
  /** starts are the pages to begin at. When there is none, an observation, skipped or
   *  blocked says why, because nothing at all would read as a clean interface. */
  readonly starts: readonly string[];
  readonly observations: readonly UIObservation[];
  readonly missing: readonly string[];
  /** skipped says why there is no interface to inspect. */
  readonly skipped?: string;
  /** absent is the status of a first address that is missing without the project saying
   *  that a page belongs there. Whether a change took one away is not known here. */
  readonly absent?: number;
  /** blocked says why nobody can tell whether there is one. */
  readonly blocked?: string;
}

const page = (a: Answer) => a.type === 'text/html' || a.type === 'application/xhtml+xml';
/** Refused, or gone. A server error is the application failing, and is inspected as that. */
const refused = (a: Answer) => a.status >= 400 && a.status < 500;
const gone = (a: Answer) => a.status === 404 || a.status === 410;
/** A page whose address holds a value, such as /customers/[id], can be opened by nobody who
 *  does not know one. Next.js leaves out a value written [[...so]]. */
const plain = (url: string) => url.replace(/\/\[\[[^/]*\]\]$/, '') || '/';
const valued = (url: string) => /[[{<*]|\/:/.test(url);
const list = (all: readonly string[]) => (all.length < 2 ? all.join('') : `${all.slice(0, -1).join(', ')} and ${all.at(-1)}`);

/** begin decides where to start. ask opens an address, workflows are the addresses the
 *  project's workflows start from, and home says that the code has a page at the first
 *  address, or had one before the change. listed are the pages found in the code. One that
 *  signs out by being opened is not asked: it would end the session everything here uses. */
export async function begin(ask: (url: string) => Promise<Answer>, starts: readonly string[], workflows: readonly string[], home: boolean, listed: readonly string[] = []): Promise<Beginning> {
  const nothing = { observations: [], missing: [] };
  const first = await ask(starts[0]!);
  const at = (url: string) => reduceURL(url, []);
  const unseen = (a: Answer) => `${at(a.url)} answers ${a.status} with ${a.type}, so the page expected there could not be inspected.`;
  const same = (a: string, b: string) => new URL(a).href === new URL(b).href;
  if (!refused(first)) {
    // An error in plain text is what a broken site answers too, so it is not an answer with data.
    if (!page(first) && first.status >= 500) return { ...nothing, starts: [], blocked: `${at(first.url)} answers ${first.status}, so nobody can tell whether there is an interface.` };
    if (home && !page(first)) return { ...nothing, starts: [], blocked: unseen(first) };
    return page(first) ? { ...nothing, starts } : { ...nothing, starts: [], skipped: `${at(first.url)} answers with ${first.type} rather than a page, so there is no interface to inspect.` };
  }
  const begins = workflows.some((w) => same(w, first.url));
  const others = [...new Set(workflows)].filter((w) => !same(w, first.url));
  const observations: UIObservation[] = gone(first) && (begins || home) ? [{
    kind: 'dead_link', severity: UI_KINDS.dead_link, url: first.url, confidence: 'high',
    detail: `${at(first.url)} answers ${first.status}. ${begins ? 'A workflow of this project starts there.' : 'The code has a page there, or had one before this change.'}`,
    fix: 'Serve the page at this address again, or start the workflow somewhere else.', measured: { status: first.status },
  }] : [];
  // A page that says no and still leads on is a page people use.
  if (page(first) && first.leads) return { starts, observations, missing: [] };

  const pages: string[] = []; const data: Answer[] = []; const silent: string[] = [];
  // An address that was never asked, because no tab opened for it, has not failed to answer.
  const mute = (url: string, e: unknown) => (e instanceof NotOpened ? `${at(url)} was not asked, because ${e.message}` : `${at(url)} did not answer`);
  const ends = (url: string) => `${at(url)} signs out by being opened`;
  for (const url of others) {
    if (SIGNS_OUT.test(url)) { silent.push(ends(url)); continue; }
    const a = await ask(url).catch((e: unknown) => mute(url, e));
    if (typeof a === 'string') silent.push(a);
    // An error is not an answer with data. It says nothing about what is there otherwise.
    else if (refused(a) || (a.status >= 500 && !page(a))) silent.push(`${at(url)} answers ${a.status}`);
    else if (page(a)) pages.push(url);
    else data.push(a);
  }
  // No workflow leads to a page, and one that the code lists is as good a beginning. The
  // rest of them are found from there, or named as pages no walk reached.
  const shut = listed.map(plain).filter(valued); const unlike: string[] = [];
  for (const url of new Set(listed.map(plain).filter((u) => !valued(u) && !same(u, first.url) && !others.includes(u)))) {
    if (pages.length > 0) break;
    if (SIGNS_OUT.test(url)) { unlike.push(ends(url)); continue; }
    const a = await ask(url).catch((e: unknown) => mute(url, e));
    if (typeof a !== 'string' && page(a) && !refused(a)) pages.push(url);
    else unlike.push(typeof a === 'string' ? a : `${at(url)} answers ${a.status}${page(a) ? '' : ` with ${a.type}`}`);
  }
  const missing = pages.length > 0 ? [...silent.map((s) => `Did not look at a page a workflow starts from: ${s}.`), ...unlike.map((s) => `Did not look at a page found in the code: ${s}.`)] : [];
  const absent = gone(first) && observations.length === 0 ? { absent: first.status } : {};
  if (pages.length > 0) return { starts: pages, observations, missing, ...absent };
  // The address itself is the only thing left to look at, and its error is reported.
  if (page(first) && (observations.length > 0 || begins || home)) return { starts, observations, missing };
  if (observations.length > 0) return { starts: [], observations, missing };
  if (begins || home) return { ...nothing, starts: [], blocked: unseen(first) };
  const here = `${at(first.url)} answers ${first.status} and leads nowhere`;
  const no = [...silent, ...unlike];
  if (no.length > 5) no.splice(4, no.length, `${no.length - 4} more addresses are no better`);
  if (no.length > 0) return { ...nothing, starts: [], blocked: `${here}, and ${list(no)}, so nobody can tell whether there is an interface.` };
  if (shut.length > 0) return { ...nothing, starts: [], blocked: `${here}, and a page found in the code needs a value in its address: ${shut[0]!.replace(/^https?:\/\/[^/]+/, '')}. Add a workflow whose start_path is a page.` };
  // Data at the first address, and no page in the code or in a workflow.
  if (others.length === 0 && !page(first) && (gone(first) || first.type.endsWith('json'))) return { ...nothing, ...absent, starts: [], skipped: `${at(first.url)} answers ${first.status} with ${first.type}, and no page was found in the code or in a workflow, so there is no interface to inspect.` };
  if (others.length === 0) return { ...nothing, starts: [], blocked: `${here}, and no workflow names another address to start from. Add a workflow whose start_path is a page.` };
  return { ...nothing, ...absent, starts: [], skipped: `${here}, and ${list(data.map((a) => `${at(a.url)} answers with ${a.type}`))} rather than a page, so there is no interface to inspect.` };
}

/** leadsOn is run in the page: is there anything on it to follow, press or fill in. */
const leadsOn = () => [...document.querySelectorAll('a[href], button, input:not([type=hidden]), select, textarea, summary, [role=button], [role=link], [onclick]')]
  .some((e) => !(e instanceof HTMLAnchorElement) || e.href.split('#')[0] !== location.href.split('#')[0]);

/** answerOf opens an address and reads what it says. A page that is refused gets a moment
 *  to draw itself, because some hosts serve the whole application with that status. */
export async function answerOf(p: OpenedPage, url: string, patience = 5_000): Promise<Answer> {
  const r = await p.pw.goto(url, { waitUntil: 'domcontentloaded', timeout: 30_000 });
  const status = r?.status() ?? 200;
  const type = await p.pw.evaluate(() => document.contentType);
  const leads = status < 400 || await p.pw.waitForFunction(leadsOn, undefined, { timeout: patience }).then(() => true, () => false);
  return { url, status, type, leads };
}
