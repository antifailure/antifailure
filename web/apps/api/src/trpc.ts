// The tRPC layer, and the reason a route cannot exist without a permission.
//
// The enforcement is a middleware, which is ordinary. What is not ordinary is
// that the only exported way to build an authenticated procedure requires a
// permission as an argument. There is no `authedProcedure` to reach for and
// forget to guard: `orgProcedure(permission)` is the whole surface, so
// declaring the permission and creating the route are the same act.
//
// That closes the gap the matrix test would otherwise only be able to notice
// after the fact, and the matrix test still checks it, because a rule enforced
// in two places is a rule that survives one of them being refactored away.

import { initTRPC, TRPCError } from '@trpc/server'
import { sql } from 'drizzle-orm'
import type { Db, Pool, Tenant, AdminPool } from '@antifailure/db'
import type { AdminActor } from './admin/trpc.ts'
import { appendAudit, type AuditInput } from '@antifailure/db'
import type { Permission, Role } from './permissions.ts'
import { hasPermissionResolver, roleHas, ROLE_PERMISSIONS } from './permissions.ts'
import { providerCodeOf } from './failures.ts'
import type { Clock } from './clock.ts'
import type { GitHubClient } from './auth/github.ts'
import type { Billing } from './billing/index.ts'
import type { Analytics } from './analytics/record.ts'
import { CATALOG } from './analytics/catalog.ts'
import type { Message as MailMessage } from './auth/mail.ts'
import type { Keyring } from './providers/seal.ts'
import {
  HOSTED_ACCESS_MESSAGE,
  refusedFor,
  type HostedRequiredPlan,
} from './hosted.ts'

/** Who is making the request, once the session cookie has been resolved. */
export interface Actor {
  userId: string
  label: string
  orgId: string
  role: Role
  /** The session this request arrived on, so a page listing every session can
   *  say which one the reader is holding. Signing yourself out of the machine
   *  you are sitting at is a reasonable thing to do and a terrible thing to do
   *  by accident. */
  sessionId: string
  plan: string
}

export interface Context {
  pool: Pool
  clock: Clock
  /**
   * The GitHub client, for the routes that have to ask GitHub something rather
   * than read it back from a table. Required rather than optional so that a new
   * construction site cannot forget it and leave a route that compiles, ships,
   * and then throws the first time somebody presses the button.
   */
  github: GitHubClient
  /**
   * Stripe, when this installation takes money. Null is a supported state and
   * not an oversight: a self-hosted control plane charges nobody, and the
   * routes that need it answer PRECONDITION_FAILED naming the variables rather
   * than the process refusing to start over a feature nobody wants.
   */
  stripe: Billing | null
  /**
   * Where the browser-facing application lives, for the links this control
   * plane puts in front of a person: an invitation, and an export download.
   * These cannot be built from the request, because a request that arrives
   * through a proxy carries the proxy's idea of the host.
   */
  appBaseUrl: string
  /**
   * Sends one message, when this installation has a mailer.
   *
   * Null is a supported state and not a degraded one: a self-hosted control
   * plane with no AF_MAIL_FROM has no way to send anything, and every route
   * that would have sent something hands the link back to the caller instead.
   * A feature that silently does nothing on those installations would be worse
   * than one that says what it did.
   */
  mailer: { send(message: MailMessage): Promise<void> } | null
  /** What the product calls itself in a message. */
  productName: string
  /**
   * What seals the address an alert goes to, or null when this installation has
   * no sealing key. Then such an address cannot be stored, and the route that
   * would store one says so.
   */
  keyring?: Keyring | null
  /**
   * The analytics recorder. Never null: when no surrogate secret is configured
   * it records nothing and every method still works, so a producer never has to
   * guard its call. A producer wrapped in a configuration check is a producer
   * that stops being exercised by tests the day somebody forgets the variable.
   */
  analytics: Analytics
  /**
   * The organization whose members may read the analytics dashboard, by slug.
   *
   * Null means nobody, which is the safe default. See ServerOptions for why a
   * permission alone cannot gate this: the dashboard shows every organization's
   * numbers, and every organization has an owner who holds every permission
   * inside their own.
   */
  analyticsOperatorOrgSlug: string | null
  /** Null on self-hosted installations. Hosted Antifailure sets enterprise,
   *  leaving billing reachable while operational procedures are refused. */
  hostedRequiredPlan: HostedRequiredPlan | null
  /**
   * The identifier of the HTTP request this context was built for, the same
   * one the server echoes on x-request-id and writes on its log lines.
   *
   * It is here so the error formatter can put it in the body. Before it was,
   * the id existed on the header and on the log line and nowhere a browser
   * reads: the console shows the body's message on its error card, and for an
   * INTERNAL_SERVER_ERROR that message is a fixed sentence by design, so a
   * person who hit one had nothing to quote and the operator reading the log
   * had nothing to search for. Null when there is no HTTP request, which is a
   * test calling a procedure directly.
   */
  requestId: string | null
  /** Whether whoever runs this installation also decides each organization's
   *  plan. False everywhere it is not said out loud, because the caller who
   *  reaches the route that writes the plan is an org owner rather than the
   *  operator. See hosted.ts. */
  operatorSetsPlan: boolean
  /**
   * How many retained artifact bytes an organization may keep, which is what
   * the upload route enforces, so the settings page reports the same number a
   * refusal names. Unset means DEFAULT_ORG_QUOTA_BYTES, which is what the
   * route enforces when nothing configured it either: the server sets this
   * from the same value it hands the route, and only a test building a context
   * by hand leaves it out.
   */
  artifactQuotaBytes?: number
  /** Null for an unauthenticated request. */
  actor: Actor | null
  /**
   * The operator making this request, when an operator session cookie resolved.
   *
   * Separate from `actor` and never merged into it. They are different id
   * spaces, different session tables and different permission catalogs, and one
   * nullable field holding either would make "is this person allowed" a
   * question with two meanings.
   */
  admin: AdminActor | null
  /**
   * The operator database credential, when this installation has one.
   *
   * Null is a supported state: a self-hosted control plane that never set
   * AF_ADMIN_DATABASE_URL has no operator portal, and adminProcedure answers
   * PRECONDITION_FAILED naming the variable rather than the process refusing to
   * start over a feature nobody wants.
   */
  adminPool: AdminPool | null
  /** Where the request came from, recorded on every audit entry. */
  origin: 'web' | 'api' | 'engine' | 'github' | 'system'
  ip?: string
  userAgent?: string
}

