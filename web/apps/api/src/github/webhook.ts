// What GitHub tells us, and what we are willing to believe.
//
// A webhook is an unauthenticated endpoint that anybody on the internet can
// POST to. Everything below rests on one check: the HMAC in
// `x-hub-signature-256`, computed over the raw body with a secret only GitHub
// and this process hold. A request that fails it is refused before it is
// parsed, because parsing attacker-controlled JSON to decide whether to trust
// it has the order backwards.
//
// After that check the payload is trusted about ONE account: the one it names.
// That is what the row-level security policies below key on, and it is why this
// file sets `antifailure.github_account` rather than opening the tables up. A
// delivery about `antifailure` can write rows for `antifailure` and cannot
// touch another tenant, even if the handler has a bug.
//
// WHY THE INSTALLATION EVENTS MATTER. Sign-in already reads
// github_installations to decide which organizations somebody may enter. Until
// something writes that table, every person who signs in lands in no
// organization and the console renders an empty state that looks like a bug.
// This is the thing that writes it.

import type { InstallationNow, InstalledRepository, RepositoryApi } from './api.ts'
import { sql } from 'drizzle-orm'
import type { Pool } from '@antifailure/db'
import type { Clock } from '../clock.ts'
import type { Analytics } from '../analytics/record.ts'
import type { GitHubClient } from '../auth/github.ts'
import { connectSignupOrganization } from '../auth/provision.ts'
import { grantMembership } from '../auth/signin.ts'
import { decideSignIn } from '../extensions.ts'
import { verifySignature } from './app.ts'
import { slugFor } from '../slug.ts'
import { requestSetups, retryRefusedSetups } from './setup.ts'

// `WebhookError` used to be declared here and thrown from exactly one place,
// `slugFor`, which has moved to src/slug.ts and throws `SlugError` instead.
// Nothing ever caught it, in this file or anywhere else, so keeping the class
// would have left an exported type with no thrower and no catcher: a name that
// reads as a handled failure mode and is neither.

/** The collaborators a delivery is handled with. See handleDelivery. */
export interface DeliveryDeps {
  /**
   * The client adoptInstaller reaches GitHub with. Optional and nullable,
   * because a control plane with no App configured still receives and refuses
   * deliveries, and adoptInstaller returns null on its first line without one.
   */
  github?: GitHubClient | null
  /** Where the organization event goes. Never null: the recorder does nothing
   *  when analytics is unconfigured, so no call site has to check. */
  analytics: Analytics
  /**
   * Drops the cached installation token, when there is a cache to drop from.
   *
   * Optional because the webhook has to work with no App configured, which is
   * every self-hosted control plane that has not created one yet.
   */
  forgetTokens?: (installationId: number) => void
  /**
   * When this event first reached for us, if this is not its first try, and what
   * can say how things are now. Without the App's key there is nobody to ask, and
   * then an event that would give a right to anybody fails.
   */
  late?: Date | null
  api?: Pick<RepositoryApi, 'installationNow' | 'repositoryNow' | 'installedRepositories'> | null
}

/** What one delivery did, for the response and for a log line. */
export interface WebhookOutcome {
  event: string
  action: string | null
  handled: boolean
  /** A short, non-sensitive description for the caller and the delivery log. */
  detail: string
}

interface Account {
  login: string
  type: string
}

/** The GitHub account that performed the action, on every delivery. */
interface Sender {
  id?: number
  login?: string
}

interface Repo {
  id: number
  full_name: string
  private?: boolean
  default_branch?: string
}

/** The `changes` object on a repository event. GitHub sends the old name on
 *  `renamed` and the old owner on `transferred`, and nothing else here reads
 *  it. */
interface RepositoryChanges {
  repository?: { name?: { from?: string } }
  owner?: { from?: { organization?: { login?: string }; user?: { login?: string } } }
}

/**
 * Handles one verified delivery.
 *
 * Returns rather than throws for anything that is not our problem: an event we
 * do not subscribe to, an action we do not act on, a payload shaped in a way we
 * did not expect. A 500 says that this control plane failed, and an
 * event it will never handle is not one worth sending again.
 */
export async function handleDelivery(
  pool: Pool,
  clock: Clock,
  event: string,
  payload: Record<string, unknown>,
  /**
   * What this handler needs that is not the delivery itself.
   *
   * AN OBJECT RATHER THAN MORE POSITIONAL PARAMETERS, and the reason is
   * that three of these arrived within a day of each other on different
   * branches and collided on the same line. `github` is how adoptInstaller
   * reaches GitHub; `analytics` is where the organization event goes;
   * `forgetTokens` drops the cached installation token. None is a property of
   * the delivery, all are collaborators, and a sixth positional argument is
   * where the next one goes wrong silently: a null in the wrong slot compiles.
   */
  deps: DeliveryDeps,
): Promise<WebhookOutcome> {
  const action = typeof payload.action === 'string' ? payload.action : null
  const installation = payload.installation as
    | { id?: number; account?: Account; repository_selection?: string }
    | undefined

  switch (event) {
    case 'ping':
      return { event, action, handled: true, detail: 'ping acknowledged' }

    case 'installation':
    case 'installation_repositories':
    case 'repository':
      return handleCoverage(pool, clock, event, action, payload, deps)

    // Membership changes are noted and deliberately not acted on here. Sign-in
    // is what grants a person a tenant, and it does so from the organizations
    // GitHub reports for THAT person at the moment they sign in. Writing
    // membership from a webhook would create rows for people who have never
    // signed in and have no user row to point at.
    //
    // adoptInstaller above is not an exception to that rule, it is the one
    // case that satisfies it: the installer is named by the delivery, and it
    // acts only when a user row for them already exists.
    case 'member':
    case 'organization':
      return { event, action, handled: false, detail: 'membership is resolved at sign-in' }

    default:
      return { event, action, handled: false, detail: 'not an event this control plane acts on' }
  }
}

