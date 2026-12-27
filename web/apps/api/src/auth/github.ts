// GitHub, behind an interface, so that the sign-in flow can be tested.
//
// The interface is narrow on purpose: one call per question the application
// asks, each returning exactly what the application stores. A wider one would
// tempt callers into passing GitHub's
// response shape around, and then the fake has to reproduce GitHub's response
// shape rather than its behaviour, which is how a fake stops being worth
// anything.

export interface GitHubUser {
  id: number
  login: string
  email: string
  name: string | null
  avatarUrl: string | null
}

export interface GitHubOrg {
  id: number
  login: string
}

export interface GitHubInstallation {
  id: number
  accountLogin: string
  accountType: 'Organization' | 'User'
}

/** One installation as GitHub reports it for a repository, with what that
 *  installation was actually granted rather than what the App asked for. */
export interface InstalledOn {
  id: number
  /** GitHub's own map, `{ actions: 'write', contents: 'read', ... }`. A
   *  permission the installation does not hold is absent rather than 'none'. */
  permissions: Record<string, string>
}

/**
 * The states a dispatch can be refused in, which GitHub's status codes do not
 * separate.
 *
 * Measured against the real API on 2026-08-31, with two installations of the
 * same App on the same public repository, one holding `actions: write` and one
 * holding no actions permission at all:
 *
 *   403 Resource not accessible by integration   no `actions: write`
 *   403 Resource not accessible by integration   App not installed on the repo
 *   404 Not Found                                no workflow file of that name
 *   404 Not Found                                no repository of that name
 *   422 No ref found for: X                      the branch does not exist
 *   422 Workflow does not have ... trigger       no workflow_dispatch
 *   422 Unexpected inputs provided: [...]        the inputs are not declared
 *
 * Two things follow, and both were previously written down the other way
 * round. A missing permission is a 403 and not a 404, so the documentation
 * saying all three 403 causes "answer 404" was wrong. And the permission is
 * checked BEFORE the workflow file is looked for, so a 403 hides whether the
 * file is even there: fixing the permission can reveal a second failure.
 *
 * Which is why nothing here infers a cause from a status code. The 403 and 404
 * cases are settled by asking GitHub the two questions it will answer plainly,
 * and only the 422 cases are read from the response, because what a file
 * triggers on and what inputs it declares are inside the file.
 */
export type DispatchCause =
  | 'no-app-configured'
  | 'app-not-installed'
  | 'repository-not-visible'
  | 'permission-missing'
  | 'workflow-missing'
  | 'branch-missing'
  | 'trigger-missing'
  | 'inputs-refused'
  | 'github-refused'

/**
 * Every workflow_dispatch input this control plane sends to a customer's workflow.
 *
 * GitHub refuses the whole dispatch when the file does not declare one of them. So
 * `dispatch` takes no other name, the refusal below names all of these, and
 * tools/actioncheck compares this list with the inputs of
 * examples/github-workflow.yml and of this repository's own workflow file.
 */
export const DISPATCH_INPUTS = [
  'command', 'workflows', 'duration', 'scale', 'seed', 'concurrency', 'run_id',
] as const

export type DispatchInputs = { [name in (typeof DISPATCH_INPUTS)[number]]?: string }

export interface DispatchBlocker {
  /** Which state this is. Tests assert the cause and not the sentence, so that
   *  rewording a message cannot quietly turn a behaviour test into a spelling
   *  check. */
  cause: DispatchCause
  /** What is wrong and what to do about it, for the person in the console. */
  message: string
}

interface Subject {
  repository: string
  workflow: string
  ref?: string
}

/**
 * One sentence naming the state, one naming the remedy, and no status code.
 *
 * Written once and used from both directions: the console asks for this before
 * anybody presses a button, and a refused dispatch throws it afterwards. Two
 * copies would drift, and the version a person meets on the failure path is
 * the one that would have gone stale.
 */
