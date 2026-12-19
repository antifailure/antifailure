// The caller's address out of a forwarded header, in a shape an inet column takes.
//
// Not MIT. Covered by the Antifailure Enterprise License; see ee/LICENSE.md.
//
// `x-forwarded-for` is not an address. It is a comma separated list of them,
// oldest first, and every proxy a request passes through appends the peer it
// saw. A request that crossed a forward proxy which adds its own entry, and
// every request to an installation with a second proxy in front of its
// ingress, arrives as `10.1.2.3, 203.0.113.7`. The session table's `ip` column
// is `inet`, and Postgres refuses that list with 22P02, so handing the raw
// header to `issueSession` turned every such sign-in into a 500, after the
// assertion, the login state and the session being replaced had already been
// spent.
//
// The entry that can be believed is the one the innermost trusted proxy wrote,
// counted from the end of the list. Anything to the left of it is whatever the
// caller typed, and recording that in the audit trail of a recovery code being
// spent is recording a value an attacker chose.
//
// Which entry is the community server's rule, in
// web/apps/api/src/clientaddress.ts, which this package cannot import because
// the community package does not export it. Both have to select the same
// entry, or the rate limiter and the session row would disagree about who the
// caller is, so test/address.test.ts holds this file to that one over a table
// of headers. What counts as an address is decided by Node's parser here and
// not by the community file's shape check, which leaves the real parsing to
// Postgres: on these routes a value Postgres refuses costs somebody a recovery
// code.

import { isIP } from 'node:net'

/** One proxy, the ingress, which is what a deployment gets when it does not say. */
const DEFAULT_TRUSTED_PROXY_HOPS = 1

/**
 * The caller's address, or undefined when the header does not carry one.
 *
 * Undefined rather than the raw header, because a sign-in must not fail on a
 * value that only decorates the session row. A header with fewer entries than
 * trusted proxies was written entirely by those proxies, so its first entry is
 * the earliest observation there is.
 */
export function callerAddress(
  forwardedFor: string | undefined,
  trustedHops: number = DEFAULT_TRUSTED_PROXY_HOPS,
): string | undefined {
  const entries = (forwardedFor ?? '')
    .split(',')
    .map((entry) => entry.trim())
    .filter((entry) => entry !== '')
  if (entries.length === 0) return undefined

  const hops = Number.isInteger(trustedHops) && trustedHops >= 1 ? trustedHops : DEFAULT_TRUSTED_PROXY_HOPS
  const entry = entries[Math.max(0, entries.length - hops)]!

  // A bracketed IPv6 literal, with or without a port, which some proxies send.
  const unbracketed = /^\[(.+)\](?::\d+)?$/.exec(entry)?.[1] ?? entry
  // An IPv4 address with a port. IPv6 is left alone: it is full of colons, so
  // stripping at the last one would truncate an address.
  const address = /^(\d{1,3}(?:\.\d{1,3}){3}):\d+$/.exec(unbracketed)?.[1] ?? unbracketed

  // A zone identifier passes Node's parser and is a syntax error to Postgres,
  // so `fe80::1%eth0` is refused rather than stored.
  if (address.includes('%')) return undefined
  return isIP(address) === 0 ? undefined : address
}

/**
 * How many proxies the deployment says every request passes through, from the
 * environment the host was started with.
 *
 * AF_TRUSTED_PROXY_HOPS is the community server's variable and is documented
 * with it. It is read again here, rather than handed over, because the boot
 * context the enterprise entry point receives carries the environment and not
 * the number. The community boot path has already refused a malformed value
 * before any extension is registered, so this never has to: anything it
 * cannot read is one proxy, which is what `callerAddress` would fall back to
 * anyway.
 */
export function trustedProxyHopsFrom(env: NodeJS.ProcessEnv): number {
  const hops = Number((env.AF_TRUSTED_PROXY_HOPS ?? '').trim())
  return Number.isInteger(hops) && hops >= 1 ? hops : DEFAULT_TRUSTED_PROXY_HOPS
}
