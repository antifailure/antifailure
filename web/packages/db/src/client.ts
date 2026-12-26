// The database connection, and the only way the application is allowed to use
// it.
//
// Every statement the application runs goes through withTenant. That is not a
// style preference. Row-level security keys off a session setting, and a
// setting is per connection, so a query that runs outside a transaction that
// set it either sees nothing or, on a pooled connection, sees whatever the
// previous borrower set. The second one is the dangerous case and it is silent,
// so the connection is never handed out raw: the only exported way to reach it
// carries the tenant with it.
//
// SET LOCAL rather than SET, so the setting is reverted when the transaction
// ends however it ends. A pooled connection returned with a tenant still set on
// it is a cross-tenant read waiting for the next borrower.

import postgres from 'postgres'
import { endLostTransactions } from './lost-connection.ts'
import { drizzle } from 'drizzle-orm/postgres-js'
import { sql as rawSql } from 'drizzle-orm'
import type { PostgresJsDatabase } from 'drizzle-orm/postgres-js'
import * as schema from './schema.ts'

export type Db = PostgresJsDatabase<typeof schema>

/** Who a transaction runs as. */
export interface Tenant {
  /** The organization every row must belong to. */
  orgId: string
  /** The acting user, when there is one. */
  userId?: string | null
}

export interface PoolOptions {
  url: string
  /** Connections per replica. PgBouncer sits in front in production, so this
   *  is the per-process ceiling rather than the database's. */
  max?: number
  /** Seconds a statement may run before the database cancels it. A control
   *  plane query that takes a minute has already failed the request. */
  statementTimeoutSeconds?: number
  /** Set by tests to keep the pool small and fail fast. */
  connectTimeoutSeconds?: number
  /**
   * Whether row-level security may apply to this connection. True everywhere
   * except the operator command, and it grants nothing: `row_security = off`
   * is not a privilege, and a role the policies already do not apply to is
   * unaffected by it.
   *
   * What it changes is the failure. A privileged tool that turns out to be
   * subject to the policies after all would UPDATE zero rows and report
   * success, which is precisely the failure 0007 was written about: a policy
   * does not raise on a statement that matches nothing. With this false,
   * Postgres raises instead, so a break-glass run by the wrong role says so
   * rather than looking like it worked.
   */
  rowSecurity?: boolean
  onNotice?: (notice: unknown) => void
}

/** What a transaction declares it is asking about, for the policies that key
 *  on a value the caller has to already hold. */
export interface UnscopedOptions {
  /** The hash of a session token, for resolving a cookie. */
  sessionHash?: Buffer
  /** The hash of an engine token, for resolving a bearer token. */
  engineTokenHash?: Buffer
  /** The hash of an email sign-in token, for issuing one and for redeeming
   *  the link it was sent in. */
  emailTokenHash?: Buffer
  /** GitHub numeric ids being upserted, so their rows can be read back. */
  githubIds?: number[]
  /** The user sign-in has just established, so their memberships can be read
   *  and written before any tenant is chosen. */
  signinUserId?: string
  /** The GitHub organization logins the user belongs to, so the installations
   *  for those organizations can be found. */
  githubLogins?: string[]
  /** The identifier in a single sign-on callback URL, for finding the
   *  connection an assertion or an authorization code belongs to. */
  ssoHandle?: string
  /** The Issuer of a provider-initiated assertion, which arrives with no URL
   *  to carry a handle. Separate from ssoHandle rather than sharing it: one
   *  setting compared against two columns means declaring either value
   *  silently matches on the other. */
  ssoEntityId?: string
  /** The email domain the sign-in page is asking about, so it can be told
   *  which identity provider to send the browser to. */
  ssoDomain?: string
  /** The state a browser is returning with, for the login it belongs to. */
  ssoState?: string
  /** The hash of a SCIM bearer token, for resolving a provisioning request. */
  scimTokenHash?: Buffer
  /** The hash of a device code, for a terminal polling its own login. It has
   *  no session and no tenant by definition, and it holds this. */
  deviceCodeHash?: Buffer
  /** The short code a person typed off a terminal, for the browser approving
   *  it. The row has no organization until that approval happens, so it cannot
   *  be reached by tenant. */
  deviceUserCode?: string
  /** The hash of an invitation token, for the person accepting it. They are
   *  signed in and belong to no organization yet, so the tenant is what the
   *  acceptance is establishing rather than something it can be scoped to. */
  invitationTokenHash?: Buffer
  /** The hash of a deletion export token, for downloading the export after the
   *  organization it belonged to has been purged. There is no membership left
   *  to authorise against, so the link is the authorisation. */
  deletionTokenHash?: Buffer
  /** The client_id of a registered MCP client, for reading its registration.
   *  A client belongs to no organization, so there is no tenant to scope by;
   *  what confines the read is that the caller already holds the value. */
  mcpClientId?: string
  /** The hash of an MCP authorization code, for minting it at the consent
   *  screen and redeeming it at the token endpoint. The redemption has no
   *  session and no tenant by definition and holds only this. */
  mcpCodeHash?: Buffer
  /** A presented MCP access token, isolated from engine bearer lookup. */
  mcpTokenHash?: Buffer
}