export function blockerFor(cause: DispatchCause, s: Subject, said = ''): DispatchBlocker {
  const owner = s.repository.split('/')[0] ?? s.repository
  const messages: Record<DispatchCause, string> = {
    'no-app-configured':
      'This control plane has no GitHub App configured, so it cannot ask GitHub to run ' +
      'anything. Set AF_GITHUB_APP_ID, AF_GITHUB_APP_PRIVATE_KEY and ' +
      'AF_GITHUB_APP_WEBHOOK_SECRET on the control plane and restart it.',
    'app-not-installed':
      `The Antifailure GitHub App is not installed on ${s.repository}. Add that repository ` +
      `to the App's installation in the ${owner} organization on GitHub, under Settings, ` +
      `then GitHub Apps, then Antifailure, then Configure.`,
    'repository-not-visible':
      `GitHub will not show this App a repository named ${s.repository}. Either the owner ` +
      `or the name is wrong, or the repository is private and has not been added to the ` +
      `App's installation.`,
    'permission-missing':
      `The Antifailure GitHub App is installed on ${s.repository} but was not granted ` +
      `Actions write, and starting a workflow run needs it. An owner of the ${owner} ` +
      `organization has to approve that permission on GitHub, under Settings, then ` +
      `GitHub Apps, then Antifailure. Nothing in this console can grant it.`,
    'workflow-missing':
      `${s.repository} has no workflow file at .github/workflows/${s.workflow} on its ` +
      `default branch. Copy examples/github-workflow.yml there and commit it to the ` +
      `default branch, which is where GitHub reads it from even for a run on another one.`,
    'branch-missing':
      `${s.repository} has no branch named ${s.ref ?? 'the one asked for'}. Push it first, ` +
      `or leave the branch empty to use the repository's default branch.`,
    'trigger-missing':
      `${s.workflow} in ${s.repository} does not accept being started from outside. Add a ` +
      `workflow_dispatch trigger to the copy on the default branch: GitHub reads the ` +
      `trigger list from the default branch, so adding it on ${s.ref ?? 'a feature branch'} ` +
      `alone changes nothing.`,
    'inputs-refused':
      `${s.workflow} in ${s.repository} does not declare every input this console sends. Its ` +
      `workflow_dispatch block needs inputs named ${DISPATCH_INPUTS.slice(0, -1).join(', ')} and ` +
      `${DISPATCH_INPUTS.at(-1)}. examples/github-workflow.yml declares all of them. Copy its ` +
      `workflow_dispatch block over.`,
    'github-refused':
      `GitHub would not start ${s.workflow} in ${s.repository}` +
      (said ? `, and gave the reason as: ${said}` : '') +
      `. The App is installed on the repository with Actions write and the workflow file ` +
      `is there, so this is not a setting in this console.`,
  }
  return { cause, message: messages[cause] }
}

export interface GitHubClient {
  /** Where to send the browser to start the exchange. */
  authorizeUrl(state: string): string
  /** Trades the callback code for a user. Throws if the code is not valid. */
  exchangeCode(code: string): Promise<{ user: GitHubUser; accessToken: string }>
  /** The organizations the user belongs to, for membership sync. */
  organizationsFor(accessToken: string): Promise<GitHubOrg[]>
  /** Everyone in an organization, with the role GitHub reports. */
  membersOf(
    installationId: number,
    orgLogin: string,
  ): Promise<{ user: GitHubUser; role: 'admin' | 'member' }[]>
  /**
   * The role GitHub reports for one person in one organization.
   *
   * Null means "could not be established", which is deliberately not the same
   * answer as "member". Sign-in leans on the difference: it writes `member` for
   * somebody who has no membership row yet, and leaves an existing role exactly
   * as it was when this returns null, so a rate limit cannot demote an
   * administrator out of their own organization.
   */
  roleIn(
    installationId: number,
    orgLogin: string,
    login: string,
  ): Promise<'admin' | 'member' | null>
  /**
   * Asks a workflow in the customer's repository to run.
   *
   * This is the whole of how the control plane acts. It does not bring an
   * environment up, start an agent, or drive load: the engine does all of that
   * inside the customer's own CI, where their database and their secrets
   * already are. Running it here would mean a snapshot of their production
   * shape crossing into this service, which is the one thing the architecture
   * refuses.
   *
   * `repository` is the full name, `owner/name`, because that is what the
   * repositories table stores and splitting it at the call site is one more
   * place to get it wrong. `ref` is a branch or a tag, not a commit: GitHub
   * refuses a SHA here.
   */
  dispatchWorkflow(
    installationId: number,
    repository: string,
    workflow: string,
    ref: string,
    inputs: Record<string, string>,
    signal?: AbortSignal,
  ): Promise<void>
  /**
   * What would stop a dispatch, asked before anybody presses anything.
   *
   * The console calls this when a repository is chosen, because the failure it
   * replaces was discovered at the worst possible moment: a person filled in a
   * form, pressed a button, and only then learned that the integration could
   * not do the thing at all. None of the four states it finds is caused by
   * anything in the form, and every one of them was already true when the page
   * loaded.
   *
   * Null means nothing GitHub will answer says a dispatch would fail. It is
   * not a promise that one will succeed: whether a workflow declares
   * `workflow_dispatch` and which inputs it takes are inside the file, and
   * reading them would mean parsing somebody's YAML to guess at an answer the
   * dispatch itself gives exactly.
   *
   * `ref` is optional because the console asks this while the branch box is
   * still being typed in, and a lookup per keystroke would be a lot of
   * requests to answer a question the person has not finished asking.
   */
  dispatchBlocker(
    installationId: number,
    repository: string,
    workflow: string,
    ref?: string,
    signal?: AbortSignal,
  ): Promise<DispatchBlocker | null>
  /**
   * Uninstalls the App from an account, for an organization that is being
   * deleted.
   *
   * `removed` false means GitHub had no such installation, which is success
   * rather than failure: a deletion that is re-entered reaches this twice.
   * The refusal that matters is a throw, and it stops the deletion rather than
   * letting it purge an organization whose App is still installed and still
   * able to dispatch workflows.
   *
   * Returns `configured: false` when no GitHub App is set up at all, which is
   * the ordinary self-hosted case. The caller records that it did not call
   * GitHub rather than recording that GitHub said no.
   */
  revokeInstallation(installationId: number): Promise<{ configured: boolean; removed: boolean }>

