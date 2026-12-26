// Operator sign-in, and the credential that is never in the source.
//
// Separate from auth/session.ts on purpose and at every level: a different
// table, a different cookie, a different hash. The product's sessions table is
// populated by GitHub OAuth, so if operator power were a flag on a product
// session then compromising somebody's GitHub account would be compromising the
// platform. Two credentials that fail independently is the whole point, and the
// way to guarantee it is for this file to never read `sessions` at all.
//
// PASSWORDS. scrypt from node:crypto, so no dependency is added for this.
// Per-row salt, and the comparison is timing-safe. A row with a NULL hash
// cannot be signed in against, because there is no password that hashes to
// NULL, and that is the state a newly created operator sits in until somebody
// provisions one. THERE IS NO DEFAULT CREDENTIAL ANYWHERE IN THIS FILE OR THIS
// SCHEMA. The root operator's first password arrives from the environment at
// deployment, once, and is written by the bootstrap command.
//
// WHY NOT OAUTH FOR OPERATORS TOO. It was the obvious answer and it is circular:
// the identity provider is a third party, and the account that recovers a
// broken integration with that provider must not depend on it.

import { createHash, createHmac, randomBytes, scrypt as scryptCb, timingSafeEqual } from 'node:crypto'
import { promisify } from 'node:util'
import { sql } from 'drizzle-orm'
import type { Pool } from '@antifailure/db'
import { appendAdminAudit } from '@antifailure/db'
import type { AdminRole } from './permissions.ts'
import { readCookie } from '../auth/session.ts'

const scrypt = promisify(scryptCb) as (
  password: string,
  salt: Buffer,
  keylen: number,
) => Promise<Buffer>

export const ADMIN_SESSION_COOKIE = 'af_admin_session'

/** How long an operator session lives at all, however active.
 *
 *  Twelve hours rather than the product's thirty days. An operator session
 *  reads every customer's data, so it is the one credential where the cost of
 *  signing in again is obviously smaller than the cost of a forgotten laptop. */
export const ADMIN_SESSION_LIFETIME_MS = 12 * 60 * 60 * 1000

/** scrypt parameters. N is the work factor and the only one worth tuning; the
 *  rest are the Node defaults. 2^15 is roughly 100ms on this hardware, which is
 *  the standard trade: slow enough to matter offline, fast enough that a person
 *  signing in does not notice. */
const SCRYPT_N = 32768
const SCRYPT_KEYLEN = 64
/** scrypt needs 128 * N * r bytes, with r defaulting to 8, which for this N is
 *  exactly Node's 32MB default ceiling. Exactly is not enough: OpenSSL counts
 *  its own overhead against the same budget and refuses with "memory limit
 *  exceeded" when the two are equal, which is a startup-shaped failure that
 *  only appears the first time anybody tries to sign in. Doubling it is the
 *  cheapest way to be certainly above the line rather than exactly on it. */
const SCRYPT_MAXMEM = 128 * SCRYPT_N * 8 * 2

export function hashAdminToken(token: string): Buffer {
  return createHash('sha256').update(token, 'utf8').digest()
}

export async function hashPassword(
  password: string,
): Promise<{ hash: Buffer; salt: Buffer }> {
  const salt = randomBytes(32)
  const hash = await scryptKey(password, salt)
  return { hash, salt }
}

async function scryptKey(password: string, salt: Buffer): Promise<Buffer> {
  // The cost parameter has to be passed through the options object, and
  // maxmem raised with it, or Node refuses N above its 32MB default.
  return new Promise((resolve, reject) => {
    scryptCb(
      password,
      salt,
      SCRYPT_KEYLEN,
      { N: SCRYPT_N, maxmem: SCRYPT_MAXMEM },
      (err, key) => (err ? reject(err) : resolve(key)),
    )
  })
}