/**
 * The three events that say what an installation covers.
 *
 * NOTHING HERE IS GIVEN ON THE WORD OF AN EVENT. Sign-in grants membership on what
 * is written here, and an event is about a moment that may have passed: GitHub
 * does not promise an order, its own queue can hold one back, and one that failed
 * comes again days later. Whether we know that it is late is not something to
 * depend on. So the event says WHICH installation and repositories to look at, and
 * GitHub says how they are, every time.
 *
 * What only takes access away acts alone, and at once, also while GitHub does not
 * answer: an uninstall, a suspension, and a repository that was removed, deleted or
 * archived. An uninstall is final, since installing again makes another
 * installation. The others are asked about like the rest when they are known to be
 * late, or they would take away what somebody has given back since.
 *
 * What GitHub says can go old as well, while it is being written down. Every
 * write below names the rows as they were before the question, and leaves alone
 * what somebody has written since.
 */
async function handleCoverage(
  pool: Pool,
  clock: Clock,
  event: string,
  action: string | null,
  payload: Record<string, unknown>,
  deps: DeliveryDeps,
): Promise<WebhookOutcome> {
  const fresh = !deps.late
  const said = (detail: string, handled = true): WebhookOutcome => ({
    event, action, handled, detail: handled && !fresh ? `arrived late: ${detail}` : detail,
  })
  const installation = payload.installation as { id?: number; account?: Account } | undefined
  const repo = payload.repository as (Repo & { owner?: Account }) | undefined
  const org = payload.organization as { login?: string } | undefined
  const id = installation?.id
  // NOT installation.account alone. Every event except the two about
  // installations carries the MINIMAL installation object, `{ id, node_id }`, so
  // the account comes from the organization or the repository's owner, in the
  // same signed body.
  const login = installation?.account?.login ?? org?.login ?? repo?.owner?.login
  if (event === 'repository' && (typeof id !== 'number' || !login || !repo?.full_name)) {
    return said('no repository in the payload', false)
  }
  if (typeof id !== 'number' || !login) return said('no installation in the payload', false)
  const account: Account =
    installation?.account ?? { login, type: repo?.owner?.type ?? 'Organization' }

  // Every `installation` action changes what a token minted for it is worth, so
  // the cached one is dropped before any of them is handled.
  //
  // This is the fix for an hour of wrong answers that a person actually sat
  // through. An installation token is cached for its full hour, GitHub
  // invalidates the outstanding ones the moment a grant changes, and
  // `new_permissions_accepted` is that moment. On 2026-08-31 the Actions write
  // grant was accepted at 00:38:54Z against a process that had minted a token at
  // 00:35:58Z, so the console answered 403 until roughly 01:36Z while the
  // permission it was complaining about had already been granted.
  if (event === 'installation' || !fresh) deps.forgetTokens?.(id)

  if (event === 'installation' && action === 'deleted') {
    await forgetInstallation(pool, login, id)
    return said(`installation ${id} removed`)
  }
  if (event === 'installation' && action === 'suspend' && fresh) {
    await setSuspended(pool, clock, login, id)
    return said(`installation ${id} suspended`)
  }
  const list = (value: unknown): Repo[] => (Array.isArray(value) ? (value as Repo[]) : [])
  const payloadAdded = event === 'installation' ? list(payload.repositories) : list(payload.repositories_added)
  const payloadRemoved = event === 'installation_repositories' ? list(payload.repositories_removed) : []
  const leaving = event === 'repository' && (action === 'deleted' || action === 'archived') ? [repo!] : payloadRemoved
  if (fresh && leaving.length > 0) {
    const archived = await archiveUnder(pool, clock, login, id, leaving)
    if (payloadAdded.length === 0) return said(`${leaving.map((r) => r?.full_name).join(', ')} archived${archived ? '' : ', and the installation is not recorded here'}`)
  }
  const api = deps.api
  if (!api) {
    throw new Error(`there is no GitHub App key to ask about installation ${id}, so nothing was recorded for it`)
  }

  // Before anything is recorded for the account the payload names. On a transfer
  // that is the new owner, and nobody has said yet that they have the App.
  if (event === 'repository' && action === 'transferred') {
    return said(await transferred(pool, clock, api, payload, repo!, id, account, fresh))
  }

  let orgId: string | null = null
  let state: InstallationNow['state'] = 'gone'
  for (let tries = 0; orgId === null; tries += 1) {
    if (tries === 3) throw new Error(`installation ${id} kept changing while an event about it was being read`)
    const version = await installationVersion(pool, login, id)
    const now = await onceItAgrees(
      clock, fresh, `installation ${id} is in use`,
      () => api.installationNow(id),
      (answer) => answer.state === 'live',
      (answer) => answer.state === 'suspended',
    )
    state = now.state
    if (state === 'gone') {
      await forgetInstallation(pool, login, id)
      return said(`installation ${id} no longer exists, so nothing was recorded for it`)
    }
    // An account is a tenant here. GitHub's answer says whose installation this
    // is, and a payload that says something else writes nothing.
    if (now.login?.toLowerCase() !== login.toLowerCase()) {
      throw new Error(`installation ${id} is not on ${login} at GitHub, so nothing was recorded for it`)
    }
    const suspended = state === 'suspended'
    if (event === 'installation' && action === 'created' && deps.github) {
      await connectSignupOrganization(pool, clock, deps.github, {
        installationId: id, account, sender: payload.sender as Sender | undefined,
      })
    }
    orgId = await rememberInstallation(pool, clock, account, id, deps.analytics, { suspended, version })
    if ((await isSuspended(pool, login, id)) !== suspended) orgId = null
  }
  // It cannot be asked what it covers, so nothing is written down about that. When
  // it is resumed the whole list is read.
  if (state === 'suspended') return said(`installation ${id} is suspended`)

  const seen = await repositoryVersions(pool, login, orgId)
  if (event === 'installation' && (action === 'unsuspend' || action === 'suspend')) {
    const known = await knownRepositories(pool, login, orgId)
    const missed = (await api.installedRepositories(id)).filter(
      (r) => !r.archived && !known.has(String(r.id)) && !known.has(r.full_name),
    )
    await rememberRepositories(pool, clock, login, orgId, missed, seen)
    const setups = await requestSetupsFor(pool, clock, login, orgId, missed, { retryRefused: false })
    return said(
      `installation ${id} unsuspended` + (missed.length ? `, ${missed.length} repositories recorded` : '') +
        (setups.queued ? `, ${setups.queued} setup pull requests queued` : ''),
    )
  }

  if (event === 'repository') {
    if (typeof repo!.id !== 'number') return said('no repository in the payload', false)
    const now = await onceItAgrees(
      clock, fresh, `${repo!.full_name} was ${action}`,
      () => api.repositoryNow(id, repo!.id),
      (answer) =>
        answer !== null && !answer.archived &&
        (action !== 'renamed' || answer.full_name === repo!.full_name),
      (answer) => answer !== null,
    )
    // Archived rather than deleted. What this product found in it is its history,
    // and deleting the row would cascade that away.
    if (!now || now.archived) {
      await archiveRepositories(pool, clock, login, orgId, [now ?? repo!], seen)
      return said(`${(now ?? repo!).full_name} archived`)
    }
    const from = (payload.changes as RepositoryChanges | undefined)?.repository?.name?.from
    const renamed = await renameRepository(pool, clock, login, orgId, now, {
      previousFullName: typeof from === 'string' && from ? `${login}/${from}` : null,
      seen,
    })
    // A name that is already right still leaves the row archived, so it is
    // written as well.
    await rememberRepositories(pool, clock, login, orgId, [now], seen)
    return said(renamed && action === 'renamed' ? renamed : `${now.full_name} recorded`)
  }

  const agrees = (answer: Map<number, InstalledRepository>): boolean =>
    payloadAdded.every((r) => answer.has(r?.id)) && !payloadRemoved.some((r) => answer.has(r?.id))
  const covered = await onceItAgrees(
    clock, fresh, `installation ${id} covers what the event says`,
    () => coveredNow(api, id, [...payloadAdded, ...payloadRemoved]),
    agrees,
    () => true,
  )
  const added = payloadAdded
    .map((r) => covered.get(r?.id))
    .filter((r): r is InstalledRepository => r !== undefined && !r.archived)
  const removed = payloadRemoved.filter((r) => !covered.has(r?.id))
  await rememberRepositories(pool, clock, login, orgId, added, seen)
  // The pull request that adds the workflow file, asked for and not done: this
  // handler is leased for two minutes and GitHub times a delivery out at ten
  // seconds, so the four GitHub calls belong to sweepSetups. A permission grant is
  // the one action that can change the answer for a setup GitHub already refused,
  // so it puts those back in the queue too.
  const setups = await requestSetupsFor(pool, clock, login, orgId, added, {
    retryRefused: action === 'new_permissions_accepted',
  })
  await archiveRepositories(pool, clock, login, orgId, removed, seen)
  // Everything GitHub confirmed is written by now. The rest is either not there yet
  // or not true any more, and one name of the two must not cost the others.
  if (fresh && !agrees(covered)) {
    throw new Error(`GitHub does not say yet that installation ${id} covers all the event says`)
  }
  const queued = setups.queued ? `, ${setups.queued} setup pull requests queued` : ''
  if (event === 'installation_repositories') {
    return said(`${added.length} added, ${removed.length} archived${queued}`)
  }
  const adopted = await adoptInstaller(pool, clock, deps.github ?? null, {
    orgId, account, installationId: id, sender: payload.sender as Sender | undefined,
  })
  return said(
    `installation ${id} for ${login}, ${added.length} repositories${queued}` +
      (setups.retried ? `, ${setups.retried} refused setups retried` : '') +
      (adopted ? `, ${adopted} adopted` : ''),
  )
}