  /**
   * Withdraws the OAuth authorization a person granted moments ago.
   *
   * Called on one path only: a sign-in that was refused after the code was
   * already exchanged. Being refused at the callback means the visitor has
   * already pressed Authorize on a third party application, and the grant
   * outlives the refusal unless somebody takes it back. Nobody should have to
   * go to their GitHub settings to undo an authorization the product accepted
   * and then declined to honour.
   *
   * DELETE /applications/{client_id}/grant, authenticated with the OAuth
   * app's own client id and secret rather than with the token: this deletes
   * the grant and every token issued under it, which revoking the token alone
   * does not.
   *
   * Returns whether the grant is actually gone. False is a normal answer, not
   * an error: GitHub may be unreachable, and a refusal must not fail because
   * the tidying up did.
   */
  revokeAuthorization(accessToken: string): Promise<{ revoked: boolean }>
}

export interface GitHubConfig {
  clientId: string
  clientSecret: string
  redirectUri: string
  apiBase?: string
  webBase?: string
  /** Mints installation tokens, and removes installations. Absent when no
   *  GitHub App is configured, and membersOf says so rather than returning an
   *  empty list. */
  installationTokens?: {
    for(installationId: number, signal?: AbortSignal): Promise<string>
    /**
     * The installation covering a repository, or null when the App is not
     * installed on it.
     *
     * Needs the App JWT rather than an installation token, and that is the
     * whole reason it lives on this port instead of being another fetch in
     * this file: an installation token cannot ask which installations exist.
     * It is also the only call that answers the permission question honestly.
     * A read of the repository does not: GitHub serves a PUBLIC repository to
     * any installation token, so `GET /repos/o/r` returns 200 for a repository
     * the App was never given and 200 for one it holds no Actions permission
     * on. Both were checked against the real API before this was written.
     */
    onRepository(repository: string, signal?: AbortSignal): Promise<InstalledOn | null>
    /**
     * Drops the cached token, so the next call mints a new one.
     *
     * On the port rather than an implementation detail because the client is
     * the only thing that learns a token has stopped working: the cache cannot
     * know, and GitHub does not tell it until somebody uses it.
     */
    forget(installationId: number): void
    revoke(installationId: number): Promise<{ removed: boolean }>
  }
}

/**
 * GitHub said no, or could not be asked. The message is written for the person
 * who pressed the button and reaches their screen; whatever GitHub or the
 * network actually produced is the `cause`, which only the log sees.
 */
export class GitHubError extends Error {}

/**
 * GitHub gave no answer, or none that settles anything: a connection that
 * failed, a response that stopped half way, a 503.
 *
 * A subclass, because a caller turning GitHubError into a sentence wants this
 * sentence too, and a separate one because the opposite things follow from it.
 * A refusal is about the customer's setup and answers the same way until
 * somebody changes it. This is about nobody's setup and trying again is the fix.
 */
export class GitHubUnavailable extends GitHubError {
  /** The failure store groups by this, and "Error" would file GitHub being down
   *  beside everything else that never named itself. */
  override readonly name = 'GitHubUnavailable'
  /** What happened, as the first half of a sentence, so that a caller who knows
   *  what was being attempted can finish it. */
  readonly happened: string
  /**
   * Whether the request may have been carried out all the same.
   *
   * A connection that drops after the request was sent loses the ANSWER, and a
   * workflow run may be sitting in the queue behind it. Saying nothing was
   * started would send somebody to press again and get two. True unless it is
   * known otherwise, which is the direction that cannot tell that lie.
   */
  readonly mayHaveActed: boolean

  constructor(
    happened: string,
    options: { mayHaveActed?: boolean; cause?: unknown; message?: string } = {},
  ) {
    super(options.message ?? `${happened}. Try again in a few minutes.`, { cause: options.cause })
    this.happened = happened
    this.mayHaveActed = options.mayHaveActed ?? true
  }

  /** The same failure, told in terms of what the person was trying to do. */
  saying(message: string): GitHubUnavailable {
    return new GitHubUnavailable(this.happened, {
      mayHaveActed: this.mayHaveActed,
      cause: this.cause,
      message,
    })
  }
}

/**
 * Codes that can only come from failing to open a connection, so the request
 * was never sent. ETIMEDOUT and ECONNRESET are left out on purpose: both also
 * arrive on a connection that had already carried it.
 */
const NEVER_CONNECTED = new Set(['ENOTFOUND', 'EAI_AGAIN', 'ECONNREFUSED', 'UND_ERR_CONNECT_TIMEOUT'])

/** fetch throws a TypeError reading "fetch failed" and hangs the reason off its
 *  cause, so the chain is walked. Bounded, because a cause can be anything. */
function neverConnected(err: unknown): boolean {
  let current = err
  for (let depth = 0; depth < 5 && typeof current === 'object' && current !== null; depth++) {
    const at = current as { code?: unknown; syscall?: unknown; cause?: unknown }
    if (at.syscall === 'connect') return true
    if (typeof at.code === 'string' && NEVER_CONNECTED.has(at.code)) return true
    current = at.cause
  }
  return false
}