/**
 * Whether the password matches, in constant time.
 *
 * A NULL stored hash returns false WITHOUT short-circuiting the work, because
 * returning immediately would make an unprovisioned account distinguishable
 * from a wrong password by timing alone, and that is a list of which operator
 * accounts are worth attacking.
 */
export async function passwordMatches(
  password: string,
  stored: { hash: Buffer | null; salt: Buffer | null },
): Promise<boolean> {
  const salt = stored.salt ?? randomBytes(32)
  const candidate = await scryptKey(password, salt)
  if (!stored.hash) return false
  if (stored.hash.length !== candidate.length) return false
  return timingSafeEqual(stored.hash, candidate)
}

/* ---------------------------------------------------------------------------
 * Cross-site request forgery on the operator surface
 *
 * WHY THE COOKIE IS NOT ENOUGH, even though it is stricter than the product's.
 * The operator cookie is `__Host-` prefixed and SameSite=Strict, which closes
 * ordinary cross-site forgery outright. It does NOT close the case auth/session
 * .ts already names for the product: SameSite is SITE scoped rather than ORIGIN
 * scoped, so a subdomain an attacker controls is INSIDE it. A takeover of any
 * host under the registrable domain can then issue same-site POSTs carrying the
 * operator's cookie.
 *
 * That reasoning was written for a tenant session. It applies with more force
 * here, because these are the highest value mutations in the product: an
 * operator route suspends a customer, changes what they pay, and moves money.
 *
 * WHY A TOKEN RATHER THAN AN ORIGIN CHECK. An `Origin` or `Sec-Fetch-Site`
 * check is cheaper and needs no state, and it was the other candidate. It is
 * rejected as the SOLE control for one reason: it fails OPEN when the header is
 * absent, and something between the browser and this process may strip it. A
 * token fails closed, because a request that does not carry it is refused
 * whatever any header says. The header check is worth adding as a second layer
 * and is not a substitute for the first.
 *
 * WHY IT IS DERIVED RATHER THAN STORED. HMAC(session token, "admin-csrf"), the
 * same construction the product uses and for the same three reasons: it is safe
 * to hand to the page because it is a one way function of the cookie rather
 * than the cookie; an attacker on another origin cannot read the cookie and so
 * cannot derive it; and nothing is stored, so nothing has to be kept in step
 * when a session is issued or ended.
 *
 * DELIBERATELY A DIFFERENT LABEL from the product's "csrf". Two tokens derived
 * from two different secrets can never collide, but if a future refactor ever
 * let one session token reach both derivations, the distinct label means the
 * tenant token is not also a valid operator token.
 * ------------------------------------------------------------------------ */

/** The header a mutating operator request must present it in. */
export const ADMIN_CSRF_HEADER = 'x-antifailure-admin-csrf'

/**
 * Whether a tRPC request path names an OPERATOR procedure, which is the only
 * kind the operator cookie authenticates.
 *
 * THE FAILURE THIS DECIDES. The operator CSRF check in server.ts used to run
 * whenever a request carried a live operator cookie, whatever procedure it
 * named. An operator who is also a customer, which is everybody on the team,
 * carries both cookies in one browser, so every customer mutation they made
 * from the console was refused 403 "needs the x-antifailure-admin-csrf header"
 * by a check that was never meant for it: the product session had already
 * been checked against the product token a few lines above. The first thing
 * it refused in production was Subscribe to team, on launch night.
 *
 * The operator cookie is the credential for exactly one namespace, `admin.*`
 * (routers/index.ts mounts adminRouter there and nothing else reads
 * ctx.admin), so the operator transport check applies to a request that names
 * a procedure in it and to nothing else. A batch is several procedures in one
 * path, comma separated; one operator procedure in the batch makes the whole
 * request an operator request, because the check refuses the request as a
 * unit.
 *
 * `admin.` with the dot, so `administrator.anything` is not caught by
 * accident, and the bare `admin` for a router-level call.
 */