/**
 * GitHub's answer, once it agrees with an event that has only just happened.
 *
 * The event and the answer leave GitHub by different ways, and the answer can be
 * a moment behind. Taken at once, "there is no such installation" would turn away
 * a customer who installed the App a second ago. So a fresh event is given two
 * more tries. When they still differ, `stands` says whether the answer can be used
 * as it is. One that only says that there is nothing cannot, because it may be
 * behind, and then the event fails and can be sent again. An event that is known to
 * be late takes whatever the answer is, because that is what is true now.
 */
async function onceItAgrees<T>(
  clock: Clock,
  fresh: boolean,
  what: string,
  ask: () => Promise<T>,
  agrees: (answer: T) => boolean,
  stands: (answer: T) => boolean = () => false,
): Promise<T> {
  for (let tries = 0; ; tries += 1) {
    const answer = await ask()
    if (!fresh || agrees(answer)) return answer
    if (tries === 2) {
      if (stands(answer)) return answer
      throw new Error(`GitHub does not say that ${what}, so the event was not acted on`)
    }
    await clock.sleep(1000 * (tries + 1))
  }
}

/** Up to this many repositories are asked about one by one, at two calls each.
 *  Beyond it the whole list is read, at a call for each hundred. So one late event
 *  costs an organization of any size twenty calls, or one for each hundred
 *  repositories it has. */