/**
 * The request itself, with a connection that failed turned into a GitHubError
 * that says so.
 *
 * The same defect `reach` in billing/stripe.ts exists for. Every refusal GitHub
 * MADE arrived as a GitHubError and a connection that dropped arrived as
 * whatever fetch threw, which the routes had no branch for, so the person who
 * pressed Start was told the control plane had broken.
 *
 * `acts` is whether the request changes something a person would care about
 * having happened. It follows the method, and minting a token is the one POST
 * that says otherwise.
 *
 * An abort is rethrown untouched. The caller asked for that one, and reporting
 * it as GitHub being down would be a false statement about GitHub.
 */
export async function reachGitHub(
  call: typeof fetch,
  url: URL,
  init: RequestInit = {},
  acts: boolean = (init.method ?? 'GET') !== 'GET',
): Promise<Response> {
  try {
    return await call(url, init)
  } catch (err) {
    if (init.signal?.aborted) throw err
    throw new GitHubUnavailable('GitHub did not answer', {
      mayHaveActed: acts && !neverConnected(err),
      cause: err,
    })
  }
}

/**
 * The body of an answer that was already a success.
 *
 * Separate from the request because the connection can also drop between the
 * status line and the end of the body, and because a proxy in the middle can
 * answer 200 with a page of HTML. Both used to be a TypeError or a SyntaxError
 * with no mention of GitHub in it.
 */
export async function readGitHub<T>(res: Response, signal?: AbortSignal): Promise<T> {
  try {
    return (await res.json()) as T
  } catch (err) {
    if (signal?.aborted) throw err
    throw new GitHubUnavailable('GitHub sent an answer that could not be read', {
      mayHaveActed: false,
      cause: err,
    })
  }
}

/** What GitHub actually sent, kept for the log line and off the screen. */
export function gitHubAnswered(res: Response, body: string): Error {
  return new Error(`GitHub answered ${res.status}: ${body.slice(0, 200)}`)
}

/**
 * Whether this refusal is GitHub being busy rather than the App being wrong.
 *
 * GitHub spends 403 on both, and reading a rate limit as a bad private key
 * would send an operator to replace a key that works.
 */
export function gitHubIsBusy(res: Response, body: string): boolean {
  if (res.status >= 500 || res.status === 429) return true
  return (
    res.status === 403 &&
    (res.headers.has('retry-after') ||
      res.headers.get('x-ratelimit-remaining') === '0' ||
      /rate limit/i.test(body))
  )
}
/** How many pages of a hundred members one membership sync reads. Each member
 *  costs a second request for their role, so this is also what bounds how long
 *  one sync can hold a request open. */
const MEMBER_PAGES = 20

function refusal(cause: DispatchCause, s: Subject, said = ''): GitHubError {
  return new GitHubError(blockerFor(cause, s, said).message)
}

/** `owner/name` as two path segments, not one segment containing a %2F. */
function encodePath(repository: string): string {
  return repository.split('/').map(encodeURIComponent).join('/')
}

/**
 * GitHub's own sentence, and never GitHub's JSON.
 *
 * The message this replaced put `{"message":"Resource not accessible by
 * integration","documentation_url":"https://docs.github.com/...","status":
 * "403"}` on a product screen verbatim. A body with no `message` field is
 * worth showing none of: it is either HTML from a proxy or a shape nobody
 * here has seen, and both read to a person as the console having broken.
 */
function githubSaid(body: string): string {
  try {
    const parsed = JSON.parse(body) as { message?: unknown }
    return typeof parsed.message === 'string' ? parsed.message : ''
  } catch {
    return ''
  }
}

/** The real client. */
export class RealGitHubClient implements GitHubClient {
  private readonly config: GitHubConfig

  constructor(config: GitHubConfig) {
    this.config = config
  }

  authorizeUrl(state: string): string {
    const base = this.config.webBase ?? 'https://github.com'
    const url = new URL('/login/oauth/authorize', base)
    url.searchParams.set('client_id', this.config.clientId)
    url.searchParams.set('redirect_uri', this.config.redirectUri)
    url.searchParams.set('state', state)
    // read:org is needed to sync membership. user:email is needed because a
    // user with a private email address has no address on the profile.
    url.searchParams.set('scope', 'read:user user:email read:org')
    return url.toString()
  }

  async exchangeCode(code: string): Promise<{ user: GitHubUser; accessToken: string }> {
    const webBase = this.config.webBase ?? 'https://github.com'
    const tokenRes = await reachGitHub(fetch, new URL('/login/oauth/access_token', webBase), {
      method: 'POST',
      headers: { accept: 'application/json', 'content-type': 'application/json' },
      body: JSON.stringify({
        client_id: this.config.clientId,
        client_secret: this.config.clientSecret,
        code,
        redirect_uri: this.config.redirectUri,
      }),
    })
    if (!tokenRes.ok) throw new GitHubError(`GitHub refused the code exchange (${tokenRes.status})`)
    const payload = await readGitHub<{ access_token?: string; error?: string }>(tokenRes)
    // GitHub answers a bad code with 200 and an error field, so the status is
    // not enough to tell success from failure here.
    if (!payload.access_token) {
      throw new GitHubError(`GitHub refused the code exchange: ${payload.error ?? 'no token returned'}`)
    }
    const user = await this.user(payload.access_token)
    return { user, accessToken: payload.access_token }
  }