/**
 * The other direction, and it was missing for a night after the first one
 * was fixed. A request that names a CUSTOMER procedure is checked against the
 * customer token and nothing else, whatever other cookies travel with it. The
 * operator portal sends only the operator token with an operator mutation,
 * and a browser that also holds the customer cookie, which is every operator
 * on the team, had that mutation refused for want of the customer token:
 * "Mark reviewed" on a job application answered 403 naming a header the
 * portal has no reason to send. Same shape as namesOperatorProcedure, seen
 * from the other cookie.
 *
 * A batch that mixes both namespaces is both kinds of request and both
 * checks apply to it, because each check refuses the request as a unit.
 */
export function namesCustomerProcedure(path: string): boolean {
  const procedures = proceduresNamed(path)
  if (procedures === null) return true
  return procedures.some(
    (procedure) => procedure !== '' && procedure !== 'admin' && !procedure.startsWith('admin.'),
  )
}

export function namesOperatorProcedure(path: string): boolean {
  const procedures = proceduresNamed(path)
  if (procedures === null) return true
  return procedures.some((procedure) => procedure === 'admin' || procedure.startsWith('admin.'))
}

/**
 * The procedures a tRPC request path names, read in the order the router
 * reads them, or null when the path cannot be read at all.
 *
 * DECODED FIRST AND SPLIT SECOND, and the order is the whole function. The
 * router decodes the entire path and only then splits a batch on its commas,
 * so `%2C` is a separator to the router. This used to split on the literal
 * comma and decode each piece afterwards, to which `%2C` is a character inside
 * one name. The two readings disagreed about every path that held one:
 *
 *   POST /trpc/anything%2Cadmin.flags.kill?batch=1
 *
 * was one procedure called "anything,admin.flags.kill" here, which is not
 * under `admin.`, and two procedures to the router, the second of which ran.
 * Measured with a live operator cookie and no token at all, the route answered
 * for itself instead of the gate answering 403. The mirror,
 * `admin.x%2Csubscriptions.checkout`, did the same to the customer check. A
 * gate that parses a request differently from the thing it guards is checking
 * a request nobody is going to run.
 *
 * Always split, although the router only splits a request that says
 * `batch=1`: this function is given the path and not the query, and a name
 * with a comma in it is no procedure in either reading, so the extra split can
 * only ever apply a check, never skip one.
 *
 * THE QUERY IS CUT OFF THE ENCODED PATH, before the decoding and not after
 * it. `%3F` is a question mark inside a name to the router, which was handed
 * the path with the query already removed. Decoded first, it would end the
 * path here, and `anything%3F%2Cadmin.flags.kill` would hide the procedure
 * after it exactly as the encoded comma did.
 *
 * NULL FOR A PATH THAT DOES NOT DECODE, and both callers answer true for it.
 * The router refuses such a request by itself, so nothing depends on the
 * answer today, but the answer that needs no such argument is the one that
 * applies the check. The decoding also used to throw, which turned a
 * malformed escape in the path of any mutation carrying a session cookie into
 * a 500 and a row in the failure store.
 */
function proceduresNamed(path: string): string[] | null {
  const encoded = path.replace(/^\/trpc\/?/, '').split('?')[0] ?? ''
  try {
    return decodeURIComponent(encoded).split(',')
  } catch {
    return null
  }
}

export function adminCsrfTokenFor(sessionToken: string): string {
  return createHmac('sha256', sessionToken).update('admin-csrf').digest('base64url')
}

/**
 * Whether the presented token matches, in constant time.
 *
 * Length first, because timingSafeEqual throws on a mismatch and the length of
 * a token is not a secret. Same shape as csrfMatches in auth/session.ts.
 */
export function adminCsrfMatches(
  sessionToken: string,
  presented: string | undefined | null,
): boolean {
  if (!presented) return false
  const expected = Buffer.from(adminCsrfTokenFor(sessionToken), 'utf8')
  const actual = Buffer.from(presented, 'utf8')
  if (expected.length !== actual.length) return false
  return timingSafeEqual(expected, actual)
}