const ASK_ONE_BY_ONE = 10

async function coveredNow(
  api: NonNullable<DeliveryDeps['api']>,
  installationId: number,
  repos: Repo[],
): Promise<Map<number, InstalledRepository>> {
  const ids = [...new Set(repos.map((r) => r?.id).filter((id) => typeof id === 'number'))]
  const found =
    ids.length > ASK_ONE_BY_ONE
      ? await api.installedRepositories(installationId)
      : (await Promise.all(ids.map((id) => api.repositoryNow(installationId, id)))).filter((r) => r !== null)
  return new Map(found.map((r) => [r.id, r]))
}

/**
 * A transfer. Each side is asked about its own half.
 *
 * The old owner's row is archived unless the old owner's installation covers the
 * repository again. The new owner's is written only when the installation in the
 * event is theirs at GitHub and covers it, and transferRepository still requires
 * that it is recorded here, so no tenant is made for an owner nobody verified.
 */
async function transferred(
  pool: Pool,
  clock: Clock,
  api: NonNullable<DeliveryDeps['api']>,
  payload: Record<string, unknown>,
  repo: Repo,
  installationId: number,
  newOwner: Account,
  fresh: boolean,
): Promise<string> {
  const from = (payload.changes as RepositoryChanges | undefined)?.owner?.from
  const oldOwner = from?.organization?.login ?? from?.user?.login ?? null
  if (oldOwner) {
    const recorded = await pool.withGitHubAccount(oldOwner, async (db) => {
      const rows = await db.execute<{ id: string }>(sql`
        SELECT installation_id::text AS id FROM github_installations
        WHERE lower(account_login) = ${oldOwner.toLowerCase()} AND suspended_at IS NULL
        ORDER BY created_at LIMIT 1`)
      return rows[0] ? Number(rows[0].id) : null
    })
    if (recorded !== null && (await api.installationNow(recorded)).state === 'live') {
      const back = await onceItAgrees(
        clock, fresh, `${repo.full_name} has left ${oldOwner}`,
        () => api.repositoryNow(recorded, repo.id),
        (answer) => answer === null,
      )
      if (back) return `${back.full_name} is back with ${oldOwner}`
    }
  }
  const theirs = await api.installationNow(installationId)
  const now =
    theirs.state === 'live' && theirs.login?.toLowerCase() === newOwner.login.toLowerCase()
      ? await api.repositoryNow(installationId, repo.id)
      : null
  return transferRepository(pool, clock, {
    repo: now ?? repo, installationId, newOwner, oldOwner, covered: now !== null && !now.archived,
  })
}

async function installationVersion(pool: Pool, login: string, id: number): Promise<string | null> {
  return pool.withGitHubAccount(login, async (db) => {
    const rows = await db.execute<{ version: string }>(sql`
      SELECT xmin::text AS version FROM github_installations WHERE installation_id = ${id}`)
    return rows[0]?.version ?? null
  })
}

/** What is recorded for an organization, by GitHub's id and by name. */
async function knownRepositories(pool: Pool, login: string, orgId: string): Promise<Set<string>> {
  return pool.withGitHubAccount(login, async (db) => {
    const rows = await db.execute<{ github_id: string | null; full_name: string }>(sql`
      SELECT github_id::text AS github_id, full_name FROM repositories WHERE org_id = ${orgId}::uuid`)
    return new Set(rows.flatMap((r) => (r.github_id ? [r.github_id, r.full_name] : [r.full_name])))
  })
}

async function isSuspended(pool: Pool, login: string, id: number): Promise<boolean> {
  return pool.withGitHubAccount(login, async (db) => {
    const rows = await db.execute<{ suspended: boolean }>(sql`
      SELECT suspended_at IS NOT NULL AS suspended FROM github_installations WHERE installation_id = ${id}`)
    return rows[0]?.suspended ?? false
  })
}

/** The versions of an organization's repository rows, to tell later which of them
 *  nobody has written since. Postgres never gives a new write an old version. */