  private async user(accessToken: string): Promise<GitHubUser> {
    const profile = (await this.get(accessToken, '/user')) as {
      id: number
      login: string
      email: string | null
      name: string | null
      avatar_url: string | null
    }
    // /user/emails is read ALWAYS, and that is a change worth its extra round
    // trip.
    //
    // It used to be a fallback, consulted only when `/user` reported no public
    // address. The comment beside it already stated the rule, that an
    // unverified address must never identify an account because anyone can add
    // somebody else's address to their own GitHub account, and the branch that
    // skipped the check was the one that ran for most people. `/user` reports whatever
    // is on the public profile and says nothing about whether it is verified,
    // so the rule was enforced on the minority path and asserted on the
    // majority one.
    //
    // It was survivable while the only way in was an allowlist of two names.
    // It is not survivable with self serve signup: the address is what an
    // invitation is matched against, what the email sign-in path looks up, and
    // what a person is identified by everywhere they are not a GitHub id. This
    // control plane now takes GitHub's verification as the whole of its email
    // verification, so it has to actually ask for it.
    const emails = (await this.get(accessToken, '/user/emails')) as {
      email: string
      primary: boolean
      verified: boolean
    }[]
    const verified = Array.isArray(emails) ? emails.filter((e) => e && e.verified) : []

    // The profile address first, but only if the list says it is verified, so
    // that somebody who has chosen a public address keeps being identified by
    // it. Then the verified primary, then any verified address at all: an
    // account whose primary is unverified still has a verified address in
    // practice, and refusing it would turn somebody away for a GitHub setting
    // they have no reason to connect to this.
    const onProfile = profile.email?.toLowerCase() ?? null
    const email =
      (onProfile && verified.some((e) => e.email.toLowerCase() === onProfile) ? onProfile : null) ??
      verified.find((e) => e.primary)?.email ??
      verified[0]?.email ??
      null

    if (!email) {
      throw new GitHubError(
        'GitHub returned no verified email address for this account, so there is nothing to identify it by.',
      )
    }
    return {
      id: profile.id,
      login: profile.login,
      email: email.toLowerCase(),
      name: profile.name,
      avatarUrl: profile.avatar_url,
    }
  }

  async organizationsFor(accessToken: string): Promise<GitHubOrg[]> {
    // Paged, for the reason membersOf is paged, with a worse consequence.
    // /user/orgs returns thirty per page by default, and this list decides
    // which organizations somebody may enter. Truncating it does not shrink a
    // list somebody reads: it silently withholds the tenant they came here
    // for, and the console renders the empty state that means "nobody has
    // installed the App" to a person whose App is installed. The failure is
    // invisible from inside, because thirty organizations is a plausible
    // number to have.
    const out: GitHubOrg[] = []
    const seen = new Set<number>()
    for (let page = 1; page <= 20; page++) {
      const batch = await this.get(accessToken, `/user/orgs?per_page=100&page=${page}`)
      // A page that is not a list is a shape this code will not guess at, and
      // continuing would loop twenty times over the same surprise.
      if (!Array.isArray(batch) || batch.length === 0) break
      for (const item of batch) {
        // One malformed entry must not discard the organizations around it.
        // This list is assembled from a foreign boundary and then decides
        // access, so a single odd row costing somebody every tenant is the
        // expensive direction to fail in.
        if (typeof item !== 'object' || item === null) continue
        const org = item as { id?: unknown; login?: unknown }
        if (typeof org.id !== 'number' || typeof org.login !== 'string' || !org.login) continue
        if (seen.has(org.id)) continue
        seen.add(org.id)
        out.push({ id: org.id, login: org.login })
      }
      if (batch.length < 100) break
    }
    return out
  }