/**
 * Whether the request looks same origin, as a SECOND layer.
 *
 * Never the only check, because it fails open: a request with neither header is
 * treated as acceptable, since something between the browser and this process
 * may strip them and refusing every such request would break the portal for
 * reasons nobody could diagnose. What it adds is that a request which DOES
 * declare a cross site origin is refused before its token is even looked at.
 *
 * WHY THIS COMPARES ORIGINS RATHER THAN STRINGS, which it used to.
 *
 * The second argument is `options.appBaseUrl`, and that is a BASE URL. A
 * browser's `Origin` header is an origin: scheme, host, port, no trailing
 * slash, no path, ever. The old `origin !== expectedOrigin` compared those two
 * different things as text, so it agreed only when the base URL happened to be
 * spelled exactly as an origin. Measured against a browser sending
 * `https://app.example.com`:
 *
 *   AF_APP_BASE_URL unset, so the server passes ''   -> refused
 *   "https://app.example.com/", the natural spelling -> refused
 *   "https://app.example.com/console", a sub path    -> refused
 *   "https://app.example.com", and only this one     -> allowed
 *
 * Three of those four are ordinary configurations and one of them is the
 * DEFAULT: antifailure.yaml deliberately leaves the variable unset, because the
 * address is allocated at run time. So on a stock deployment this refused every
 * operator mutation with "This operator request came from another site", which
 * is a sentence that sends whoever reads it looking for an attacker.
 *
 * Two other call sites in server.ts already normalise this value, one by
 * stripping trailing slashes and one by falling back to the request's own
 * origin. This one did neither, and it is the only one where getting it wrong
 * refuses rather than merely renders a wrong link.
 *
 * WHEN NOTHING IS CONFIGURED this returns true rather than refusing. An
 * unconfigured deployment gives this check nothing to judge against, and a
 * check that cannot judge must not refuse: the CSRF token is what fails closed,
 * and it is unaffected. That is the same reasoning as the missing headers case
 * above, and the test below states it out loud.
 */
export function looksSameOrigin(
  headers: { origin?: string | null; secFetchSite?: string | null },
  expectedOrigin: string,
): boolean {
  const site = headers.secFetchSite?.trim().toLowerCase()
  if (site && site !== 'same-origin' && site !== 'none') return false
  const declared = headers.origin?.trim()
  if (!declared) return true
  const expected = originOf(expectedOrigin)
  if (expected === null) return true
  // A declared origin that does not parse is refused rather than waved
  // through: it is not a browser, and the deployment did say what to expect.
  return originOf(declared) === expected
}

/** The scheme, host and port of a URL, or null when there is not one to read. */
function originOf(value: string | null | undefined): string | null {
  if (!value) return null
  try {
    return new URL(value).origin
  } catch {
    return null
  }
}

export class AdminSignInError extends Error {}

/**
 * The one message every failed sign-in gets.
 *
 * Never "no such operator" and never "wrong password". Distinguishing them
 * turns this endpoint into an oracle for which email addresses hold operator
 * accounts, which is the first thing worth knowing before attacking one.
 */
const REFUSED = 'That email and password do not match an operator account.'

/**
 * The longest address an operator account can hold, which is the number
 * operators.create in router.ts bounds one at, and bootstrap.ts too.
 */
const LONGEST_ADDRESS = 320

/**
 * Whether an address, trimmed and lowercased, could belong to an operator: no
 * longer than LONGEST_ADDRESS, and without a control, format or line separator
 * character, none of which an address operators.create accepts can hold.
 * Both ways of creating an operator check this, so sign-in may rely on it.
 */
export function couldBeOperatorAddress(email: string): boolean {
  return email.length <= LONGEST_ADDRESS && !/[\p{Cc}\p{Cf}\p{Zl}\p{Zp}]/u.test(email)
}