/** What a verified webhook delivery declares it is about. */
export interface GitHubAccountOptions {
  /** The account login out of a delivery whose signature has been checked. */
  login: string
}

/** What a verified delivery declares while it is being claimed and handled. */
export interface GitHubDeliveryOptions {
  /** GitHub's x-github-delivery header, which identifies one delivery and is
   *  stable across GitHub's own retries of it. */
  deliveryId: string
  /** The account login the verified payload named, when it named one. */
  login?: string | null
}

export interface Pool {
  /** Runs fn inside a transaction scoped to one tenant. */
  withTenant<T>(tenant: Tenant, fn: (db: Db) => Promise<T>, opts?: UnscopedOptions): Promise<T>
  /** Runs fn with no tenant set, for the statements that happen before one is
   *  known: resolving a session cookie, resolving an engine token, completing
   *  an OAuth exchange, and the four single sign-on and provisioning lookups
   *  that determine which organization a request concerns. Each is covered by
   *  a policy that does not depend on the tenant, and there are no others.
   *
   *  All but the OAuth handshake are covered by policies keyed on a value the
   *  caller declares here. That is what makes them safe: the connection can
   *  reach the one row the value names, and nothing else. Declaring a value it
   *  did not receive from a client returns nothing. */
  withoutTenant<T>(fn: (db: Db) => Promise<T>, opts?: UnscopedOptions): Promise<T>
  /**
   * Runs fn scoped to one GitHub account, for a webhook delivery.
   *
   * A delivery has no tenant: it may be the thing that CREATES one. So it
   * cannot use withTenant, and using withoutTenant would leave it able to reach
   * every row in the database. What it declares instead is the account the
   * verified payload named, and the policies in 0013 confine it to that
   * account's organization, installation and repositories.
   *
   * The login is lower-cased here rather than at each call site, because the
   * policies compare lower-cased and one caller forgetting would produce
   * statements that match nothing and raise nothing.
   */
  withGitHubAccount<T>(login: string, fn: (db: Db) => Promise<T>): Promise<T>
  /**
   * Runs fn scoped to one Stripe customer, for a billing webhook delivery.
   *
   * The same shape as withGitHubAccount and for the same reason: a delivery has
   * no tenant, so it cannot use withTenant, and withoutTenant would leave a
   * payment provider's callback able to reach every row in the database. What
   * it declares instead is the customer the verified payload named, and the
   * policies in 0020 confine it to that customer's organization, subscriptions,
   * invoices and delivery ledger.
   *
   * The customer identifier is opaque and is not a secret. What makes it
   * believable is the HMAC over the raw body, checked before this is called.
   */
  withStripeCustomer<T>(customerId: string, fn: (db: Db) => Promise<T>): Promise<T>
  /**
   * Runs fn scoped to one GitHub delivery, for claiming and closing it.
   *
   * Separate from withGitHubAccount because the claim happens BEFORE the
   * account is known, and has to happen for a delivery about an account this
   * installation has never heard of. Such a delivery has no account to key on,
   * so keying the ledger on the account would mean the one delivery most worth
   * recording is the one that cannot be recorded.
   *
   * The account is declared as well when the payload named one, so the same
   * transaction can write the delivery's own row and the rows it is about.
   */
  withGitHubDelivery<T>(
    delivery: GitHubDeliveryOptions,
    fn: (db: Db) => Promise<T>,
  ): Promise<T>
  /**
   * Runs fn scoped to one pull request generation, for the job reporting back.
   *
   * A job in the customer's CI has no session and no tenant. What it holds is
   * a credential this control plane issued for exactly one generation, and the
   * policy in 0021 lets the connection reach the row whose stored hash matches
   * the one declared here. So a leaked callback is good for one commit's
   * result until it expires, rather than for the table.
   */
  withPullRequestCallback<T>(hash: Buffer, fn: (db: Db) => Promise<T>): Promise<T>
  /**
   * Runs fn as this process's own housekeeping, for the sweepers.
   *
   * A sweeper has no tenant, and on a connection with none every policy in this
   * schema denies, so a DELETE or an UPDATE matches nothing and reports
   * success. Migration 0016 exists because sweepDeviceAuthorizations did
   * exactly that for the life of the process.
   *
   * What this declares is not a credential and does not widen anything by
   * itself: the policies that consult it also narrow the rows to work that is
   * already overdue, and they are SELECT only, so a sweeper reads which work is
   * due here and writes on a connection scoped to that work's own tenant. Every
   * other scope clears the setting, so a request that arrived from outside
   * cannot be running under it.
   */
  withSweeper<T>(fn: (db: Db) => Promise<T>): Promise<T>
  /**
   * Runs fn as antifailure_sweeper, to delete rows that are past their expiry.
   *
   * Called withSessionSweeper until engine_tokens needed the same treatment.
   * The role was never a sessions role: it is the role that deletes expired
   * rows on tables where no ordinary caller can reach them, and one table was
   * simply the only one that had asked for it yet. A name that says the table
   * makes the second caller look like a misuse of the first one's scope.
   *
   * Not withSweeper, which is a different mechanism for a different table.
   * That one declares a setting the policies on antifailure_app consult, and
   * those policies are SELECT only. Deleting a row needs a policy that permits
   * the delete, and on THESE tables such a policy on antifailure_app widens
   * every other one, which is the whole argument in 0024.
   *
   * Deleting an expired session belongs to no organization and no user, so no
   * policy on that table matched it, and it deleted nothing for as long as it
   * existed. Deleting an expired workflow identity is the same shape: the row
   * belongs to a tenant, but a sweep is nobody's request, so it arrives with
   * no tenant and every policy on engine_tokens denies. The fix could not be a
   * policy on antifailure_app in either case: permissive policies are OR'd, so
   * one naming no tenant widens every other policy on the table, and both a
   * session row and a token row name an organization.
   *
   * So the sweep enters a role of its own for one transaction. Policies are
   * attached to roles, so the ones admitting it do not join the OR for
   * ordinary requests. Inside here the role can reach expired rows on the two
   * tables 0024 and 0041 name, and can read a handful of their columns; it
   * holds nothing else in the database. See those two files for the whole
   * argument, including why the row restriction is the database's clock rather
   * than a value passed in from here.
   *
   * SET LOCAL, so the role is reverted when the transaction ends however it
   * ends. A pooled connection returned still acting as the sweeper is the same
   * class of bug as one returned with a tenant still set on it.
   */
  withExpirySweeper<T>(fn: (db: Db) => Promise<T>): Promise<T>
  /**
   * Runs fn as the audit stream forwarder, which reads across tenants.
   *
   * The only scope here other than withPlatformAdmin that does, and unlike that
   * one it declares a boolean rather than a credential, so the argument for why
   * it is safe has to be made rather than assumed. It is made in migration
   * 0043 and it is this: an operator who configures a SIEM has asked for every
   * organization's privileged actions in one stream, so there is no tenant to
   * scope the read to and the feature cannot exist without a policy that names
   * none. Postgres ORs permissive policies, so such a policy WIDENS the table
   * for whoever the predicate is true for, and what keeps that bounded is that
   * this is the only scope that sets `antifailure.audit_forwarder` and every
   * other scope in this file clears it by name.
   *
   * SELECT only on audit_entries, with writes confined to delivery bookkeeping.
   * The forwarder copies: 0002 already withholds UPDATE, DELETE and TRUNCATE on
   * audit_entries from this role, so a forwarder cannot amend the log it is
   * reading even if a policy said it could.
   *
   * NOT withSweeper, though the shape is identical. That declaration is set by
   * four sweeps that have no business reading an audit log, and reusing it to
   * save a setting would hand all four the whole audit trail of every tenant.
   */
  withAuditForwarder<T>(fn: (db: Db) => Promise<T>): Promise<T>
  /**
   * Runs fn as an operator, for the administrative portal.
   *
   * The only scope in this file that can read across tenants, and the shape is
   * the same as every other non-tenant scope here: it declares a value the
   * caller must ALREADY HOLD, and the policies in 0029 are keyed on that value.
   * What it declares is the hash of the operator's session cookie, so
   * current_admin_user() resolves to a row only for a connection physically
   * holding a live, unrevoked, unexpired operator session.
   *
   * That is what keeps the widening honest. Permissive policies are OR'd, so
   * every admin policy widens the SELECT on its table for whoever the predicate
   * is true for. A predicate that merely read a setting would be true for every
   * caller, because every caller can set a setting. Requiring the hash to match
   * a stored row makes it a credential rather than a claim, exactly as
   * resolve_by_token does for a product session.
   *
   * Passing a hash that names no session is not an error and not an escalation:
   * every policy evaluates false and the transaction sees an empty database.
   */
  withPlatformAdmin<T>(sessionHash: Buffer, fn: (db: Db) => Promise<T>): Promise<T>
  /**
   * Runs fn for an operator sign-in attempt, which has no session yet.
   *
   * The bootstrapping case, and the same one resolve_by_token solves for
   * product sessions: the password has to be checked against a row that has to
   * be found first, on a connection that by definition holds no session. So it
   * declares the email being asked about, and the policy returns that operator
   * and no other.
   *
   * The row carries a scrypt hash and its salt, which are not credentials:
   * verifying a password requires the password. What declaring the email buys
   * is that a connection cannot ENUMERATE the operators, only confirm the one
   * it already named.
   *
   * This scope can also append to the operator audit chain, and nothing else,
   * because a failed sign-in has no session and is the line most worth having.
   */
  withAdminSignin<T>(email: string, fn: (db: Db) => Promise<T>): Promise<T>
  /** The raw client, for migrations and tests only. */
  sql: postgres.Sql
  close(): Promise<void>
}