async function repositoryVersions(pool: Pool, login: string, orgId: string): Promise<string> {
  return pool.withGitHubAccount(login, async (db) => {
    const rows = await db.execute<{ version: string }>(sql`
      SELECT DISTINCT xmin::text AS version FROM repositories WHERE org_id = ${orgId}::uuid`)
    return rows.map((r) => r.version).join(',')
  })
}

/** True for every row when nothing was seen beforehand. */
function unchangedSince(seen: string | null) {
  return sql`(${seen}::text IS NULL OR repositories.xmin::text = ANY(string_to_array(${seen}, ',')))`
}

/**
 * The organization and the installation, written together.
 *
 * An organization is created when one does not exist, because an installation
 * IS the moment a tenant begins: somebody chose to install the App on their
 * account, and there is no earlier point at which to ask them to sign up.
 */
async function rememberInstallation(
  pool: Pool,
  clock: Clock,
  account: Account,
  installationId: number,
  analytics: Analytics,
  /** What GitHub said just now, and the row it was asked about. */
  now: { suspended: boolean; version: string | null },
): Promise<string> {
  const login = account.login
  return pool.withGitHubAccount(login, async (db) => {
    const slug = slugFor(login)
    // `xmax = 0` in the RETURNING below is true only on a row this statement
    // INSERTED. Every installation delivery reaches this upsert and most are
    // for organizations that already exist, so counting the statement rather
    // than the insert would count one organization once per delivery forever.
    //
    // The explanation sits above the statement rather than inside it because
    // the gate in tenancy.test.ts that requires every write to this table to
    // name its columns reads source text and cannot tell code from a comment.
    // It said so, and said a false positive costs a rewording. This is the
    // rewording.
    const rows = await db.execute<{ id: string; created: boolean }>(sql`
      INSERT INTO organizations (slug, name, github_login)
      VALUES (${slug}, ${login}, ${login})
      ON CONFLICT (slug) DO UPDATE SET
        github_login = EXCLUDED.github_login,
        updated_at = ${clock.now().toISOString()}
      RETURNING id, (xmax = 0) AS created`)
    const orgId = rows[0]!.id

    if (rows[0]!.created) {
      await analytics.record(db, {
        name: 'identity.organization_created',
        occurredAt: clock.now(),
        orgId,
        payload: {},
      })
    }

    await db.execute(sql`
      INSERT INTO github_installations
        (org_id, installation_id, account_login, account_type, suspended_at, created_at, updated_at)
      VALUES (${orgId}::uuid, ${installationId}, ${login}, ${account.type ?? 'Organization'},
              ${now.suspended ? clock.now().toISOString() : null}::timestamptz,
              ${clock.now().toISOString()}, ${clock.now().toISOString()})
      ON CONFLICT (installation_id) DO UPDATE SET
        account_login = EXCLUDED.account_login,
        account_type = EXCLUDED.account_type,
        -- GitHub's word of just now, and only over the row it was asked about.
        -- Sign-in grants membership on exactly "suspended_at IS NULL", so a
        -- suspension that was recorded since the question stays.
        suspended_at = CASE
          WHEN github_installations.xmin::text = ${now.version}::text
          THEN CASE WHEN ${now.suspended} THEN coalesce(github_installations.suspended_at, now()) END
          ELSE github_installations.suspended_at END,
        updated_at = ${clock.now().toISOString()}`)
    return orgId
  })
}

async function setSuspended(pool: Pool, clock: Clock, login: string, installationId: number): Promise<void> {
  await pool.withGitHubAccount(login, async (db) => {
    await db.execute(sql`
      UPDATE github_installations
      SET suspended_at = ${clock.now().toISOString()}, updated_at = ${clock.now().toISOString()}
      WHERE installation_id = ${installationId}`)
  })
}

/**
 * An uninstall marks the installation suspended rather than deleting it.
 *
 * Deleting cascades to nothing here, but it does lose the record that this
 * account was ever connected, and "when did they uninstall" is the first
 * question anybody asks about a customer who left. Sign-in already ignores a
 * suspended installation, so the access consequence is identical.
 */
async function forgetInstallation(pool: Pool, login: string, installationId: number): Promise<void> {
  await pool.withGitHubAccount(login, async (db) => {
    await db.execute(sql`
      UPDATE github_installations
      SET suspended_at = coalesce(suspended_at, now()), updated_at = now()
      WHERE installation_id = ${installationId}`)
  })
}

async function rememberRepositories(
  pool: Pool,
  clock: Clock,
  login: string,
  orgId: string,
  repos: Repo[],
  seen: string | null = null,
): Promise<void> {
  if (repos.length === 0) return
  await pool.withGitHubAccount(login, async (db) => {
    for (const repo of repos) {
      if (!repo?.full_name) continue
      await db.execute(sql`
        INSERT INTO repositories (org_id, full_name, github_id, private, default_branch, updated_at)
        VALUES (${orgId}::uuid, ${repo.full_name}, ${repo.id ?? null},
                ${repo.private ?? true}, ${repo.default_branch ?? 'main'},
                ${clock.now().toISOString()})
        ON CONFLICT (org_id, full_name) DO UPDATE SET
          github_id = coalesce(EXCLUDED.github_id, repositories.github_id),
          private = EXCLUDED.private,
          -- Un-archived on purpose: re-adding a repository to an installation
          -- is somebody restoring it, and it should stop reading as archived.
          archived_at = NULL,
          updated_at = ${clock.now().toISOString()}
        WHERE ${unchangedSince(seen)}`)
    }
  })
}