/** What a procedure declares about itself. Read by the matrix test and by the
 *  OpenAPI generator without a request having to be made. */
export interface Meta {
  permission?: Permission
  /** A second permission, which the procedure itself asks for in the repository it
   *  is called for. Declared so that the published description names it. */
  alsoInRepository?: Permission
  /**
   * The PLATFORM permission an operator route declares, kept separate from
   * `permission` rather than sharing the field.
   *
   * One field holding either kind would let a tenant route accidentally
   * declare an operator permission and pass the tenant matrix test by being
   * absent from the tenant catalog, which is the exact hole a shared field
   * creates. Two fields means each matrix test sees only its own routes and a
   * route carrying neither is unguarded in both.
   */
  adminPermission?: string
}

/** What the client is told when the control plane broke rather than refused.
 *
 * Every other tRPC code carries a message somebody wrote for the person
 * reading it: BAD_REQUEST says which field, FORBIDDEN says which role,
 * PRECONDITION_FAILED names the variable that is not set. Those are answers
 * and they travel. INTERNAL_SERVER_ERROR is the one code whose message nobody
 * wrote, so whatever threw decides what the browser prints.
 */
const BROKE_RATHER_THAN_REFUSED =
  'Something went wrong in Antifailure. Nothing was changed, and the reason is in the server logs.'

const t = initTRPC.context<Context>().meta<Meta>().create({
  errorFormatter({ shape, ctx }) {
    // Both halves of the same rule, and shipping one without the other is how
    // this got out. The stack was already withheld because it names internal
    // paths and table names to anyone who can provoke an error. The message
    // beside it was not, and drizzle writes a query failure as "Failed query:
    // <the whole statement>" with the bound parameters after it, so a renamed
    // table put the schema, the join, the WHERE clause and the source
    // comments inside it onto the console's error card for any signed-in
    // viewer to read. Withholding the stack and sending that is no control at
    // all.
    //
    // Only this code is replaced. Every other one carries a message written
    // for the reader, and blanking those would turn "your role cannot see
    // this" into a shrug.
    //
    // The request id is the one thing ADDED, on every code and not only the
    // replaced one. The fixed sentence says the reason is in the logs, and the
    // id is what finds it there; a sentence that points at a log with nothing
    // to search the log by is a resolution step nobody can carry out. It is
    // taken from the context rather than from a header, because a formatter
    // sees no request. `ctx` is undefined when building the context itself
    // threw, which is why the null is spelled out rather than assumed away.
    const broke = shape.data.code === 'INTERNAL_SERVER_ERROR'
    return {
      ...shape,
      message: broke ? BROKE_RATHER_THAN_REFUSED : shape.message,
      data: {
        ...shape.data,
        stack: undefined,
        requestId: ctx?.requestId ?? null,
      },
    }
  },
})