  /**
   * Everyone in an organization, with the role GitHub reports.
   *
   * Needs an INSTALLATION token, not a user token. A user token can only see
   * the members a user can see, which for an outside collaborator is almost
   * nobody, so a sync built on one would quietly shrink the member list
   * depending on whose token happened to run it.
   *
   * It THROWS when no App is configured rather than returning an empty list.
   * That distinction is the whole reason this stayed unimplemented for so long:
   * a sync that returns nobody looks exactly like an organization where
   * everybody left, and a caller that reconciles against it would remove every
   * member on its first run. An exception cannot be mistaken for an answer.
   */
  async membersOf(
    installationId: number,
    orgLogin: string,
  ): Promise<{ user: GitHubUser; role: 'admin' | 'member' }[]> {
    const tokens = this.config.installationTokens
    if (!tokens) {
      throw new GitHubError(
        'Membership sync needs a GitHub App. Set AF_GITHUB_APP_ID, ' +
          'AF_GITHUB_APP_PRIVATE_KEY and AF_GITHUB_APP_WEBHOOK_SECRET.',
      )
    }
    const token = await tokens.for(installationId)
    const base = this.config.apiBase ?? 'https://api.github.com'

    const members: { user: GitHubUser; role: 'admin' | 'member' }[] = []
    // Paged, because an organization with more than thirty members would
    // otherwise be silently truncated to its first page, and a truncated list
    // fed to a reconciler removes everybody past member thirty.
    //
    // The loop has no upper bound of its own any more, for the same reason. It
    // used to stop after MEMBER_PAGES pages and return what it had, which is
    // the same truncation moved from member thirty to member two thousand: the
    // sync then removed everybody after the cut and revoked their sessions,
    // on every run. The bound is still there, as a refusal below.
    for (let page = 1; ; page++) {
      const url = new URL(`/orgs/${encodeURIComponent(orgLogin)}/members`, base)
      url.searchParams.set('per_page', '100')
      url.searchParams.set('page', String(page))
      // The role each member holds, which /members alone does not carry.
      url.searchParams.set('role', 'all')

      const res = await reachGitHub(fetch, url, {
        headers: {
          authorization: `Bearer ${token}`,
          accept: 'application/vnd.github+json',
          'x-github-api-version': '2022-11-28',
          'user-agent': 'antifailure',
        },
      })
      if (!res.ok) {
        const answer = await res.text().catch(() => '')
        const cause = gitHubAnswered(res, answer)
        // A rate limit is the likely one here, because this loop asks GitHub
        // once per member, and it is not a grant anybody has to change.
        if (gitHubIsBusy(res, answer)) {
          throw new GitHubUnavailable(
            `GitHub would not send the member list for ${orgLogin} just now (${res.status})`,
            { mayHaveActed: false, cause },
          )
        }
        throw new GitHubError(
          `GitHub refused the member list for ${orgLogin} (${res.status}).`,
          { cause },
        )
      }
      const batch = await readGitHub<{ id: number; login: string }[]>(res)
      if (!Array.isArray(batch) || batch.length === 0) break

      // Somebody on the page after the last one this reads. Thrown, because an
      // exception cannot be mistaken for an answer and a short list can. Only
      // decided here, on a page that actually holds a member: a full last page
      // is not evidence of more, and an organization of exactly that size
      // syncs.
      if (page > MEMBER_PAGES) {
        throw new GitHubError(
          `GitHub lists more than ${MEMBER_PAGES * 100} members for ${orgLogin}, and a membership ` +
            `sync reads at most that many. Nothing was changed, because applying a list that was ` +
            `cut short would remove everybody after the cut. You do not need the sync for people ` +
            `to get in: each member of ${orgLogin} is added when they sign in with GitHub.`,
        )
      }

      for (const m of batch) {
        // The role comes from a second call per member, because GitHub reports
        // it on the membership resource rather than in the list. Worth the
        // calls: without it every member syncs as a plain member and an
        // organization owner loses their own admin rights on first sync.
        const role = (await this.roleOf(token, base, orgLogin, m.login)) ?? 'member'
        members.push({
          user: {
            id: m.id,
            login: m.login,
            // The member list carries no email and no name, and an installation
            // token cannot read a private address. Left empty rather than
            // invented; sign-in fills both in from the person's own token.
            email: '',
            name: null,
            avatarUrl: null,
          },
          role,
        })
      }
      if (batch.length < 100) break
    }
    return members
  }

  async roleIn(
    installationId: number,
    orgLogin: string,
    login: string,
  ): Promise<'admin' | 'member' | null> {
    const tokens = this.config.installationTokens
    // No App, no installation token, no way to read a membership. Null rather
    // than 'member', because the caller's fallback is its own decision to make.
    if (!tokens) return null
    try {
      const token = await tokens.for(installationId)
      const base = this.config.apiBase ?? 'https://api.github.com'
      return await this.roleOf(token, base, orgLogin, login)
    } catch {
      return null
    }
  }

  /**
   * Dispatches a workflow run, and reads GitHub's refusals as the answers they
   * are rather than passing a status code up.
   *
   * Every failure here is a state the operator can fix and none of them is a
   * fault in this control plane, so each carries the sentence that names the
   * fix. What it deliberately does not do any more is GUESS which state it is
   * in. The message this replaced read a status code and then listed the three
   * things it might mean, which left the person holding an error naming a
   * missing file, an uninstalled App and an ungranted permission at once,
   * three remedies, and no way to tell which afternoon they were about to
   * spend. Underneath it, the raw `{"message":...,"documentation_url":...}`
   * went straight to the screen.
   *
   * So a refusal that could mean more than one thing is settled by asking, in
   * `dispatchBlocker`. The one class read from the response is 422, because a
   * 422 is the file existing and refusing this particular dispatch, and what a
   * file triggers on lives inside the file where no lookup reaches it.
   */
  async revokeInstallation(installationId: number): Promise<{ configured: boolean; removed: boolean }> {
    const tokens = this.config.installationTokens
    // No App configured at all. Reported rather than thrown: a self-hosted
    // control plane with no GitHub App has no installation to remove, and a
    // deletion must not stop on the absence of a thing that was never there.
    if (!tokens) return { configured: false, removed: false }
    const { removed } = await tokens.revoke(installationId)
    return { configured: true, removed }
  }