/**
 * A rename keeps the row and changes the name on it.
 *
 * THE ROW IS THE HISTORY. environments, runs, pull_requests, repository_setups,
 * the cost ledger and the load definitions all point at repositories.id, and
 * before this a rename went through rememberRepositories, whose upsert keys on
 * (org_id, full_name): the new name matched nothing, so it inserted a second
 * row, and the old row kept every environment and every verdict under a name
 * GitHub no longer serves. Nothing archived it and nothing pointed at it. The
 * next pull request on the renamed repository looked up the new name, found
 * the empty row, and started the product's record of that repository from
 * zero.
 *
 * The row is found by github_id first, which GitHub keeps stable across every
 * rename and transfer, and by the old full name when the row predates the id
 * being recorded. The lookup is inside the delivery's own account scope, so a
 * rename can only ever move a name within the organization the delivery is
 * about.
 *
 * Returns the outcome for the delivery log, or null when no row was found,
 * which the caller answers by recording the repository under its new name.
 *
 * ONE NAME PER ORGANIZATION IS A CONSTRAINT, and the rename has to respect it.
 * GitHub only allows a rename to a name nobody holds, but this table can still
 * hold the new name from a repository that was deleted or moved away under it
 * years ago, archived and never removed. Renaming onto it would violate the
 * unique constraint and the delivery would answer 500, and the
 * same 500 however often it is sent again. So when another row holds the new name, the
 * rename falls back to what it did before, one row per name with the old one
 * archived, and says so in the outcome. That loses the id continuity for that
 * one repository and keeps the delivery answerable, which is the right trade
 * for a case that needs a deleted repository's ghost to line up with a live
 * one's new name.
 */
async function renameRepository(
  pool: Pool,
  clock: Clock,
  login: string,
  orgId: string,
  repo: Repo,
  options: { previousFullName: string | null; seen?: string | null },
): Promise<string | null> {
  return pool.withGitHubAccount(login, async (db) => {
    const found = await db.execute<{ id: string; full_name: string }>(sql`
      SELECT id, full_name FROM repositories
      WHERE org_id = ${orgId}::uuid
        AND ${unchangedSince(options.seen ?? null)}
        AND (github_id = ${repo.id ?? null}
             OR (${options.previousFullName}::text IS NOT NULL
                 AND full_name = ${options.previousFullName}))
      ORDER BY (github_id = ${repo.id ?? null}) DESC NULLS LAST, archived_at NULLS FIRST
      LIMIT 1`)
    const row = found[0]
    if (!row) return null
    if (row.full_name === repo.full_name) {
      return `${repo.full_name} already carries that name`
    }

    const holder = await db.execute<{ id: string }>(sql`
      SELECT id FROM repositories
      WHERE org_id = ${orgId}::uuid AND full_name = ${repo.full_name} AND id <> ${row.id}::uuid`)
    if (holder.length > 0) {
      await db.execute(sql`
        INSERT INTO repositories (org_id, full_name, github_id, private, default_branch, archived_at, updated_at)
        VALUES (${orgId}::uuid, ${repo.full_name}, ${repo.id ?? null},
                ${repo.private ?? true}, ${repo.default_branch ?? 'main'}, NULL,
                ${clock.now().toISOString()})
        ON CONFLICT (org_id, full_name) DO UPDATE SET
          github_id = coalesce(EXCLUDED.github_id, repositories.github_id),
          private = EXCLUDED.private,
          default_branch = EXCLUDED.default_branch,
          archived_at = NULL,
          updated_at = ${clock.now().toISOString()}`)
      await db.execute(sql`
        UPDATE repositories
        SET archived_at = coalesce(archived_at, ${clock.now().toISOString()}),
            updated_at = ${clock.now().toISOString()}
        WHERE id = ${row.id}::uuid`)
      return (
        `${row.full_name} renamed to ${repo.full_name}, but a row already held that name, ` +
        `so the old row is archived and the new name starts a new record`
      )
    }

    await db.execute(sql`
      UPDATE repositories
      SET full_name = ${repo.full_name},
          github_id = coalesce(${repo.id ?? null}, github_id),
          private = ${repo.private ?? true},
          default_branch = ${repo.default_branch ?? 'main'},
          updated_at = ${clock.now().toISOString()}
      WHERE id = ${row.id}::uuid`)
    return `${row.full_name} renamed to ${repo.full_name}`
  })
}