export const router = t.router
export const middleware = t.middleware

/**
 * What Postgres answers when a text holds something it cannot store: a zero
 * character in text (22021) or in jsonb (22P05), and half of a character that
 * takes two, which is an emoji cut in the middle, in jsonb (22P02).
 */
const REFUSED_TEXT = new Set(['22021', '22P05', '22P02'])

/**
 * Whether there is such a text anywhere in a value a caller sent, in a key or in
 * a value. JSON can carry all of them.
 *
 * A loop with a list and not a function calling itself, because how deep the
 * value goes is the caller's choice.
 */
export function hasUnstorableText(value: unknown): boolean {
  const left: unknown[] = [value]
  while (left.length > 0) {
    const v = left.pop()
    if (typeof v === 'string') {
      if (v.includes('\u0000') || /\p{Surrogate}/u.test(v)) return true
    } else if (v !== null && typeof v === 'object') {
      for (const [key, inside] of Object.entries(v)) left.push(key, inside)
    }
  }
  return false
}

/**
 * A route that does not require a session: sign-in, health, the OpenAPI doc.
 *
 * Every other procedure is built from this one, so what is answered here is
 * answered everywhere, and a new router cannot forget it.
 *
 * What a caller sent is looked at only after the database has refused a text,
 * and both have to be true. Looking first would read and walk a body before
 * anybody is asked to sign in, and would refuse a document for a field that is
 * never stored. Going by the code alone would tell a caller that a mistake of
 * ours is theirs, and leave it out of the log.
 */
export const publicProcedure = t.procedure.use(async ({ next, getRawInput }) => {
  const result = await next()
  if (result.ok || !REFUSED_TEXT.has(providerCodeOf(result.error.cause) ?? '')) return result
  const sent = await getRawInput().catch(() => undefined)
  if (!hasUnstorableText(sent)) return result
  throw new TRPCError({
    code: 'BAD_REQUEST',
    message:
      'There is a character in what was sent that no text here can hold: a zero character, or half of an emoji. ' +
      'Take it out and send it again.',
    cause: result.error,
  })
})

/**
 * The permission each route declares, read out of the router itself.
 *
 * An earlier version of this recorded the permission when the middleware ran,
 * which meant the map was empty until every route had been called once and the
 * test that checks for unguarded routes could not tell "no permission" from
 * "not called yet". Declaring it as metadata puts it on the procedure at
 * construction, so this is complete the moment the module is loaded.
 */
export function declaredPermissions(): Map<string, Permission> {
  const out = new Map<string, Permission>()
  const procedures = (routerRef?._def.procedures ?? {}) as Record<
    string,
    { _def: { meta?: Meta } }
  >
  for (const [path, procedure] of Object.entries(procedures)) {
    const permission = procedure._def.meta?.permission
    if (permission) out.set(path, permission)
  }
  return out
}

/** The second permission of a procedure, when it declares one. */
export function alsoInRepository(path: string): Permission | null {
  const procedures = (routerRef?._def.procedures ?? {}) as Record<string, { _def: { meta?: Meta } }>
  return procedures[path]?._def.meta?.alsoInRepository ?? null
}

/**
 * The PLATFORM permission each operator route declares.
 *
 * Read the same way declaredPermissions() reads the tenant one, from metadata
 * set at construction rather than recorded when a middleware runs, so it is
 * complete the moment the module loads.
 *
 * It exists so the TENANT matrix can tell an operator route from an unguarded
 * one. Skipping by PATH PREFIX was the obvious alternative and it is wrong: a
 * route named `admin.something` that declares nothing at all would then be
 * skipped by the tenant matrix and absent from the platform one, guarded by
 * neither and visible to no test. Skipping only routes that DECLARE a platform
 * permission means an undeclared route still fails somewhere.
 */