export function createPool(options: PoolOptions): Pool {
  const sql = endLostTransactions(postgres(options.url, {
    max: options.max ?? 10,
    connect_timeout: options.connectTimeoutSeconds ?? 10,
    idle_timeout: 30,
    // Notices are dropped rather than logged, because a notice quotes the
    // statement that produced it and statements here carry session tokens.
    onnotice: options.onNotice ?? (() => {}),
    prepare: false, // PgBouncer in transaction mode cannot carry prepared statements.
  }))

  const root = drizzle(sql, { schema })
  const statementTimeout = (options.statementTimeoutSeconds ?? 15) * 1000

  // Settings are applied with set_config rather than SET LOCAL because
  // set_config takes the name and the value as bind parameters. SET LOCAL
  // would need both spliced into the statement text, and one of these values
  // is an identifier that arrived in a request.
  //
  // The third argument, true, is what makes it local to the transaction. A
  // setting left on a pooled connection is read by whoever borrows it next,
  // which is a cross-tenant read that no test would ever catch because it
  // depends on pool scheduling.
  async function scoped<T>(
    settings: Record<string, string>,
    fn: (db: Db) => Promise<T>,
  ): Promise<T> {
    const all: Record<string, string> = {
      // Clear the MCP lookup scopes for every entry point, including webhook
      // and operator paths. The caller's own settings replace these defaults.
      'antifailure.mcp_client_id': '',
      'antifailure.mcp_code_hash': '',
      'antifailure.mcp_token_hash': '',
      statement_timeout: String(statementTimeout),
      ...(options.rowSecurity === false ? { row_security: 'off' } : {}),
      ...settings,
    }
    // In one statement. A trip to the database for each of them was over forty
    // before the first question, with the connection held the whole time.
    const setAll = rawSql.join(
      Object.entries(all).map(([key, value]) => rawSql`set_config(${key}, ${value}, true)`),
      rawSql`, `,
    )
    return root.transaction(async (tx) => {
      await tx.execute(rawSql`SELECT ${setAll}`)
      return fn(tx as unknown as Db)
    })
  }

  return {
    sql,
    withTenant(tenant, fn, opts) {
      if (!tenant.orgId) {
        // An empty setting would make every policy deny, which reads as an
        // empty database rather than as a bug. Failing here names the mistake.
        throw new Error('withTenant needs an organization; use withoutTenant if there is none')
      }
      return scoped(
        {
          'antifailure.org_id': tenant.orgId,
          'antifailure.user_id': tenant.userId ?? '',
          // Cleared rather than left alone. Every setting here is transaction
          // local and reverts on its own; clearing it makes the invariant
          // checkable by reading this function instead of trusting callers.
          'antifailure.session_hash': '',
          'antifailure.engine_token_hash': '',
          'antifailure.email_token_hash': '',
          'antifailure.github_ids': (opts?.githubIds ?? []).join(','),
          'antifailure.signin_user_id': opts?.signinUserId ?? '',
          'antifailure.github_logins': (opts?.githubLogins ?? []).join(','),
          // Cleared for the same reason as the two above. Every one of these
          // is a policy that returns a row without consulting the tenant, so a
          // transaction that has a tenant has no business declaring one.
          'antifailure.sso_handle': '',
          'antifailure.sso_entity_id': '',
          'antifailure.sso_domain': '',
          'antifailure.sso_state': '',
          'antifailure.scim_token_hash': '',
          'antifailure.device_code_hash': '',
          'antifailure.device_user_code': '',
          'antifailure.github_account': '',
          'antifailure.stripe_customer': '',
          // Cleared for the same reason as every setting above it. Both name a
          // row that has no tenant by definition, so a transaction that has one
          // has no business declaring either.
          'antifailure.invitation_token_hash': '',
          'antifailure.deletion_token_hash': '',
          // Cleared for the same reason. An MCP client belongs to no
          // organization and an authorization code has none until it is
          // redeemed, so a transaction that declares a tenant, an account, a
          // customer or a delivery has no business declaring either.
          'antifailure.mcp_client_id': '',
          'antifailure.mcp_code_hash': opts?.mcpCodeHash?.toString('hex') ?? '',
          'antifailure.github_delivery': '',
          'antifailure.pr_callback_hash': '',
          'antifailure.sweeper': '',
          'antifailure.audit_forwarder': '',
          // Cleared for the same reason as every setting above it, and this pair
          // matters more than most: the policies they key are the only ones in the
          // schema that read ACROSS tenants.
          //
          // Transaction locality already makes these empty on entry, so these
          // two lines are not what keeps the scope safe today. They are here so
          // the invariant is checkable by READING this function, which is the
          // reason given at the top of the file for writing every other setting
          // out longhand too. admin.test.ts checks the source for exactly that
          // and fails when a scope does not name both.
          'antifailure.admin_session_hash': '',
          'antifailure.admin_email': '',
        },
        fn,
      )
    },
    withoutTenant(fn, opts) {
      return scoped(
        {
          'antifailure.org_id': '',
          'antifailure.user_id': '',
          'antifailure.session_hash': opts?.sessionHash ? opts.sessionHash.toString('hex') : '',
          'antifailure.engine_token_hash': opts?.engineTokenHash
            ? opts.engineTokenHash.toString('hex')
            : '',
          'antifailure.email_token_hash': opts?.emailTokenHash
            ? opts.emailTokenHash.toString('hex')
            : '',
          'antifailure.github_ids': (opts?.githubIds ?? []).join(','),
          'antifailure.signin_user_id': opts?.signinUserId ?? '',
          'antifailure.github_logins': (opts?.githubLogins ?? []).join(','),
          'antifailure.sso_handle': opts?.ssoHandle ?? '',
          'antifailure.sso_entity_id': opts?.ssoEntityId ?? '',
          'antifailure.sso_domain': opts?.ssoDomain ?? '',
          'antifailure.sso_state': opts?.ssoState ?? '',
          'antifailure.scim_token_hash': opts?.scimTokenHash
            ? opts.scimTokenHash.toString('hex')
            : '',
          'antifailure.device_code_hash': opts?.deviceCodeHash
            ? opts.deviceCodeHash.toString('hex')
            : '',
          'antifailure.device_user_code': opts?.deviceUserCode ?? '',
          'antifailure.github_account': '',
          'antifailure.stripe_customer': '',
          'antifailure.invitation_token_hash': opts?.invitationTokenHash
            ? opts.invitationTokenHash.toString('hex')
            : '',
          'antifailure.deletion_token_hash': opts?.deletionTokenHash
            ? opts.deletionTokenHash.toString('hex')
            : '',
          'antifailure.mcp_client_id': opts?.mcpClientId ?? '',
          'antifailure.mcp_token_hash': opts?.mcpTokenHash?.toString('hex') ?? '',
          'antifailure.mcp_code_hash': opts?.mcpCodeHash
            ? opts.mcpCodeHash.toString('hex')
            : '',
          'antifailure.github_delivery': '',
          'antifailure.pr_callback_hash': '',
          'antifailure.sweeper': '',
          'antifailure.audit_forwarder': '',
          // Cleared for the same reason as every setting above it, and this pair
          // matters more than most: the policies they key are the only ones in the
          // schema that read ACROSS tenants.
          //
          // Transaction locality already makes these empty on entry, so these
          // two lines are not what keeps the scope safe today. They are here so
          // the invariant is checkable by READING this function, which is the
          // reason given at the top of the file for writing every other setting
          // out longhand too. admin.test.ts checks the source for exactly that
          // and fails when a scope does not name both.
          'antifailure.admin_session_hash': '',
          'antifailure.admin_email': '',
        },
        fn,
      )
    },
    withGitHubAccount(login, fn) {
      const account = login.trim().toLowerCase()
      if (!account) {
        // An empty setting makes every policy deny, which reads as an empty
        // database rather than as a bug. Naming it here is the difference
        // between a webhook that silently writes nothing and one that says why.
        throw new Error('withGitHubAccount needs an account login')
      }
      return scoped(
        {
          'antifailure.org_id': '',
          'antifailure.user_id': '',
          'antifailure.session_hash': '',
          'antifailure.engine_token_hash': '',
          'antifailure.github_ids': '',
          'antifailure.signin_user_id': '',
          'antifailure.github_logins': '',
          'antifailure.device_code_hash': '',
          'antifailure.device_user_code': '',
          'antifailure.github_account': account,
          'antifailure.stripe_customer': '',
          'antifailure.invitation_token_hash': '',
          'antifailure.deletion_token_hash': '',
          'antifailure.mcp_client_id': '',
          'antifailure.mcp_code_hash': '',
          'antifailure.github_delivery': '',
          'antifailure.pr_callback_hash': '',
          'antifailure.sweeper': '',
          'antifailure.audit_forwarder': '',
          // Cleared for the same reason as every setting above it, and this pair
          // matters more than most: the policies they key are the only ones in the
          // schema that read ACROSS tenants.
          //
          // Transaction locality already makes these empty on entry, so these
          // two lines are not what keeps the scope safe today. They are here so
          // the invariant is checkable by READING this function, which is the
          // reason given at the top of the file for writing every other setting
          // out longhand too. admin.test.ts checks the source for exactly that
          // and fails when a scope does not name both.
          'antifailure.admin_session_hash': '',
          'antifailure.admin_email': '',
        },
        fn,
      )
    },
    withStripeCustomer(customerId, fn) {
      const customer = customerId.trim()
      if (!customer) {
        // An empty setting makes every policy deny, which reads as an empty
        // database rather than as a bug. Naming it here is the difference
        // between a delivery that silently writes nothing and one that says why.
        throw new Error('withStripeCustomer needs a customer identifier')
      }
      return scoped(
        {
          'antifailure.org_id': '',
          'antifailure.user_id': '',
          'antifailure.session_hash': '',
          'antifailure.engine_token_hash': '',
          'antifailure.github_ids': '',
          'antifailure.signin_user_id': '',
          'antifailure.github_logins': '',
          'antifailure.device_code_hash': '',
          'antifailure.device_user_code': '',
          'antifailure.github_account': '',
          'antifailure.stripe_customer': customer,
          'antifailure.invitation_token_hash': '',
          'antifailure.deletion_token_hash': '',
          'antifailure.mcp_client_id': '',
          'antifailure.mcp_code_hash': '',
          'antifailure.github_delivery': '',
          'antifailure.pr_callback_hash': '',
          'antifailure.sweeper': '',
          'antifailure.audit_forwarder': '',
          // Cleared for the same reason as every setting above it, and this pair
          // matters more than most: the policies they key are the only ones in the
          // schema that read ACROSS tenants.
          //
          // Transaction locality already makes these empty on entry, so these
          // two lines are not what keeps the scope safe today. They are here so
          // the invariant is checkable by READING this function, which is the
          // reason given at the top of the file for writing every other setting
          // out longhand too. admin.test.ts checks the source for exactly that
          // and fails when a scope does not name both.
          'antifailure.admin_session_hash': '',
          'antifailure.admin_email': '',
        },
        fn,
      )
    },
    withGitHubDelivery(delivery, fn) {
      const id = delivery.deliveryId.trim()
      if (!id) {
        // An empty setting makes the policy deny, which reads as a delivery
        // that was already handled rather than as a bug, and a delivery read
        // as already handled is a delivery silently dropped.
        throw new Error('withGitHubDelivery needs a delivery identifier')
      }
      return scoped(
        {
          'antifailure.org_id': '',
          'antifailure.user_id': '',
          'antifailure.session_hash': '',
          'antifailure.engine_token_hash': '',
          'antifailure.github_ids': '',
          'antifailure.signin_user_id': '',
          'antifailure.github_logins': '',
          'antifailure.device_code_hash': '',
          'antifailure.device_user_code': '',
          'antifailure.github_account': (delivery.login ?? '').trim().toLowerCase(),
          'antifailure.stripe_customer': '',
          'antifailure.github_delivery': id,
          'antifailure.pr_callback_hash': '',
          'antifailure.sweeper': '',
          'antifailure.audit_forwarder': '',
          // Cleared for the same reason as every setting above it, and this pair
          // matters more than most: the policies they key are the only ones in the
          // schema that read ACROSS tenants.
          //
          // Transaction locality already makes these empty on entry, so these
          // two lines are not what keeps the scope safe today. They are here so
          // the invariant is checkable by READING this function, which is the
          // reason given at the top of the file for writing every other setting
          // out longhand too. admin.test.ts checks the source for exactly that
          // and fails when a scope does not name both.
          'antifailure.admin_session_hash': '',
          'antifailure.admin_email': '',
        },
        fn,
      )
    },
    withPullRequestCallback(hash, fn) {
      if (!hash || hash.length === 0) {
        throw new Error('withPullRequestCallback needs the hash of a callback credential')
      }
      return scoped(
        {
          'antifailure.org_id': '',
          'antifailure.user_id': '',
          'antifailure.session_hash': '',
          'antifailure.engine_token_hash': '',
          'antifailure.github_ids': '',
          'antifailure.signin_user_id': '',
          'antifailure.github_logins': '',
          'antifailure.device_code_hash': '',
          'antifailure.device_user_code': '',
          'antifailure.github_account': '',
          'antifailure.stripe_customer': '',
          'antifailure.github_delivery': '',
          'antifailure.pr_callback_hash': hash.toString('hex'),
          'antifailure.sweeper': '',
          'antifailure.audit_forwarder': '',
          // Cleared for the same reason as every setting above it, and this pair
          // matters more than most: the policies they key are the only ones in the
          // schema that read ACROSS tenants.
          //
          // Transaction locality already makes these empty on entry, so these
          // two lines are not what keeps the scope safe today. They are here so
          // the invariant is checkable by READING this function, which is the
          // reason given at the top of the file for writing every other setting
          // out longhand too. admin.test.ts checks the source for exactly that
          // and fails when a scope does not name both.
          'antifailure.admin_session_hash': '',
          'antifailure.admin_email': '',
        },
        fn,
      )
    },
    withSweeper(fn) {
      return scoped(
        {
          'antifailure.org_id': '',
          'antifailure.user_id': '',
          'antifailure.session_hash': '',
          'antifailure.engine_token_hash': '',
          'antifailure.github_ids': '',
          'antifailure.signin_user_id': '',
          'antifailure.github_logins': '',
          'antifailure.device_code_hash': '',
          'antifailure.device_user_code': '',
          'antifailure.github_account': '',
          'antifailure.stripe_customer': '',
          'antifailure.github_delivery': '',
          'antifailure.pr_callback_hash': '',
          'antifailure.sweeper': 'on',
          'antifailure.audit_forwarder': '',
          // Cleared for the same reason as every setting above it, and this pair
          // matters more than most: the policies they key are the only ones in the
          // schema that read ACROSS tenants.
          //
          // Transaction locality already makes these empty on entry, so these
          // two lines are not what keeps the scope safe today. They are here so
          // the invariant is checkable by READING this function, which is the
          // reason given at the top of the file for writing every other setting
          // out longhand too. admin.test.ts checks the source for exactly that
          // and fails when a scope does not name both.
          'antifailure.admin_session_hash': '',
          'antifailure.admin_email': '',
        },
        fn,
      )
    },
    withAuditForwarder(fn) {
      return scoped(
        {
          'antifailure.org_id': '',
          'antifailure.user_id': '',
          'antifailure.session_hash': '',
          'antifailure.engine_token_hash': '',
          'antifailure.github_ids': '',
          'antifailure.signin_user_id': '',
          'antifailure.github_logins': '',
          'antifailure.device_code_hash': '',
          'antifailure.device_user_code': '',
          'antifailure.github_account': '',
          'antifailure.stripe_customer': '',
          'antifailure.github_delivery': '',
          'antifailure.pr_callback_hash': '',
          // Cleared, not shared. The sweeps that enter withSweeper have no
          // business reading an audit log, and a declaration that two callers
          // set is a declaration that grants more than the one that asked for
          // it. See migration 0043.
          'antifailure.sweeper': '',
          'antifailure.audit_forwarder': 'on',
          'antifailure.admin_session_hash': '',
          'antifailure.admin_email': '',
        },
        fn,
      )
    },
    withPlatformAdmin(sessionHash, fn) {
      if (!sessionHash || sessionHash.length === 0) {
        // An empty setting makes every admin policy deny, which reads as a
        // platform with no tenants on it rather than as a bug. Naming it here
        // is the difference between a portal that shows an empty table and one
        // that says why it is empty.
        throw new Error('withPlatformAdmin needs the hash of an operator session')
      }
      return scoped(
        {
          'antifailure.org_id': '',
          'antifailure.user_id': '',
          'antifailure.session_hash': '',
          'antifailure.engine_token_hash': '',
          'antifailure.github_ids': '',
          'antifailure.signin_user_id': '',
          'antifailure.github_logins': '',
          'antifailure.device_code_hash': '',
          'antifailure.device_user_code': '',
          'antifailure.github_account': '',
          'antifailure.stripe_customer': '',
          'antifailure.github_delivery': '',
          'antifailure.pr_callback_hash': '',
          'antifailure.sweeper': '',
          'antifailure.audit_forwarder': '',
          'antifailure.admin_session_hash': sessionHash.toString('hex'),
          // Cleared even here. This scope resolves an operator by their live
          // session, never by the email somebody typed, and leaving the sign-in
          // setting on would mean an authenticated transaction could still
          // reach the one row that path is allowed to read.
          'antifailure.admin_email': '',
        },
        fn,
      )
    },
    withAdminSignin(email, fn) {
      const address = email.trim().toLowerCase()
      if (!address) {
        throw new Error('withAdminSignin needs an email address')
      }
      return scoped(
        {
          'antifailure.org_id': '',
          'antifailure.user_id': '',
          'antifailure.session_hash': '',
          'antifailure.engine_token_hash': '',
          'antifailure.github_ids': '',
          'antifailure.signin_user_id': '',
          'antifailure.github_logins': '',
          'antifailure.device_code_hash': '',
          'antifailure.device_user_code': '',
          'antifailure.github_account': '',
          'antifailure.stripe_customer': '',
          'antifailure.github_delivery': '',
          'antifailure.pr_callback_hash': '',
          'antifailure.sweeper': '',
          'antifailure.audit_forwarder': '',
          // Lower-cased here rather than at the call site, for the reason
          // withGitHubAccount gives: the column is lower-cased by a CHECK
          // constraint, and one caller forgetting would produce a statement
          // that matches nothing and raises nothing, which reads as a wrong
          // password rather than as a bug.
          'antifailure.admin_session_hash': '',
          'antifailure.admin_email': address,
        },
        fn,
      )
    },
    withExpirySweeper(fn) {
      return scoped(
        {
          'antifailure.org_id': '',
          'antifailure.user_id': '',
          'antifailure.session_hash': '',
          'antifailure.engine_token_hash': '',
          'antifailure.email_token_hash': '',
          'antifailure.github_ids': '',
          'antifailure.signin_user_id': '',
          'antifailure.github_logins': '',
          'antifailure.sso_handle': '',
          'antifailure.sso_entity_id': '',
          'antifailure.sso_domain': '',
          'antifailure.sso_state': '',
          'antifailure.scim_token_hash': '',
          'antifailure.device_code_hash': '',
          'antifailure.device_user_code': '',
          'antifailure.github_account': '',
          'antifailure.stripe_customer': '',
          'antifailure.github_delivery': '',
          'antifailure.pr_callback_hash': '',
          'antifailure.sweeper': '',
          'antifailure.audit_forwarder': '',
          'antifailure.invitation_token_hash': '',
          'antifailure.deletion_token_hash': '',
          'antifailure.mcp_client_id': '',
          'antifailure.mcp_code_hash': '',
          // The two operator settings, cleared here like everywhere else. This
          // scope arrived from main while the operator boundary was still on a
          // branch, so it was the one scope in this file that did not name
          // them, and a pooled connection borrowed straight after an operator
          // request would have entered the sweeper still carrying a live
          // session hash. The source check in test/admin.test.ts counts the
          // scopes and found it.
          'antifailure.admin_session_hash': '',
          'antifailure.admin_email': '',
          // Last, and through set_config for the same reason as everything
          // else here: SET LOCAL ROLE would need the identifier spliced into
          // the statement text. Every setting above is cleared first so that
          // the sweeper cannot be handed a tenant it has no policy for and no
          // business carrying.
          role: 'antifailure_sweeper',
        },
        fn,
      )
    },
    async close() {
      await sql.end({ timeout: 5 })
    },
  }
}
