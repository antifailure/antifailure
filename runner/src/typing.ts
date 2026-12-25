// Where a test user's name, password or code may be typed.
//
// One rule for everything that types one: the sign in, a workflow, the inspection. It
// starts from no. The application's own addresses are yes, and so is a host that the
// manifest's egress rules allow by name, because a hosted sign in page is a real place
// to sign in. Another port of this machine, a name under the application's host and a
// site that is merely reachable are not.

/** One egress rule as it bears on typing. The engine writes the pattern, over
 *  host:port, so that what a star means is decided in one place. */
export interface TypingRule {
  readonly host: string;
  readonly allow: boolean;
}

let own: readonly string[] = [];
let rules: readonly { readonly host: RegExp; readonly allow: boolean }[] = [];

/** useTypingRules sets the rules of this process, which does one job. Without them
 *  only the application's own address is left. */
export function useTypingRules(doc: { readonly own?: readonly string[]; readonly typing?: readonly TypingRule[] } | null | undefined): void {
  own = (doc?.own ?? []).map((a) => a.toLowerCase());
  rules = (doc?.typing ?? []).map((r) => ({ host: new RegExp(r.host), allow: r.allow }));
}

/** placeOf is an address as host:port, or nothing when it has none. */
function placeOf(address: string): string | undefined {
  let u: URL;
  try { u = new URL(address); } catch { return undefined; }
  if (u.protocol !== 'http:' && u.protocol !== 'https:') return undefined;
  return `${u.hostname}:${u.port || (u.protocol === 'https:' ? '443' : '80')}`;
}

const HERE = /^(?:localhost|127(?:\.\d+){3}|0\.0\.0\.0|\[::1?\]|.*\.localhost)$/;

/** refusesTyping says why nothing may be typed for this address, or answers undefined
 *  when it may. The address is the page's own, or the one its form is sent to: ask
 *  about both, right before typing, because a page can move or change its form. */
export function refusesTyping(address: string, baseURL: string): string | undefined {
  const place = placeOf(address);
  if (place === undefined) return 'It has no address of its own, so nobody can say where the text would go.';
  if (place === placeOf(baseURL) || own.includes(place)) return undefined;
  if (rules.find((r) => r.host.test(place))?.allow) return undefined;
  const host = new URL(address).hostname;
  if (HERE.test(host)) return `${place} on this machine is not the application, and no rule opens it.`;
  return `${host} is not the application. If your users sign in there, add - { host: ${host}, mode: allow } under egress.rules in antifailure.yaml.`;
}