export function declaredAdminPermissions(): Map<string, string> {
  const out = new Map<string, string>()
  const procedures = (routerRef?._def.procedures ?? {}) as Record<
    string,
    { _def: { meta?: Meta } }
  >
  for (const [path, procedure] of Object.entries(procedures)) {
    const permission = procedure._def.meta?.adminPermission
    if (permission) out.set(path, permission)
  }
  return out
}

// Set once, by the router module, to avoid an import cycle: the router imports
// the procedure builders from here, so this cannot import the router.
let routerRef: { _def: { procedures: unknown } } | null = null
export function registerRouter(r: { _def: { procedures: unknown } }): void {
  routerRef = r
}

export interface OrgContext extends Context {
  actor: Actor
  /** Runs a callback inside a transaction scoped to the actor's organization. */
  tenant: Tenant
}

const requireActor = t.middleware(({ ctx, next }) => {
  if (!ctx.actor) {
    throw new TRPCError({ code: 'UNAUTHORIZED', message: 'Sign in to do this.' })
  }
  return next({
    ctx: { ...ctx, actor: ctx.actor, tenant: { orgId: ctx.actor.orgId, userId: ctx.actor.userId } },
  })
})

/**
 * Builds a procedure that requires a session and one permission.
 *
 * The role is re-read from the database on every request rather than trusted
 * from the session. A role change has to take effect for a request that is
 * already in flight when somebody is removed, and a role carried in a cookie
 * takes effect whenever the user next signs in, which may be never.
 */
export function orgProcedure(permission: Permission) {
  return publicProcedure.meta({ permission }).use(requireActor).use(
    t.middleware(async ({ ctx, next, getRawInput }) => {
      const octx = ctx as OrgContext
      // The scope, from the RAW input, and only when a resolver is installed.
      //
      // `input` here is always undefined and nothing could notice. A middleware
      // sees the PARSED input only when an input parser was declared before it,
      // and this middleware is built into orgProcedure while every route adds
      // its `.input()` afterwards. So repositoryOf(input) answered null for
      // every request ever made, the scope never reached a resolver, and the
      // only resolver that existed was in a test that called permits directly.
      //
      // Raw rather than parsed is correct here and not a shortcut. The parser
      // has not run at the guard, by design: the guard must refuse before a
      // route's own validation reports the shape of something the caller may
      // not touch. The value is read only to NARROW a grant, a non-string is
      // read as absent, and it is the same string the procedure then acts on,
      // because every route that carries a repository declares it as a plain
      // string with no transform.
      //
      // Asked only when a resolver is installed, so the community edition makes
      // exactly the calls it made before: no resolver, no scope, no body read.
      const scope = hasPermissionResolver()
        ? await scopeOf(getRawInput)
        : { repository: null, envId: null }
      // permits, not roleHas. The built-in table decides unless a resolver has
      // been installed, and the community edition installs none, so this is the
      // same answer with a socket in it.
      //
      // The hosted plan is asked in the same place, for every procedure and for
      // every extension route. See refusedFor.
      const refused = await refusedFor({
        orgId: octx.actor.orgId,
        userId: octx.actor.userId,
        role: octx.actor.role,
        permission,
        repository: scope.repository,
        envId: scope.envId,
      }, octx.actor.plan, octx.hostedRequiredPlan)
      if (refused === 'permission') {
        throw new TRPCError({
          code: 'FORBIDDEN',
          // Naming the permission rather than the role, because the useful
          // next step is "ask for this permission", and because listing which
          // roles have it tells a caller about the organization's structure.
          message: `This needs the ${permission} permission, which your role does not have.`,
        })
      }
      if (refused === 'plan') {
        throw new TRPCError({ code: 'FORBIDDEN', message: HOSTED_ACCESS_MESSAGE })
      }
      return next({ ctx: octx })
    }),
  )
}

/**
 * Records an action in the audit log.
 *
 * Takes the transaction rather than the pool so that the entry and the change
 * it describes commit together. An audit entry written in its own transaction
 * is an entry that survives a rolled-back change, and a log that records
 * things that did not happen is as useless as one that misses things that did.
 */