/**
 * A transfer moves a repository between two GitHub owners, and here an owner
 * is a tenant.
 *
 * The row does NOT move with it, and that is a decision rather than a gap.
 * Every table that points at the repository carries its own org_id and its own
 * row-level policy, so moving repositories.org_id alone would leave the old
 * tenant's environments and verdicts joined to a repository they can no longer
 * see, and moving all of it would hand one customer another customer's run
 * history, cost ledger and captured messages because somebody on GitHub
 * pressed Transfer. The policies in 0013 refuse the cross-tenant write
 * outright: a delivery is scoped to one account and can write only that
 * account's rows. So the old owner keeps its history, archived, exactly as an
 * installation_repositories removal would leave it, and the new owner starts a
 * fresh record under its own tenant, exactly as a new repository would.
 *
 * WHAT MADE THIS A BUG rather than a design note. Before this, the transferred
 * action fell through to rememberRepositories under the NEW owner, after
 * rememberInstallation had created an organization and an installation row
 * for that owner from the delivery's installation id. GitHub sends this event
 * to the new owner's installation, so usually that owner does have the App,
 * but the handler never checked, and a delivery about an owner this control
 * plane had never seen would have minted a tenant for them and pointed the
 * delivery's installation id at it. The old row, meanwhile, was left live
 * under the old tenant, still named for a repository that had left.
 *
 * So the new owner is believed only when the installation the delivery names
 * is already recorded for that owner, which is exactly what the row-level
 * policy on github_installations lets the new owner's scope see. An owner
 * with no installation here gets nothing written for them; the delivery is
 * still handled, because the half that matters, archiving the old row, does
 * not depend on the new owner at all.
 */
async function transferRepository(
  pool: Pool,
  clock: Clock,
  input: {
    repo: Repo; installationId: number; newOwner: Account; oldOwner: string | null
    /** False when GitHub said the new owner's installation does not cover it. */
    covered?: boolean
  },
): Promise<string> {
  const { repo, newOwner, oldOwner } = input
  const parts: string[] = []
  const name = repo.full_name.slice(repo.full_name.indexOf('/') + 1)

  if (oldOwner) {
    // The old owner's scope, which can see the old owner's rows and nothing
    // else. The old name is reconstructed from the old owner and the
    // repository's name, because GitHub sends only the owner that changed.
    const archived = await pool.withGitHubAccount(oldOwner, async (db) => {
      const rows = await db.execute<{ id: string; full_name: string }>(sql`
        UPDATE repositories
        SET archived_at = coalesce(archived_at, ${clock.now().toISOString()}),
            updated_at = ${clock.now().toISOString()}
        WHERE ${isThisRepository(repo.id, `${oldOwner}/${name}`)}
        RETURNING id, full_name`)
      return rows.map((r) => r.full_name)
    })
    parts.push(
      archived.length > 0
        ? `${archived.join(', ')} archived under ${oldOwner}`
        : `${oldOwner} had no record of it`,
    )
  } else {
    parts.push('the delivery names no previous owner')
  }

  const known = await pool.withGitHubAccount(newOwner.login, async (db) => {
    const rows = await db.execute<{ org_id: string }>(sql`
      SELECT org_id FROM github_installations
      WHERE installation_id = ${input.installationId}
        AND lower(account_login) = ${newOwner.login.toLowerCase()}
        AND suspended_at IS NULL`)
    return rows[0]?.org_id ?? null
  })
  if (known && input.covered !== false) {
    await rememberRepositories(pool, clock, newOwner.login, known, [repo])
    parts.push(`${repo.full_name} recorded under ${newOwner.login}`)
  } else {
    parts.push(`${newOwner.login} has no installation here, so nothing was recorded for it`)
  }
  return parts.join('; ')
}

/**
 * Enqueues the setup pull request for each repository, on the delivery's own
 * account scope, and on a permission grant puts the refused ones back.
 *
 * Runs AFTER rememberRepositories on purpose: the enqueue joins the repository
 * rows, so a repository this delivery is the first to name has to exist before
 * it can be queued. An installation_repositories delivery that arrives before
 * the installation event therefore queues its repositories itself, and the
 * installation event that follows lands on the same rows and queues nothing
 * twice.
 */
async function requestSetupsFor(
  pool: Pool,
  clock: Clock,
  login: string,
  orgId: string,
  repos: Repo[],
  options: { retryRefused: boolean },
): Promise<{ queued: number; retried: number }> {
  const names = repos.map((r) => r?.full_name).filter((n): n is string => Boolean(n))
  if (names.length === 0 && !options.retryRefused) return { queued: 0, retried: 0 }
  return pool.withGitHubAccount(login, async (db) => ({
    queued: await requestSetups(db, clock, orgId, names),
    retried: options.retryRefused ? await retryRefusedSetups(db, clock, orgId) : 0,
  }))
}

/**
 * The row of one repository. By GitHub's id, and by name only when the row never
 * learned its id: a name in an old event can belong to another repository by now.
 */
function isThisRepository(id: number | undefined, fullName: string) {
  return sql`(github_id = ${id ?? null}::bigint
    OR (full_name = ${fullName} AND (github_id IS NULL OR ${id ?? null}::bigint IS NULL)))`
}

async function archiveRepositories(
  pool: Pool,
  clock: Clock,
  login: string,
  orgId: string,
  repos: Repo[],
  seen: string | null = null,
): Promise<void> {
  if (repos.length === 0) return
  await pool.withGitHubAccount(login, async (db) => {
    for (const repo of repos) {
      if (!repo?.full_name) continue
      await db.execute(sql`
        UPDATE repositories
        SET archived_at = coalesce(archived_at, ${clock.now().toISOString()}),
            updated_at = ${clock.now().toISOString()}
        WHERE org_id = ${orgId}::uuid AND ${isThisRepository(repo.id, repo.full_name)}
          AND ${unchangedSince(seen)}`)
    }
  })
}

/** Archives what left the installation, under the account it is recorded for here.
 *  False when it is not recorded, and then nothing of it is either. */