  async dispatchWorkflow(
    installationId: number,
    repository: string,
    workflow: string,
    ref: string,
    inputs: Record<string, string>,
    signal?: AbortSignal,
  ): Promise<void> {
    signal?.throwIfAborted()
    const tokens = this.config.installationTokens
    if (!tokens) {
      throw new GitHubError(blockerFor('no-app-configured', { repository, workflow }).message)
    }
    const path =
      `/repos/${encodePath(repository)}` +
      `/actions/workflows/${encodeURIComponent(workflow)}/dispatches`

    // Said here rather than in the routes, because only here is it known which
    // request was lost: the token's, in which case nothing can have started, or
    // the dispatch's own, in which case it may have.
    const unanswered = (err: GitHubUnavailable): GitHubUnavailable =>
      err.saying(
        err.mayHaveActed
          ? `${err.happened}, so it is not known whether ${workflow} started in ${repository}. ` +
              `Look at that repository's Actions tab before trying again, because asking twice ` +
              `can start two runs.`
          : `${err.happened}, so ${workflow} was not started in ${repository}. Try again in a ` +
              `few minutes.`,
      )

    let res: Response
    try {
      res = await this.authed(installationId, path, {
        method: 'POST',
        headers: { 'content-type': 'application/json' },
        body: JSON.stringify({ ref, inputs }),
        signal,
      })
    } catch (err) {
      throw err instanceof GitHubUnavailable ? unanswered(err) : err
    }
    // 204 and nothing else. GitHub returns no body and no run id, so there is
    // deliberately nothing here to return: the run appears in the customer's
    // Actions tab, and it reaches this control plane the same way every other
    // run does, as events the engine sends.
    if (res.status === 204) return

    const subject: Subject = { repository, workflow, ref }
    const answer = await res.text().catch(() => '')
    const said = githubSaid(answer)

    // A 502 or a 504 is a gateway saying it lost track of the request, not
    // GitHub deciding against it, so it is the same unknown as a dropped
    // connection. There is no setting to diagnose and nothing here that can
    // honestly say the run did not start.
    if (res.status >= 500) {
      throw unanswered(
        new GitHubUnavailable(`GitHub answered with an error of its own (${res.status})`, {
          cause: new Error(`GitHub answered ${res.status}: ${answer.slice(0, 200)}`),
        }),
      )
    }

    // 422 first, and without a lookup. It is the only refusal whose cause is
    // in the response rather than in GitHub's model of the App, and asking
    // about the installation here would answer a question nobody asked.
    if (res.status === 422) {
      if (/no ref found/i.test(said)) throw refusal('branch-missing', subject)
      if (/workflow_dispatch/i.test(said)) throw refusal('trigger-missing', subject)
      if (/inputs/i.test(said)) throw refusal('inputs-refused', subject)
      throw refusal('github-refused', subject, said)
    }

    // Everything else is 403 or 404, and both of those cover more than one
    // state. Ask.
    let blocker: DispatchBlocker | null = null
    try {
      blocker = await this.dispatchBlocker(installationId, repository, workflow, ref, signal)
    } catch {
      // A diagnosis that fails must not replace the refusal it was explaining.
      // Falling through leaves the caller with GitHub's own sentence, which is
      // worse than the specific message and much better than an exception
      // about the lookup, which would name a request the person never made.
    }
    signal?.throwIfAborted()
    if (blocker) throw new GitHubError(blocker.message)
    throw refusal('github-refused', subject, said)
  }

  async dispatchBlocker(
    installationId: number,
    repository: string,
    workflow: string,
    ref?: string,
    signal?: AbortSignal,
  ): Promise<DispatchBlocker | null> {
    signal?.throwIfAborted()
    const subject: Subject = { repository, workflow, ref }
    const tokens = this.config.installationTokens
    if (!tokens) return blockerFor('no-app-configured', subject)

    const installed = await tokens.onRepository(repository, signal)
    if (!installed) {
      // Not installed, or not a repository GitHub will show this App at all.
      // One more call separates them, because "add the repository to the
      // installation" and "check the name you typed" are different afternoons.
      // A public repository answers 200 here whether or not the App holds it,
      // which is precisely why this is the second question and not the first.
      return blockerFor(
        (await this.reachable(installationId, `/repos/${encodePath(repository)}`, signal))
          ? 'app-not-installed'
          : 'repository-not-visible',
        subject,
      )
    }
    // Absent, not 'none': GitHub omits a permission an installation does not
    // hold rather than reporting it at zero.
    if (installed.permissions.actions !== 'write') {
      return blockerFor('permission-missing', subject)
    }
    const workflowPath =
      `/repos/${encodePath(repository)}/actions/workflows/${encodeURIComponent(workflow)}`
    if (!(await this.reachable(installationId, workflowPath, signal))) {
      return blockerFor('workflow-missing', subject)
    }
    if (ref !== undefined && ref !== '') {
      const branchPath = `/repos/${encodePath(repository)}/branches/${encodeURIComponent(ref)}`
      if (!(await this.reachable(installationId, branchPath, signal))) {
        return blockerFor('branch-missing', subject)
      }
    }
    return null
  }