/**
 * What a failed attempt is recorded under when what was typed could not have
 * been an address. It holds no at sign, and both ways of creating an operator
 * demand one, so this can never be somebody's own.
 */
const NOT_AN_ADDRESS = 'not an address'

export interface AdminSignInResult {
  token: string
  /** What a mutating request must present, derived from the token the caller
   *  already holds rather than stored beside it. */
  csrfToken: string
  expiresAt: Date
  actor: { adminUserId: string; label: string; email: string; role: AdminRole }
}

/**
 * Signs an operator in, and records the attempt either way.
 *
 * A FAILED attempt is audited as well as a successful one, and it is the more
 * valuable of the two: repeated failures against one operator account is the
 * signal somebody is being targeted. The audit write for a failure happens on
 * the sign-in scope, which holds no session by definition, which is why the
 * INSERT policy on the chain admits that scope.
 */
export async function adminSignIn(
  pool: Pool,
  input: { email: string; password: string; ip?: string | null; userAgent?: string | null },
  now: Date,
): Promise<AdminSignInResult> {
  const typed = input.email.trim().toLowerCase()
  if (!typed || !input.password) throw new AdminSignInError(REFUSED)

  // THE ADDRESS IS BOUNDED BEFORE IT BECOMES THE ACTOR ON A ROW NOBODY CAN
  // DELETE. A failed attempt is recorded under the address it named, on the
  // route that needs no session, in the operator chain, which is append only
  // and hashed link to link. So only text that could be an operator's address
  // is recorded as one, and the lookup is never handed a character no text
  // column holds.
  //
  // Anything longer than an operator's address can be, or holding a control,
  // format or line separator character, names no operator. It is refused like
  // any unknown address, after the same password work, and recorded as what
  // it is with its length in place of its text.
  const nameable = couldBeOperatorAddress(typed)
  const email = nameable ? typed : NOT_AN_ADDRESS

  const rows = await pool.withAdminSignin(email, async (db) =>
    db.execute<{
      id: string
      email: string
      name: string
      role: AdminRole
      password_hash: Buffer | null
      password_salt: Buffer | null
      suspended_at: Date | string | null
    }>(sql`
      SELECT id, email, name, role, password_hash, password_salt, suspended_at
      FROM admin_users WHERE email = ${email}`),
  )

  const row = rows[0] ?? null
  // THE COMPARISON RUNS FOR EVERY ATTEMPT, before anything about the row
  // decides the answer, so an address with no operator account, a suspended
  // operator and a wrong password all cost the same scrypt, and the scrypt is
  // nearly all of what a refusal costs. Every refusal carries the same
  // sentence and takes the same work, so neither the words nor the time an
  // answer takes says whether an address holds an operator account that can
  // still sign in. passwordMatches already does the work for a NULL
  // hash for the same reason; this is the same rule one level up, for the row
  // that is not there at all and for the row that will be refused whatever the
  // password is.
  const passwordOk = await passwordMatches(input.password, {
    hash: row?.password_hash ?? null,
    salt: row?.password_salt ?? null,
  })
  const ok = row !== null && row.suspended_at === null && passwordOk

  if (!ok) {
    // Recorded before the refusal is thrown, on the scope that has no session.
    await pool.withAdminSignin(email, async (db) => {
      await appendAdminAudit(db, {
        adminUserId: row?.id ?? null,
        actorLabel: email,
        action: 'admin.signin_failed',
        targetType: 'admin_user',
        targetId: row?.id ?? null,
        origin: 'admin',
        ip: input.ip ?? null,
        severity: 'notice',
        detail: {
          reason:
            row === null
              ? 'no operator account'
              : row.suspended_at !== null
                ? 'account suspended'
                : 'wrong password',
          ...(nameable ? {} : { typedCharacters: typed.length }),
        },
        occurredAt: now,
      })
    })
    throw new AdminSignInError(REFUSED)
  }

  const token = randomBytes(32).toString('base64url')
  const tokenHash = hashAdminToken(token)
  const expiresAt = new Date(now.getTime() + ADMIN_SESSION_LIFETIME_MS)

  // The session row and its audit entry commit together. The INSERT comes
  // first because the chain's policy needs a live session to admit a
  // non-sign-in append, and because a session that exists without its record
  // is the failure this whole design is arranged against.
  await pool.withPlatformAdmin(tokenHash, async (db) => {
    await db.execute(sql`
      INSERT INTO admin_sessions (token_hash, admin_user_id, ip, user_agent,
                                  created_at, last_seen_at, expires_at)
      VALUES (${tokenHash}, ${row!.id}, ${input.ip ?? null}::inet, ${input.userAgent ?? null},
              ${now.toISOString()}, ${now.toISOString()}, ${expiresAt.toISOString()})`)
    await db.execute(sql`
      UPDATE admin_users SET last_signed_in_at = ${now.toISOString()},
                             updated_at = ${now.toISOString()}
      WHERE id = ${row!.id}::uuid`)
    await appendAdminAudit(db, {
      adminUserId: row!.id,
      actorLabel: `${row!.name} <${row!.email}>`,
      action: 'admin.signed_in',
      targetType: 'admin_user',
      targetId: row!.id,
      origin: 'admin',
      ip: input.ip ?? null,
      severity: 'notice',
      occurredAt: now,
    })
  })

  return {
    token,
    csrfToken: adminCsrfTokenFor(token),
    expiresAt,
    actor: { adminUserId: row!.id, label: row!.name, email: row!.email, role: row!.role },
  }
}

