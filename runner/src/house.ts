// Which addresses are the application's. In a file of its own because the browser,
// the exploration and the interface inspection all ask, and they load each other.

/** sameHouse is whether an address belongs to the application: its own host on
 *  any port, a name under that host, or this machine when that is where the
 *  application is. A neighbour under the same domain is not, because beside a
 *  preview the neighbour is usually production. */
export function sameHouse(base: string): (u: URL) => boolean {
  const own = new URL(base).hostname; const here = (h: string) => /^(?:localhost|127(?:\.\d+){3}|\[::1\])$/.test(h) || h.endsWith('.localhost');
  return (u) => !/^(?:https?|wss?):$/.test(u.protocol) || u.hostname === own || u.hostname.endsWith(`.${own}`) || (here(own) && here(u.hostname));
}