async function archiveUnder(
  pool: Pool, clock: Clock, login: string, installationId: number, repos: Repo[],
): Promise<boolean> {
  const orgId = await pool.withGitHubAccount(login, async (db) => {
    const rows = await db.execute<{ org_id: string }>(sql`
      SELECT org_id FROM github_installations
      WHERE installation_id = ${installationId} AND lower(account_login) = ${login.toLowerCase()}`)
    return rows[0]?.org_id ?? null
  })
  if (orgId === null) return false
  await archiveRepositories(pool, clock, login, orgId, repos)
  return true
}

/**
 * Gives the person who installed the App the organization it just created.
 *
 * THIS IS AN ORDERING FIX AND THE ORDERING IS THE COMMON ONE. Signing in and
 * installing the App are two events with no guaranteed order, and the flow the
 * product actually recommends puts them in the order this repairs: somebody
 * signs in, has no organization because nothing is installed yet, and follows
 * the button that installs it. Sign-in already handles installation-then-signin
 * because it reads the installation table on the way through. The reverse
 * arrived at a tenant that existed, that they administered, and that nothing
 * would ever attach them to, because the only writer of membership had already
 * run. They were left pressing a second sign-in to re-run an exchange they had
 * just completed, on a page that could not say why.
 *
 * So the late-created row resolves itself on creation rather than waiting for
 * an event that already fired.
 *
 * The three conditions, all required, none of them a guess. GitHub signed the
 * delivery. The delivery names the sender, and a user row already exists for
 * that GitHub id, which means this is somebody who has signed in here rather
 * than a stranger being given an account. And the role still comes from
 * GitHub through the same grantMembership the sign-in path uses, rather than
 * from a second membership writer with its own rules: two writers that agree
 * today are two writers that disagree after the next change to either.
 *
 * Returns the login it adopted, or null when there was nobody to adopt, which
 * is the ordinary case for an installation by somebody who has never signed in.
 */
async function adoptInstaller(
  pool: Pool,
  clock: Clock,
  github: GitHubClient | null,
  input: { orgId: string; account: Account; installationId: number; sender: Sender | undefined },
): Promise<string | null> {
  // No client configured means no way to ask GitHub for a role, and guessing
  // one is what the null answer from roleIn exists to prevent.
  if (!github) return null
  const senderId = input.sender?.id
  const senderLogin = input.sender?.login
  if (typeof senderId !== 'number' || typeof senderLogin !== 'string' || !senderLogin) return null

  const user = await pool.withoutTenant(
    async (db) => {
      const rows = await db.execute<{ id: string; name: string | null; github_login: string }>(sql`
        SELECT id, name, github_login FROM users WHERE github_id = ${senderId}`)
      return rows[0] ?? null
    },
    { githubIds: [senderId] },
  )
  // Nobody by that id has ever signed in. Nothing to attach, and inventing a
  // user row from a webhook is the thing the comment above refuses.
  if (!user) return null

  await grantMembership(pool, clock, github, {
    orgId: input.orgId,
    installationId: input.installationId,
    orgLogin: input.account.login,
    userId: user.id,
    login: senderLogin,
    label: user.name || user.github_login,
    personalAccount:
      input.account.type === 'User' &&
      input.account.login.toLowerCase() === senderLogin.toLowerCase(),
  })

  // The session they are holding right now, so the tab they left open on the
  // empty state becomes the organization without a second sign-in.
  //
  // Only a session that is in no organization. A session already inside a
  // tenant is somebody working, and moving it would take them out of the
  // organization they are looking at because a colleague installed the App
  // somewhere else. own_sessions is the policy that permits this: it is their
  // own session, and the tenant is one they now belong to.
  //
  // The organization may ask for company sign-in, so each way of signing in is put
  // to its policy, as it is when somebody opens an organization themselves. A
  // session whose way is unknown, refused or could not be checked stays outside.
  const allowed: string[] = []
  for (const method of ['github', 'email_link'] as const) {
    try {
      const decision = await decideSignIn({ orgId: input.orgId, userId: user.id, method }, 'switch')
      if (decision.orgId === input.orgId) allowed.push(method)
    } catch {
      // The person can still open the organization, which asks again.
    }
  }
  if (allowed.length === 0) return senderLogin

  await pool.withTenant({ orgId: input.orgId, userId: user.id }, async (db) => {
    // The lock an admin's sign-out takes first, so it is seen here or it sees this.
    await db.execute(sql`
      SELECT 1 FROM members WHERE org_id = ${input.orgId}::uuid AND user_id = ${user.id}::uuid FOR UPDATE`)
    await db.execute(sql`
      UPDATE sessions SET org_id = ${input.orgId}::uuid
      WHERE user_id = ${user.id}::uuid
        AND org_id IS NULL
        AND sign_in_method IN ${allowed}
        AND revoked_at IS NULL
        AND expires_at > ${clock.now().toISOString()}
        AND NOT EXISTS (SELECT 1 FROM members m
          WHERE m.org_id = ${input.orgId}::uuid AND m.user_id = sessions.user_id
            AND m.sessions_revoked_at >= sessions.created_at)`)
  })

  return senderLogin
}

export { verifySignature }
// Moved to src/slug.ts, which is what lets self serve signup derive the same
// slug from the same login without this file and auth/signin.ts importing each
// other. Re-exported here because that is where its callers and its tests have
// always looked for it.
export { slugFor }