/**
 * Ends an operator session.
 *
 * Deleted rather than marked revoked, matching the product's own reasoning:
 * a revoked row that some later query forgets to filter is a working session,
 * and nothing in an ended operator session is worth keeping. The audit entry
 * is written first, while the session still exists to authorise the append.
 */
export async function adminSignOut(pool: Pool, token: string, now: Date): Promise<void> {
  const hash = hashAdminToken(token)
  await pool.withPlatformAdmin(hash, async (db) => {
    const rows = await db.execute<{ admin_user_id: string; label: string }>(sql`
      SELECT s.admin_user_id, u.name AS label
      FROM admin_sessions s JOIN admin_users u ON u.id = s.admin_user_id
      WHERE s.token_hash = ${hash}`)
    const row = rows[0]
    if (!row) return
    await appendAdminAudit(db, {
      adminUserId: row.admin_user_id,
      actorLabel: row.label,
      action: 'admin.signed_out',
      targetType: 'admin_session',
      origin: 'admin',
      severity: 'info',
      occurredAt: now,
    })
    await db.execute(sql`DELETE FROM admin_sessions WHERE token_hash = ${hash}`)
  })
}

/** The cookie an operator session travels in.
 *
 *  __Host- prefix, which browsers enforce: it requires Secure, requires Path=/,
 *  and FORBIDS a Domain attribute, so a subdomain takeover cannot plant this
 *  cookie the way it can plant an ordinary one. SameSite=Strict rather than the
 *  product's Lax, because there is no cross-site flow that needs to arrive at
 *  the operator portal already signed in. */
export function adminSessionCookie(token: string, expiresAt: Date, secure: boolean): string {
  const name = secure ? `__Host-${ADMIN_SESSION_COOKIE}` : ADMIN_SESSION_COOKIE
  const parts = [
    `${name}=${token}`,
    'Path=/',
    'HttpOnly',
    'SameSite=Strict',
    `Expires=${expiresAt.toUTCString()}`,
  ]
  if (secure) parts.push('Secure')
  return parts.join('; ')
}

