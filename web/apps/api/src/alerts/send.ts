// Sending one message to one address a customer typed.
//
// Three rules, and address.ts says why the first exists.
//
// ONE LOOKUP. The name is resolved here, every answer has to be public, and the
// connection is opened to the answers that were checked. If one of them is
// private the whole name is refused, because which one a connection takes is not
// something this code decides.
//
// NO REDIRECT IS FOLLOWED. A redirect is an address the receiver chose after the
// customer's was checked. A receiver that moved says so in its answer, and the
// person who set it up enters the new address.
//
// NOTHING THE RECEIVER SAYS IS KEPT. A failure is recorded as a status code or in
// this file's own words. An answer can repeat the address, which is a
// credential, and showing it in the console would turn this into a way to read
// pages from inside the network.

import { createHmac, randomBytes } from 'node:crypto'
import { Resolver } from 'node:dns/promises'
import { request } from 'node:https'
import { isIP, type LookupFunction } from 'node:net'
import { hostOf, isPublicAddress } from './address.ts'

export class SendFailed extends Error {}

/** One sentence for a name that is nowhere and for one that is on the inside.
 *  Two would let anybody ask this server which names its own network has. */
const notReachable = (host: string): SendFailed =>
  new SendFailed(`${host} has no public address, or could not be found. Nothing was sent.`)

export interface Outgoing {
  url: URL
  body: string
  headers?: Record<string, string>
  /** Ends the attempt early, when the server stops. */
  signal?: AbortSignal
}

export type Sender = (message: Outgoing) => Promise<void>

export interface SenderOptions {
  timeoutMs?: number
  /** Replaced by tests only, which have no public receiver to send to. The
   *  server never sets any of these three. */
  resolve?: (host: string) => Promise<string[]>
  allowed?: (address: string) => boolean
  ca?: string
}

/** Asks the name server itself. The ordinary lookup of Node runs in the few threads
 *  that the whole process shares, so four names that nobody answers for would stop
 *  every other lookup of this server, the one for GitHub included. */
async function resolveAll(host: string): Promise<string[]> {
  const resolver = new Resolver({ timeout: 2_000, tries: 2 })
  const answers = await Promise.allSettled([resolver.resolve4(host), resolver.resolve6(host)])
  return answers.flatMap((a) => (a.status === 'fulfilled' ? a.value : []))
}

export function createSender(options: SenderOptions = {}): Sender {
  const resolve = options.resolve ?? resolveAll
  const allowed = options.allowed ?? isPublicAddress
  const timeoutMs = options.timeoutMs ?? 10_000

  return async ({ url, body, headers, signal }) => {
    if (url.protocol !== 'https:') throw new SendFailed('The address does not start with https://.')
    const limit = AbortSignal.timeout(timeoutMs)
    const deadline = signal ? AbortSignal.any([limit, signal]) : limit
    const host = hostOf(url)
    const addresses = isIP(host) !== 0 ? [host] : await within(deadline, resolve(host)).catch((err) => {
      if (err instanceof SendFailed) throw err
      throw notReachable(host)
    })
    if (addresses.length === 0 || !addresses.every(allowed)) throw notReachable(host)

    // Node asks this instead of the name server, so the connection can only go
    // where the check looked.
    const pinned: LookupFunction = (_host, opts, callback) => {
      const all = addresses.map((address) => ({ address, family: isIP(address) }))
      if (opts.all) callback(null, all)
      else callback(null, all[0]!.address, all[0]!.family)
    }

    const status = await new Promise<number>((done, fail) => {
      const req = request(url, {
        method: 'POST',
        lookup: pinned,
        // A connection of its own. One kept open by an earlier message was
        // checked for that message and not for this one.
        agent: false,
        signal: deadline,
        ...(options.ca ? { ca: options.ca } : {}),
        headers: {
          'content-type': 'application/json',
          'user-agent': 'Antifailure',
          ...headers,
          'content-length': Buffer.byteLength(body),
        },
      }, (res) => {
        const code = res.statusCode ?? 0
        // The answer is not read. Destroying it also stops a receiver that never
        // ends one.
        res.destroy()
        done(code)
      })
      req.on('error', (err: NodeJS.ErrnoException) => {
        fail(new SendFailed(deadline.aborted
          ? `${host} did not answer in ${Math.round(timeoutMs / 1000)} seconds.`
          : `The connection to ${host} failed${err.code ? ` (${err.code})` : ''}.`))
      })
      req.end(body)
    })

    if (status >= 300 && status < 400) {
      throw new SendFailed(`${host} answered with a redirect (${status}). Enter the address it redirects to.`)
    }
    if (status < 200 || status >= 300) throw new SendFailed(`${host} answered ${status}.`)
  }
}

async function within<T>(signal: AbortSignal, work: Promise<T>): Promise<T> {
  let stop = (): void => {}
  try {
    return await Promise.race([
      work,
      new Promise<never>((_, reject) => {
        stop = () => reject(new SendFailed('The name could not be looked up in time.'))
        signal.addEventListener('abort', stop, { once: true })
      }),
    ])
  } finally {
    signal.removeEventListener('abort', stop)
  }
}

// ---------------------------------------------------------------------------
// The signature of a plain webhook
// ---------------------------------------------------------------------------

export function newSigningSecret(): string {
  return `whsec_${randomBytes(32).toString('base64url')}`
}

/** `t=<seconds>,v1=<hex>`, where the hex is HMAC-SHA256 of `<seconds>.<body>`.
 *  The time is inside the signature, so a receiver can refuse an old copy. */
export function signatureOf(secret: string, body: string, at: Date): string {
  const t = Math.floor(at.getTime() / 1000)
  return `t=${t},v1=${createHmac('sha256', secret).update(`${t}.${body}`).digest('hex')}`
}