  /**
   * One request as the installation, retried once on a 401 with a fresh token.
   *
   * The retry is the whole reason this exists, and it is not defensive
   * programming. An installation token is cached for its full hour, and GitHub
   * invalidates the outstanding ones the moment somebody changes what the
   * installation is granted. Accepting a permission is exactly that, and it is
   * the last thing a person does before coming back here to press the button
   * again, so the ordinary path through this product ends with a cached token
   * that GitHub stopped honouring seconds ago and will keep refusing for up to
   * an hour.
   *
   * Worse, without the retry the diagnosis lies. A 401 makes every lookup in
   * `dispatchBlocker` answer "not 404", so it finds nothing wrong and the
   * caller is told the App is installed with Actions write and the workflow
   * file is there. All three sentences are true, and the button still does not
   * work, which is the failure this whole change exists to stop.
   *
   * `forget` had no callers anywhere in the tree until this. It was written for
   * this case and never wired to it.
   */
  private async authed(
    installationId: number,
    path: string,
    init: RequestInit = {},
  ): Promise<Response> {
    const tokens = this.config.installationTokens
    // Checked rather than asserted. Both callers guard already, and a third
    // one that forgot would otherwise be a TypeError reading `for` of
    // undefined, which names nothing a reader can act on.
    // The subject is empty because `no-app-configured` is the one message that
    // names neither a repository nor a workflow: there is no App, so there is
    // nothing to say about which repository it could not reach.
    if (!tokens) throw refusal('no-app-configured', { repository: '', workflow: '' })
    const base = this.config.apiBase ?? 'https://api.github.com'
    const send = async (token: string): Promise<Response> =>
      reachGitHub(fetch, new URL(path, base), {
        ...init,
        headers: {
          ...(init.headers as Record<string, string> | undefined),
          authorization: `Bearer ${token}`,
          accept: 'application/vnd.github+json',
          'x-github-api-version': '2022-11-28',
          'user-agent': 'antifailure',
        },
      })

    const res = await send(await tokens.for(installationId, init.signal ?? undefined))
    if (res.status !== 401) return res
    // Once, and only once. A second 401 is a credential this process cannot
    // fix by asking again, and a loop would turn a bad private key into a
    // request storm against GitHub.
    tokens.forget(installationId)
    return send(await tokens.for(installationId, init.signal ?? undefined))
  }

  /**
   * Does GitHub serve this path to this installation?
   *
   * Only 404 counts as absent. Anything else that is not ok is left as present
   * on purpose: a rate limit is a 403 and a bad gateway is a 502, and reading
   * either of those as "your workflow file is missing" would send somebody to
   * commit a file that is already committed. A gate whose findings are
   * sometimes invented is worse than one that occasionally says nothing.
   */
  private async reachable(installationId: number, path: string, signal?: AbortSignal): Promise<boolean> {
    const res = await this.authed(installationId, path, { signal })
    return res.status !== 404
  }

  /**
   * Null when GitHub would not say, rather than a guess.
   *
   * membersOf reads that null as 'member', which is the safe direction for a
   * list that is about to be reconciled. roleIn passes it through, because the
   * safe direction there is "change nothing".
   */
  private async roleOf(
    token: string,
    base: string,
    orgLogin: string,
    login: string,
  ): Promise<'admin' | 'member' | null> {
    const res = await reachGitHub(
      fetch,
      new URL(`/orgs/${encodeURIComponent(orgLogin)}/memberships/${encodeURIComponent(login)}`, base),
      {
        headers: {
          authorization: `Bearer ${token}`,
          accept: 'application/vnd.github+json',
          'x-github-api-version': '2022-11-28',
          'user-agent': 'antifailure',
        },
      },
    )
    // Anything but a clear "admin" is a member. Guessing upward on a failed
    // read would hand somebody administrative rights because of a rate limit.
    if (!res.ok) return null
    const body = await readGitHub<{ role?: string }>(res)
    return body.role === 'admin' ? 'admin' : 'member'
  }

  async revokeAuthorization(accessToken: string): Promise<{ revoked: boolean }> {
    const base = this.config.apiBase ?? 'https://api.github.com'
    const credentials = Buffer.from(
      `${this.config.clientId}:${this.config.clientSecret}`,
    ).toString('base64')
    try {
      const res = await fetch(new URL(`/applications/${this.config.clientId}/grant`, base), {
        method: 'DELETE',
        headers: {
          authorization: `Basic ${credentials}`,
          accept: 'application/vnd.github+json',
          'content-type': 'application/json',
          'user-agent': 'antifailure-control-plane',
        },
        body: JSON.stringify({ access_token: accessToken }),
      })
      // 204 is done. 404 means GitHub has no such grant, which is the same end
      // state and is what a retry of the same refusal sees.
      return { revoked: res.status === 204 || res.status === 404 }
    } catch {
      // Swallowed on purpose. The caller is in the middle of refusing somebody
      // and the answer it owes them does not depend on this succeeding.
      return { revoked: false }
    }
  }

  private async get(accessToken: string, path: string): Promise<unknown> {
    const base = this.config.apiBase ?? 'https://api.github.com'
    const res = await reachGitHub(fetch, new URL(path, base), {
      headers: {
        authorization: `Bearer ${accessToken}`,
        accept: 'application/vnd.github+json',
        'user-agent': 'antifailure-control-plane',
      },
    })
    if (!res.ok) throw new GitHubError(`GitHub ${path} answered ${res.status}`)
    return readGitHub(res)
  }
}