export async function audit(
  db: Parameters<typeof appendAudit>[0],
  ctx: OrgContext,
  entry: Omit<AuditInput, 'orgId' | 'actorUserId' | 'actorLabel' | 'origin'>,
): Promise<void> {
  await appendAudit(db, {
    ...entry,
    orgId: ctx.actor.orgId,
    actorUserId: ctx.actor.userId,
    actorLabel: ctx.actor.label,
    origin: ctx.origin,
    occurredAt: entry.occurredAt ?? ctx.clock.now(),
  })
}

/**
 * Refuses a change of members that reaches above the caller's own role: giving a
 * role that can do more than theirs, or changing or removing somebody who has one.
 * Without it, managing members would quietly be every permission there is.
 *
 * `githubLogin` is the member about to change. Both rows are locked in one order
 * and before anything is decided, so two people changing each other at the same
 * moment are decided one after the other.
 */
export async function withinOwnRole(
  db: Db,
  ctx: OrgContext,
  change: { githubLogin?: string; gives?: Role },
): Promise<void> {
  const login = change.githubLogin ?? null
  const rows = await db.execute<{ role: Role; self: boolean; target: boolean }>(sql`
    SELECT m.role::text AS role, m.user_id = ${ctx.actor.userId}::uuid AS self,
           coalesce(u.github_login = ${login}::text, false) AS target
    FROM members m JOIN users u ON u.id = m.user_id
    WHERE m.org_id = ${ctx.actor.orgId}::uuid
      AND (m.user_id = ${ctx.actor.userId}::uuid OR u.github_login = ${login}::text)
    ORDER BY m.user_id FOR UPDATE OF m`)
  const own = rows.find((row) => row.self)?.role
  const reached = rows.filter((row) => row.target).map((row) => row.role)
  if (change.gives) reached.push(change.gives)
  const above = reached.find((role) => !own || !ROLE_PERMISSIONS[role].every((one) => roleHas(own, one)))
  if (above) {
    throw new TRPCError({
      code: 'FORBIDDEN',
      message: `The role ${above} can do more than yours. Ask somebody who has it to do this.`,
    })
  }
}


/**
 * Records that a capability was used.
 *
 * Beside audit() and taking the same transaction, for the same reason: a funnel
 * step recorded against a change that rolled back is a step that did not
 * happen. One line at each call site so that instrumenting a new mutation is
 * cheap enough that people do it, because the alternative is an adoption chart
 * that only covers whichever features somebody remembered.
 *
 * The feature name is the only thing recorded. Not what changed, not which
 * repository, not which rule: the audit log holds that and is the right place
 * for it, and an analytics store kept for years to draw graphs from is not.
 */
export async function adopted(
  db: Parameters<typeof appendAudit>[0],
  ctx: OrgContext,
  feature: Feature,
): Promise<void> {
  await ctx.analytics.record(db as unknown as Db, {
    name: 'adoption.feature_used',
    occurredAt: ctx.clock.now(),
    orgId: ctx.actor.orgId,
    payload: { feature },
  })
}

/** The features the catalog counts. Narrowed from the catalog itself, so a
 *  name that is not in the enum is a compile error at the call site rather than
 *  a rejection at run time that nobody sees. */
export type Feature = (typeof CATALOG)['adoption.feature_used']['payload']['feature']['values'][number]

// The scope a request concerns, read off its input.
//
// Read here rather than declared per route, because every route that concerns a
// repository already takes it under the same name, and a second declaration is
// a second thing to keep in step. A route that concerns no repository passes
// null, and a resolver scoped to repositories then has no opinion about it,
// which is the right answer rather than a refusal.
/**
 * The scope of a request, or no scope when it cannot be read.
 *
 * A body that does not parse is not an authorization decision: the route's own
 * parser will refuse it in a moment and say why. Answering "no scope" leaves the
 * built-in role to decide, which is the direction that grants less.
 */
async function scopeOf(
  getRawInput: () => Promise<unknown>,
): Promise<{ repository: string | null; envId: string | null }> {
  let raw: unknown
  try {
    raw = await getRawInput()
  } catch {
    return { repository: null, envId: null }
  }
  return { repository: repositoryOf(raw), envId: envOf(raw) }
}

function repositoryOf(input: unknown): string | null {
  const i = input as { repository?: unknown } | null
  return typeof i?.repository === 'string' ? i.repository : null
}

function envOf(input: unknown): string | null {
  const i = input as { envId?: unknown } | null
  return typeof i?.envId === 'string' ? i.envId : null
}