/**
 * Reads the operator cookie back, under whichever name it was written.
 *
 * THIS EXISTS BECAUSE THE TWO NAMES ARE NOT THE SAME STRING. adminSessionCookie
 * writes `__Host-af_admin_session` when secure and the bare name when not, so a
 * reader that only knows the bare name works in local development and NEVER
 * resolves in production. The failure has no error in it: the operator signs
 * in, gets a 200 and a Set-Cookie, and is returned to the sign-in screen
 * forever, because the next request carries a cookie nobody looks for.
 *
 * It lives beside the two writers rather than at the call site so the three
 * stay in step. A reader in another file is a reader that does not move when
 * the prefix rule changes.
 *
 * Prefixed first, because that is the name a correctly configured deployment
 * writes, and the bare name is accepted as well rather than instead: a cookie
 * issued before somebody turned Secure on is still a live session, and
 * refusing it would sign every operator out on deploy.
 */
export function readAdminSessionCookie(header: string | null | undefined): string | null {
  return (
    readCookie(header, `__Host-${ADMIN_SESSION_COOKIE}`) ?? readCookie(header, ADMIN_SESSION_COOKIE)
  )
}

export function clearedAdminCookie(secure: boolean): string {
  const name = secure ? `__Host-${ADMIN_SESSION_COOKIE}` : ADMIN_SESSION_COOKIE
  const parts = [`${name}=`, 'Path=/', 'HttpOnly', 'SameSite=Strict', 'Max-Age=0']
  if (secure) parts.push('Secure')
  return parts.join('; ')
}


/** What a resolved operator cookie proves. The gate in admin/trpc.ts turns this
 *  into its AdminActor; keeping the two separate means the resolver can be used
 *  by the sign-out route and the shell's "who am I" without either of them
 *  passing through a permission they do not need. */
export interface ResolvedAdminSession {
  adminUserId: string
  label: string
  email: string
  role: AdminRole
  sessionId: string
  /** The hash of the cookie this request arrived with, which is what the
   *  cross-tenant scope declares. Carried rather than re-derived, because
   *  re-hashing the token at each use is one more place to get it wrong. */
  sessionHash: Buffer
  impersonating: boolean
  impersonatedUserId: string | null
}

/**
 * Resolves an operator cookie to an actor, or null.
 *
 * Separate from the middleware so the shell's own "who am I" endpoint and the
 * sign-out route can use it without going through a permission they do not
 * need. Returns null rather than throwing for every reason a session can be
 * unusable, because the caller's answer is the same in all of them and a
 * distinction here would tell an attacker which of their guesses was closer.
 */
export async function resolveAdminSession(
  pool: Pool,
  token: string | null,
  now: Date,
): Promise<ResolvedAdminSession | null> {
  if (!token) return null
  const hash = hashAdminToken(token)

  const rows = await pool.withPlatformAdmin(hash, async (db) =>
    db.execute<{
      session_id: string
      admin_user_id: string
      email: string
      name: string
      role: AdminRole
      suspended_at: Date | string | null
      expires_at: Date | string
      revoked_at: Date | string | null
      impersonated_user_id: string | null
    }>(sql`
      SELECT s.id AS session_id, s.admin_user_id, u.email, u.name, u.role,
             u.suspended_at, s.expires_at, s.revoked_at,
             s.impersonated_user_id
      FROM admin_sessions s
      JOIN admin_users u ON u.id = s.admin_user_id
      WHERE s.token_hash = ${hash}`),
  )

  const row = rows[0]
  if (!row) return null
  if (row.revoked_at !== null) return null
  if (row.suspended_at !== null) return null
  if (new Date(row.expires_at).getTime() <= now.getTime()) return null

  return {
    adminUserId: row.admin_user_id,
    label: row.name,
    email: row.email,
    role: row.role,
    sessionId: row.session_id,
    sessionHash: hash,
    impersonating: row.impersonated_user_id !== null,
    impersonatedUserId: row.impersonated_user_id,
  }
}
