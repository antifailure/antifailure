// Acting on one repository as the App: checks, the comment, and cancelling.
//
// Separate from auth/github.ts on purpose. That file is the OAuth client, and
// everything it does is on behalf of a PERSON who signed in. Everything here is
// on behalf of an INSTALLATION, with a token minted from the App's private key,
// and the two have different lifetimes, different failure modes and different
// blast radii. Mixing them produced the class of bug where a call that needed
// an installation token was made with somebody's user token and worked in
// testing because the tester was an administrator.
//
// THE PERMISSION THIS CANNOT ASSUME IT HAS. Publishing a check run needs
// `checks: write`, which the App does not hold today. Widening an App's
// permissions does not grant them: GitHub raises a request against every
// existing installation and nothing changes until a person accepts it, so the
// App's settings page can read `checks: write` while every installation still
// refuses. That is not a hypothetical here, it is what cost most of an hour on
// `actions: write` already. So every call that can hit it returns a
// GitHubPermissionError naming the permission and the two clicks, and the
// caller degrades rather than failing the delivery: the comment still lands,
// because `pull-requests: write` IS granted.

export class GitHubApiError extends Error {
  readonly status: number

  constructor(message: string, status: number) {
    super(message)
    this.name = 'GitHubApiError'
    this.status = status
  }
}

/**
 * A refusal that a person can fix by granting something.
 *
 * Distinct from GitHubApiError because the two want opposite handling. An API
 * error is a failure and the delivery should be retried; a permission refusal
 * will answer identically forever, so retrying it is a loop, and the useful
 * thing to do is record it and tell somebody which permission is missing.
 */
export class GitHubPermissionError extends GitHubApiError {
  readonly permission: string
  /** What a person has to do, in the order they have to do it. */
  readonly remedy: string

  constructor(permission: string, remedy: string) {
    super(`The GitHub App installation does not hold the ${permission} permission. ${remedy}`, 403)
    this.name = 'GitHubPermissionError'
    this.permission = permission
    this.remedy = remedy
  }
}

/** The two clicks, written once, because half of this instruction is the half
 *  people miss: the App's settings page is not enough. */
export function grantRemedy(permission: string): string {
  return (
    `Open the App's settings, Permissions and events, Repository permissions, ` +
    `set ${permission} to Read and write, and Save. Then open the organization's ` +
    `Installed GitHub Apps, Review request, and Accept new permissions. The second ` +
    `step is not optional: widening an App's permissions raises a request against ` +
    `every installation and grants nothing until somebody accepts it.`
  )
}

export interface CheckOutput {
  title: string
  summary: string
  /** The long half, in Markdown. GitHub caps it at 65535 characters and
   *  answers 422 for a longer one, so it is cut here rather than there. */
  text?: string
}

export interface CheckRunInput {
  /** The check's name, which is what a repository makes required. It is stable
   *  across every run of every commit, and changing it silently un-requires the
   *  check on every repository that named it. */
  name: string
  headSha: string
  status: 'queued' | 'in_progress' | 'completed'
  /** This run's identity in THIS system, which GitHub stores and gives back on
   *  the listing. It is what makes "the check run for this attempt" a question
   *  that can be asked of GitHub, and a re-run needs it asked: a completed check
   *  run cannot be moved back out of completed, so another attempt is another
   *  check run, and adopting the previous attempt's would leave its conclusion
   *  on the pull request while the new attempt ran. */
  externalId?: string
  conclusion?: string
  detailsUrl?: string
  startedAt?: string
  completedAt?: string
  output: CheckOutput
}

export interface WorkflowRunStatus {
  id: number
  status: string
  conclusion: string | null
  headSha: string
  /** 1 on the first and one higher on each re-run. Null when GitHub did not say. */
  runAttempt: number | null
}

/** One workflow run of a commit, with what it takes to tell whose it is. */
export interface CommitRun extends WorkflowRunStatus {
  name?: string
  path?: string
  event?: string
}

/** Numeric GitHub ids. `head` is null when GitHub does not say. */
export interface Pushers {
  head: number | null
  all: number[]
}

/** A pull request as it is at this moment, for an event that arrived late. */
export interface PullRequestNow {
  number: number
  title: string | null
  draft: boolean
  state: 'open' | 'closed'
  merged: boolean
  authorId?: number | null
  authorLogin?: string | null
  createdAt?: string | null
  mergedAt?: string | null
  mergedBy?: string | null
  labels: string[]
  head: { sha: string; ref: string; repository: string | null }
  /** The id says which repository answered. A name can belong to another one by now. */
  base: { ref: string; repository: string | null; repositoryId?: number | null }
}

export interface InstallationNow {
  state: 'live' | 'suspended' | 'gone'
  /** The account it is on, in GitHub's own words. Null when it is gone. */
  login: string | null
  /** When it was made, or null when GitHub does not say. */
  createdAt?: Date | null
}

export interface InstalledRepository {
  id: number
  full_name: string
  private: boolean
  default_branch: string
  archived: boolean
}

export interface IssueComment {
  id: number
  body: string
}

/** What this control plane does to a repository, once somebody has installed
 *  the App on it. Narrow on purpose: one method per question, and no method
 *  that reads a line of anybody's code. */
export interface RepositoryApi {
  /**
   * The check run this App already published for a commit, or null.
   *
   * Asked of GitHub rather than remembered, because remembering is what breaks
   * under the ordering this whole feature is about: two deliveries about one
   * pull request can be handled at the same moment, and both would create a
   * check run because neither had written its id down yet. Two check runs with
   * the same name on one commit is what a repository requiring that name sees
   * as a flapping check. Asking first makes the second writer adopt the first
   * one's run, and it also survives a restored database, where the id this
   * control plane cached is somebody else's.
   */
  findCheckRun(
    installationId: number,
    repository: string,
    headSha: string,
    name: string,
    /** Which attempt's run is wanted. A run of the right name whose external id
     *  is something else belongs to an attempt that is over, so it is not
     *  adopted and the caller creates one. Null asks for any run of the name,
     *  which is what a caller with no attempt to name wants. */
    externalId: string | null,
  ): Promise<number | null>
  createCheckRun(installationId: number, repository: string, input: CheckRunInput): Promise<number>
  updateCheckRun(
    installationId: number,
    repository: string,
    checkRunId: number,
    input: CheckRunInput,
  ): Promise<void>
  /** The comment this control plane maintains, found by the marker it hides in
   *  the first line of its own body. Null when there is none yet. */
  findComment(
    installationId: number,
    repository: string,
    issueNumber: number,
    marker: string,
  ): Promise<IssueComment | null>
  createComment(
    installationId: number,
    repository: string,
    issueNumber: number,
    body: string,
  ): Promise<number>
  updateComment(
    installationId: number,
    repository: string,
    commentId: number,
    body: string,
  ): Promise<void>
  /** Asks GitHub to run the same workflow run again, on the same commit.
   *
   *  Re-running the run rather than dispatching the workflow, because a
   *  dispatch names a REF and a ref moves. Somebody pressing Re-run on the
   *  check for an older commit would get a run against whatever the branch
   *  points at now, reported under the commit they asked about. */
  rerunWorkflowRun(installationId: number, repository: string, runId: number): Promise<void>
  /** Null when GitHub has no such run, which is the answer for a run that was
   *  deleted along with its logs. */
  workflowRun(
    installationId: number,
    repository: string,
    runId: number,
  ): Promise<WorkflowRunStatus | null>
  /** Since when the oldest unfinished pull request run of a commit has been open,
   *  counted from its latest attempt. Null when every one has ended. */
  unfinishedSince(installationId: number, repository: string, headSha: string): Promise<Date | null>

  /** Who pushed `sha`, and everybody who pushed to the branch since a time. */
  pushers(installationId: number, repository: string, ref: string, sha: string, since: string | null): Promise<Pushers>

  // The five below exist for one job: the pull request that adds the workflow
  // file to a newly installed repository. See github/setup.ts. Together they
  // are the first thing this control plane WRITES into a customer's repository
  // contents, and they write exactly one file on a branch of their own, never
  // on the default branch.

  // The four below are asked for one reason: an event that failed and was sent
  // again describes a past moment, and what is true now has to come from GitHub.

  /** The pull request as it is now, or null when GitHub no longer has it. */
  pullRequestNow(installationId: number, repository: string, number: number): Promise<PullRequestNow | null>
  /** Whether the installation exists and may be used now, and whose it is. */
  installationNow(installationId: number): Promise<InstallationNow>
  /** One repository as it is now, by the id that outlives its name, or null when
   *  this installation does not cover it. Two calls, whatever the size of the
   *  organization. */
  repositoryNow(installationId: number, repositoryId: number): Promise<InstalledRepository | null>
  /** Every repository the installation covers now, a call for each hundred. */
  installedRepositories(installationId: number): Promise<InstalledRepository[]>
  /** The pull request workflow runs of one commit, newest first. */
  workflowRunsFor(installationId: number, repository: string, headSha: string): Promise<CommitRun[]>

  /** Whether a file exists at a path on a ref. A 404 is false, not a failure. */
  fileExists(installationId: number, repository: string, path: string, ref: string): Promise<boolean>
  /** The commit a branch points at. */
  branchHead(installationId: number, repository: string, branch: string): Promise<string>
  /** Creates a branch at a commit. A branch that already exists is reused
   *  rather than refused: a sweeper that died between creating the branch and
   *  committing to it comes back through here. */
  createBranch(installationId: number, repository: string, branch: string, sha: string): Promise<void>
  /** Writes one file on a branch, creating or replacing it. */
  putFile(installationId: number, repository: string, input: PutFileInput): Promise<void>
  /** Opens a pull request, or finds the open one that already has this head. */
  createPullRequest(
    installationId: number,
    repository: string,
    input: PullRequestInput,
  ): Promise<OpenedPullRequest>
}

export interface PutFileInput {
  path: string
  branch: string
  message: string
  /** The file's bytes, as text. Encoded on the way out. */
  content: string
}

export interface PullRequestInput {
  title: string
  head: string
  base: string
  body: string
}

export interface OpenedPullRequest {
  number: number
  url: string
}

export interface RepositoryApiConfig {
  /** Mints installation tokens. This is InstallationTokens; the interface is
   *  narrowed so a test can pass something simpler. */
  tokens: {
    for(installationId: number, signal?: AbortSignal): Promise<string>
    /** Asked as the App, because an installation's own token cannot say that the
     *  installation is gone. */
    now?(installationId: number): Promise<InstallationNow>
    onRepository?(repository: string): Promise<{ id: number } | null>
  }
  apiBase?: string
  fetchImpl?: typeof fetch
}

/** A call can be made while a pull request's row is locked, so GitHub standing
 *  still may not hold the connection. */
const CALL_TIMEOUT_MS = 10_000

/** GitHub's own cap on the check output's long half. */
const MAX_OUTPUT_TEXT = 65_535
/** And on a comment body. */
const MAX_COMMENT_BODY = 65_536

export class RealRepositoryApi implements RepositoryApi {
  private readonly config: RepositoryApiConfig

  constructor(config: RepositoryApiConfig) {
    this.config = config
  }

  private get base(): string {
    return this.config.apiBase ?? 'https://api.github.com'
  }

  private get fetchImpl(): typeof fetch {
    return this.config.fetchImpl ?? fetch
  }

  private static path(repository: string, suffix: string): string {
    return `/repos/${repository.split('/').map(encodeURIComponent).join('/')}${suffix}`
  }

  private async call(
    installationId: number,
    method: string,
    path: string,
    body: unknown,
    permission: string,
  ): Promise<Response> {
    const signal = AbortSignal.timeout(CALL_TIMEOUT_MS)
    const token = await this.config.tokens.for(installationId, signal)
    const res = await this.fetchImpl(new URL(path, this.base), {
      method,
      signal,
      headers: {
        authorization: `Bearer ${token}`,
        accept: 'application/vnd.github+json',
        'x-github-api-version': '2022-11-28',
        'user-agent': 'antifailure',
        ...(body === undefined ? {} : { 'content-type': 'application/json' }),
      },
      ...(body === undefined ? {} : { body: JSON.stringify(body) }),
    })
    if (res.status === 403) {
      // NOT every 403. "Resource not accessible by integration" is what GitHub
      // says for a permission the installation does not hold, and it is checked
      // BEFORE the resource is looked for, which is how a 403 hid a missing
      // workflow file for an entire evening. A secondary rate limit is also a
      // 403, and reporting that as a missing grant sends somebody to an App
      // settings page to look for something that is already there.
      const body = await res.text().catch(() => '')
      if (body.includes('Resource not accessible by integration')) {
        throw new GitHubPermissionError(permission, grantRemedy(permission))
      }
      throw new GitHubApiError(
        `GitHub refused this call with 403 and it is not a missing permission: ` +
          `${body.slice(0, 200)}`,
        403,
      )
    }
    return res
  }

  private static async refuse(res: Response, what: string): Promise<never> {
    const body = await res.text().catch(() => '')
    throw new GitHubApiError(
      `GitHub refused to ${what}: ${res.status}. ${body.slice(0, 200)}`,
      res.status,
    )
  }

  async findCheckRun(
    installationId: number,
    repository: string,
    headSha: string,
    name: string,
    externalId: string | null,
  ): Promise<number | null> {
    const res = await this.call(
      installationId,
      'GET',
      RealRepositoryApi.path(
        repository,
        `/commits/${encodeURIComponent(headSha)}/check-runs?check_name=${encodeURIComponent(name)}&per_page=100`,
      ),
      undefined,
      'checks: write',
    )
    if (res.status === 404) return null
    if (!res.ok)
      await RealRepositoryApi.refuse(res, `list the check runs on ${repository}@${headSha}`)
    const json = (await res.json()) as { check_runs?: unknown }
    if (!Array.isArray(json.check_runs)) return null
    for (const item of json.check_runs) {
      // One element at a time, skipping what does not decode. A single
      // malformed entry must not make this conclude there is no check run and
      // create a second one.
      const row = item as { id?: unknown; name?: unknown; external_id?: unknown }
      if (typeof row.id !== 'number' || row.name !== name) continue
      // The listing's own default is `filter=latest`, so what comes back is the
      // most recent run of each name, which is also the one GitHub shows and the
      // one a required rule reads. When an attempt was named, only that
      // attempt's run is this attempt's: a run left over from an attempt that
      // has concluded is not adopted, because PATCHing it would either be
      // refused or leave its conclusion standing. A run written before external
      // ids existed here carries none and so is not adopted either, which costs
      // one extra check run once, on a generation whose cached id was lost.
      if (externalId !== null && row.external_id !== externalId) continue
      return row.id
    }
    return null
  }

  async createCheckRun(
    installationId: number,
    repository: string,
    input: CheckRunInput,
  ): Promise<number> {
    const res = await this.call(
      installationId,
      'POST',
      RealRepositoryApi.path(repository, '/check-runs'),
      checkBody(input),
      'checks: write',
    )
    if (!res.ok) await RealRepositoryApi.refuse(res, `create a check run on ${repository}`)
    const json = (await res.json()) as { id?: number }
    if (typeof json.id !== 'number') {
      throw new GitHubApiError('GitHub created a check run and did not say which one.', 502)
    }
    return json.id
  }

  async updateCheckRun(
    installationId: number,
    repository: string,
    checkRunId: number,
    input: CheckRunInput,
  ): Promise<void> {
    const res = await this.call(
      installationId,
      'PATCH',
      RealRepositoryApi.path(repository, `/check-runs/${checkRunId}`),
      checkBody(input),
      'checks: write',
    )
    if (!res.ok) await RealRepositoryApi.refuse(res, `update check run ${checkRunId}`)
  }

  async findComment(
    installationId: number,
    repository: string,
    issueNumber: number,
    marker: string,
  ): Promise<IssueComment | null> {
    // Newest first, because the comment this control plane maintains is on a
    // busy pull request and the default oldest-first paging would walk every
    // human comment before reaching it. One page is enough in practice and the
    // fallback when it is not is that a second comment is created, which is
    // visible and recoverable, rather than that a wrong one is overwritten.
    const res = await this.call(
      installationId,
      'GET',
      RealRepositoryApi.path(
        repository,
        `/issues/${issueNumber}/comments?per_page=100&sort=created&direction=desc`,
      ),
      undefined,
      'pull requests: write',
    )
    if (!res.ok)
      await RealRepositoryApi.refuse(res, `list the comments on ${repository}#${issueNumber}`)
    const json = await res.json()
    if (!Array.isArray(json)) return null
    for (const item of json) {
      // Read one element at a time and skip what does not decode. A single
      // comment whose body came back as null must not discard the whole page
      // and make this control plane post a second comment beside its own.
      const row = item as { id?: unknown; body?: unknown }
      if (typeof row.id !== 'number' || typeof row.body !== 'string') continue
      if (row.body.includes(marker)) return { id: row.id, body: row.body }
    }
    return null
  }

  async createComment(
    installationId: number,
    repository: string,
    issueNumber: number,
    body: string,
  ): Promise<number> {
    const res = await this.call(
      installationId,
      'POST',
      RealRepositoryApi.path(repository, `/issues/${issueNumber}/comments`),
      { body: body.slice(0, MAX_COMMENT_BODY) },
      'pull requests: write',
    )
    if (!res.ok) await RealRepositoryApi.refuse(res, `comment on ${repository}#${issueNumber}`)
    const json = (await res.json()) as { id?: number }
    if (typeof json.id !== 'number') {
      throw new GitHubApiError('GitHub created a comment and did not say which one.', 502)
    }
    return json.id
  }

  async updateComment(
    installationId: number,
    repository: string,
    commentId: number,
    body: string,
  ): Promise<void> {
    const res = await this.call(
      installationId,
      'PATCH',
      RealRepositoryApi.path(repository, `/issues/comments/${commentId}`),
      { body: body.slice(0, MAX_COMMENT_BODY) },
      'pull requests: write',
    )
    // 404 is the answer for a comment somebody deleted, and it is not a
    // failure: the caller forgets the id and posts a new one. Reported as a
    // 404 GitHubApiError so the caller can tell it from a refusal.
    if (!res.ok) await RealRepositoryApi.refuse(res, `update comment ${commentId}`)
  }

  async rerunWorkflowRun(installationId: number, repository: string, runId: number): Promise<void> {
    const res = await this.call(
      installationId,
      'POST',
      RealRepositoryApi.path(repository, `/actions/runs/${runId}/rerun`),
      undefined,
      'actions: write',
    )
    if (res.status === 201) return
    // 403 with this body is not a permission problem, so it is separated from
    // the one the call() wrapper turns into a GitHubPermissionError above: it
    // is GitHub refusing to re-run a run that is still going. Answering
    // "grant a permission" to that would send somebody to the wrong page.
    if (res.status === 409) {
      throw new GitHubApiError(
        `Workflow run ${runId} in ${repository} is still going, so it cannot be re-run yet.`,
        409,
      )
    }
    await RealRepositoryApi.refuse(res, `re-run workflow run ${runId}`)
  }

  async workflowRun(
    installationId: number,
    repository: string,
    runId: number,
  ): Promise<WorkflowRunStatus | null> {
    const res = await this.call(
      installationId,
      'GET',
      RealRepositoryApi.path(repository, `/actions/runs/${runId}`),
      undefined,
      'actions: read',
    )
    if (res.status === 404) return null
    if (!res.ok) await RealRepositoryApi.refuse(res, `read workflow run ${runId}`)
    const json = (await res.json()) as {
      id?: unknown
      status?: unknown
      conclusion?: unknown
      head_sha?: unknown
      run_attempt?: unknown
    }
    return {
      id: typeof json.id === 'number' ? json.id : runId,
      // A status this control plane does not recognise is reported as it
      // arrived rather than coerced. The caller compares against 'completed'
      // and treats anything else as still running, which is the safe direction:
      // it waits rather than declaring a live run finished.
      status: typeof json.status === 'string' ? json.status : 'unknown',
      conclusion: typeof json.conclusion === 'string' ? json.conclusion : null,
      headSha: typeof json.head_sha === 'string' ? json.head_sha : '',
      runAttempt: typeof json.run_attempt === 'number' ? json.run_attempt : null,
    }
  }

  async unfinishedSince(
    installationId: number,
    repository: string,
    headSha: string,
  ): Promise<Date | null> {
    const res = await this.call(
      installationId,
      'GET',
      RealRepositoryApi.path(
        repository,
        `/actions/runs?head_sha=${encodeURIComponent(headSha)}&per_page=100`,
      ),
      undefined,
      'actions: read',
    )
    if (!res.ok) await RealRepositoryApi.refuse(res, `list the workflow runs of ${headSha}`)
    const json = (await res.json()) as { workflow_runs?: unknown }
    let since: number | null = null
    for (const item of Array.isArray(json.workflow_runs) ? json.workflow_runs : []) {
      const run = item as {
        status?: unknown
        event?: unknown
        run_started_at?: unknown
        created_at?: unknown
      } | null
      if (typeof run?.status !== 'string' || run.status === 'completed') continue
      if (run.event !== 'pull_request' && run.event !== 'pull_request_target') continue
      const at = Date.parse(String(run.run_started_at ?? run.created_at))
      if (!Number.isNaN(at) && (since === null || at < since)) since = at
    }
    return since === null ? null : new Date(since)
  }

  async pushers(
    installationId: number, repository: string, ref: string, sha: string, since: string | null,
  ): Promise<Pushers> {
    const branch = encodeURIComponent(`refs/heads/${ref}`)
    const path = RealRepositoryApi.path(repository, `/activity?ref=${branch}&per_page=100`)
    const entries = []
    const from = since === null ? NaN : Date.parse(since)
    let cursor = ''
    for (let page = 0; ; page++) {
      const res = await this.call(installationId, 'GET', path + cursor, undefined, 'contents: read')
      if (!page && res.status === 404) return { head: null, all: [] }
      if (!res.ok) await RealRepositoryApi.refuse(res, `read activity in ${repository}@${ref}`)
      const batch: unknown = await res.json()
      if (!Array.isArray(batch)) throw new GitHubApiError('GitHub returned invalid repository activity.', 502)
      entries.push(...batch)
      const next = res.headers.get('link')?.match(/<([^>]+)>;\s*rel="next"/)?.[1]
      if (!next || Date.parse(batch.at(-1)?.timestamp) < from) break
      // Use only the cursor, never a URL supplied by a response. Fail closed on a partial history.
      const after = new URL(next).searchParams.get('after')
      if (!after || page >= 9) throw new GitHubApiError('Could not read all repository activity.', 502)
      cursor = '&after=' + encodeURIComponent(after)
    }
    const idOf = (entry: { actor?: { id?: unknown } } | null) => {
      const id = entry?.actor?.id
      return typeof id === 'number' && Number.isSafeInteger(id) && id > 0 ? id : null
    }
    // A push without a readable time counts: it may have happened since.
    const all = entries.filter((entry) => !(Date.parse(entry?.timestamp) < from)).map(idOf)
    return {
      head: idOf(entries.find((entry) => entry?.after === sha)),
      all: [...new Set(all.filter((id) => id !== null))],
    }
  }

  async pullRequestNow(
    installationId: number,
    repository: string,
    number: number,
  ): Promise<PullRequestNow | null> {
    const res = await this.call(
      installationId, 'GET', RealRepositoryApi.path(repository, `/pulls/${number}`), undefined,
      'pull requests: read',
    )
    if (res.status === 404) return null
    if (!res.ok) await RealRepositoryApi.refuse(res, `read pull request ${number}`)
    const json = (await res.json()) as {
      user?: { id?: unknown; login?: unknown } | null; created_at?: unknown; merged_at?: unknown; merged_by?: { login?: unknown } | null
      title?: unknown; draft?: unknown; state?: unknown; merged?: unknown; labels?: unknown
      head?: { sha?: unknown; ref?: unknown; repo?: { full_name?: unknown } | null }
      base?: { ref?: unknown; repo?: { id?: unknown; full_name?: unknown } | null }
    }
    // Refused rather than guessed. The caller is about to write this over what
    // is stored, and a missing state read as open would reopen a closed one.
    if (typeof json.head?.sha !== 'string' || (json.state !== 'open' && json.state !== 'closed')) {
      throw new GitHubApiError(`GitHub sent pull request ${number} without its state or its commit`, 502)
    }
    const text = (v: unknown): string | null => (typeof v === 'string' ? v : null)
    return {
      number,
      title: typeof json.title === 'string' ? json.title : null,
      draft: json.draft === true,
      state: json.state,
      merged: json.merged === true,
      authorId: typeof json.user?.id === 'number' && Number.isSafeInteger(json.user.id) && json.user.id > 0
        ? json.user.id : null,
      authorLogin: text(json.user?.login),
      createdAt: text(json.created_at),
      mergedAt: text(json.merged_at),
      mergedBy: text(json.merged_by?.login),
      labels: (Array.isArray(json.labels) ? json.labels : [])
        .map((l: { name?: unknown } | null) => l?.name)
        .filter((n): n is string => typeof n === 'string'),
      head: {
        sha: json.head.sha,
        ref: text(json.head.ref) ?? '',
        repository: text(json.head.repo?.full_name),
      },
      base: {
        ref: text(json.base?.ref) ?? '',
        repository: text(json.base?.repo?.full_name),
        repositoryId: typeof json.base?.repo?.id === 'number' ? json.base.repo.id : null,
      },
    }
  }

  async installationNow(installationId: number): Promise<InstallationNow> {
    if (!this.config.tokens.now) {
      throw new GitHubApiError('This client cannot ask GitHub about an installation', 501)
    }
    return this.config.tokens.now(installationId)
  }

  async repositoryNow(
    installationId: number,
    repositoryId: number,
  ): Promise<InstalledRepository | null> {
    if (!this.config.tokens.onRepository) {
      throw new GitHubApiError('This client cannot ask GitHub which installation covers a repository', 501)
    }
    const res = await this.call(
      installationId, 'GET', `/repositories/${repositoryId}`, undefined, 'metadata: read',
    )
    if (res.status === 404) return null
    if (!res.ok) await RealRepositoryApi.refuse(res, `read repository ${repositoryId}`)
    const found = decodeRepository((await res.json()) as Record<string, unknown>)
    if (!found || found.id !== repositoryId) {
      throw new GitHubApiError(`GitHub sent repository ${repositoryId} without its id or its name`, 502)
    }
    // Anybody may read a public repository, so an answer says nothing about
    // being covered. The App asks that in its own name.
    const covering = await this.config.tokens.onRepository(found.full_name)
    return covering?.id === installationId ? found : null
  }

  async installedRepositories(installationId: number): Promise<InstalledRepository[]> {
    const all: InstalledRepository[] = []
    for (let page = 1; ; page += 1) {
      const res = await this.call(
        installationId, 'GET', `/installation/repositories?per_page=100&page=${page}`, undefined,
        'metadata: read',
      )
      if (!res.ok) await RealRepositoryApi.refuse(res, 'list the repositories of the installation')
      const json = (await res.json()) as { total_count?: unknown; repositories?: unknown }
      // The answer decides which repositories are archived here, so a list that
      // is not one is refused rather than read as an empty one.
      if (!Array.isArray(json.repositories)) {
        throw new GitHubApiError('GitHub sent a list of repositories that is not a list', 502)
      }
      for (const raw of json.repositories as Record<string, unknown>[]) {
        const repository = decodeRepository(raw)
        if (repository) all.push(repository)
      }
      if (json.repositories.length < 100) return all
    }
  }

  async workflowRunsFor(
    installationId: number,
    repository: string,
    headSha: string,
  ): Promise<CommitRun[]> {
    const res = await this.call(
      installationId, 'GET',
      RealRepositoryApi.path(
        repository,
        `/actions/runs?event=pull_request&per_page=100&head_sha=${encodeURIComponent(headSha)}`,
      ),
      undefined, 'actions: read',
    )
    if (!res.ok) await RealRepositoryApi.refuse(res, 'list the workflow runs of a commit')
    const json = (await res.json()) as { workflow_runs?: unknown }
    const runs = Array.isArray(json.workflow_runs) ? (json.workflow_runs as Record<string, unknown>[]) : []
    const text = (v: unknown): string | undefined => (typeof v === 'string' ? v : undefined)
    return runs
      .filter((r) => typeof r?.id === 'number')
      .map((r) => ({
        id: r.id as number,
        status: text(r.status) ?? 'unknown',
        conclusion: text(r.conclusion) ?? null,
        headSha: text(r.head_sha) ?? '',
        runAttempt: typeof r.run_attempt === 'number' ? r.run_attempt : null,
        name: text(r.name),
        path: text(r.path),
        event: text(r.event),
      }))
  }

  private static contentsPath(repository: string, path: string, ref?: string): string {
    const encoded = path.split('/').map(encodeURIComponent).join('/')
    return RealRepositoryApi.path(
      repository,
      `/contents/${encoded}${ref ? `?ref=${encodeURIComponent(ref)}` : ''}`,
    )
  }

  async fileExists(
    installationId: number,
    repository: string,
    path: string,
    ref: string,
  ): Promise<boolean> {
    // `contents: read`, not write. The read is the first call the setup makes
    // and it is the one every installation can already answer, so a refusal
    // here would name a permission the App has held since it was created.
    const res = await this.call(
      installationId,
      'GET',
      RealRepositoryApi.contentsPath(repository, path, ref),
      undefined,
      'contents: read',
    )
    if (res.status === 404) return false
    if (!res.ok) await RealRepositoryApi.refuse(res, `read ${path} in ${repository}@${ref}`)
    return true
  }

  async branchHead(installationId: number, repository: string, branch: string): Promise<string> {
    const res = await this.call(
      installationId,
      'GET',
      RealRepositoryApi.path(repository, `/git/ref/heads/${encodeURIComponent(branch)}`),
      undefined,
      'contents: read',
    )
    if (!res.ok) await RealRepositoryApi.refuse(res, `read the head of ${repository}@${branch}`)
    const json = (await res.json()) as { object?: { sha?: unknown } }
    const sha = json.object?.sha
    if (typeof sha !== 'string' || sha === '') {
      throw new GitHubApiError(`GitHub answered for ${branch} and named no commit.`, 502)
    }
    return sha
  }

  async createBranch(
    installationId: number,
    repository: string,
    branch: string,
    sha: string,
  ): Promise<void> {
    const res = await this.call(
      installationId,
      'POST',
      RealRepositoryApi.path(repository, '/git/refs'),
      { ref: `refs/heads/${branch}`, sha },
      'contents: write',
    )
    if (res.status === 201) return
    // 422 "Reference already exists" is a sweeper that died after this call
    // last time, or a person who made the branch themselves. Either way the
    // branch is there, which is what was asked for.
    if (res.status === 422) {
      const body = await res.text().catch(() => '')
      if (body.includes('Reference already exists')) return
      throw new GitHubApiError(
        `GitHub refused to create ${branch} in ${repository}: 422. ${body.slice(0, 200)}`,
        422,
      )
    }
    await RealRepositoryApi.refuse(res, `create the branch ${branch} in ${repository}`)
  }

  async putFile(installationId: number, repository: string, input: PutFileInput): Promise<void> {
    const content = Buffer.from(input.content, 'utf8').toString('base64')
    // The write needs the blob sha of what it replaces, so a file already on
    // the branch is read first. A 404 is the ordinary answer on a fresh branch.
    let sha: string | null = null
    const existing = await this.call(
      installationId,
      'GET',
      RealRepositoryApi.contentsPath(repository, input.path, input.branch),
      undefined,
      'contents: read',
    )
    if (existing.ok) {
      const json = (await existing.json()) as { sha?: unknown; encoding?: unknown; content?: unknown }
      // A previous attempt may have pushed the workflow but lost the response.
      if (json.encoding === 'base64' && typeof json.content === 'string' &&
          json.content.replace(/\s/g, '') === content) return
      if (typeof json.sha === 'string') sha = json.sha
    } else if (existing.status !== 404) {
      await RealRepositoryApi.refuse(existing, `read ${input.path} in ${repository}@${input.branch}`)
    }

    const res = await this.call(
      installationId,
      'PUT',
      RealRepositoryApi.contentsPath(repository, input.path),
      {
        message: input.message,
        content,
        branch: input.branch,
        ...(sha ? { sha } : {}),
      },
      'contents: write',
    )
    if (!res.ok) await RealRepositoryApi.refuse(res, `write ${input.path} in ${repository}`)
  }

  async createPullRequest(
    installationId: number,
    repository: string,
    input: PullRequestInput,
  ): Promise<OpenedPullRequest> {
    const res = await this.call(
      installationId,
      'POST',
      RealRepositoryApi.path(repository, '/pulls'),
      { title: input.title, head: input.head, base: input.base, body: input.body },
      'pull requests: write',
    )
    if (res.status === 422) {
      // "A pull request already exists for owner:branch." A sweeper that died
      // between opening the pull request and writing its number down comes
      // back through here, and opening a second one would be the exact thing
      // this table's unique constraint exists to prevent. Find the one that is
      // open instead.
      const body = await res.text().catch(() => '')
      if (body.includes('already exists')) {
        const found = await this.findOpenPullRequest(installationId, repository, input.head)
        if (found) return found
      }
      throw new GitHubApiError(
        `GitHub refused to open a pull request in ${repository}: 422. ${body.slice(0, 200)}`,
        422,
      )
    }
    if (!res.ok) await RealRepositoryApi.refuse(res, `open a pull request in ${repository}`)
    return RealRepositoryApi.openedFrom(await res.json(), repository)
  }

  private async findOpenPullRequest(
    installationId: number,
    repository: string,
    head: string,
  ): Promise<OpenedPullRequest | null> {
    const owner = repository.split('/')[0] ?? ''
    const res = await this.call(
      installationId,
      'GET',
      RealRepositoryApi.path(
        repository,
        `/pulls?state=open&head=${encodeURIComponent(`${owner}:${head}`)}&per_page=1`,
      ),
      undefined,
      'pull requests: write',
    )
    if (!res.ok) return null
    const json = await res.json()
    if (!Array.isArray(json) || json.length === 0) return null
    try {
      return RealRepositoryApi.openedFrom(json[0], repository)
    } catch {
      return null
    }
  }

  private static openedFrom(json: unknown, repository: string): OpenedPullRequest {
    const row = json as { number?: unknown; html_url?: unknown }
    if (typeof row.number !== 'number') {
      throw new GitHubApiError('GitHub opened a pull request and did not say which one.', 502)
    }
    return {
      number: row.number,
      url:
        typeof row.html_url === 'string'
          ? row.html_url
          : `https://github.com/${repository}/pull/${row.number}`,
    }
  }
}

function checkBody(input: CheckRunInput): Record<string, unknown> {
  return {
    name: input.name,
    head_sha: input.headSha,
    status: input.status,
    ...(input.externalId ? { external_id: input.externalId } : {}),
    ...(input.conclusion ? { conclusion: input.conclusion } : {}),
    ...(input.detailsUrl ? { details_url: input.detailsUrl } : {}),
    ...(input.startedAt ? { started_at: input.startedAt } : {}),
    ...(input.completedAt ? { completed_at: input.completedAt } : {}),
    output: {
      title: input.output.title.slice(0, 255),
      summary: input.output.summary.slice(0, 1024),
      ...(input.output.text ? { text: input.output.text.slice(0, MAX_OUTPUT_TEXT) } : {}),
    },
  }
}

function decodeRepository(raw: Record<string, unknown> | null): InstalledRepository | null {
  if (typeof raw?.id !== 'number' || typeof raw.full_name !== 'string') return null
  return {
    id: raw.id,
    full_name: raw.full_name,
    private: raw.private !== false,
    default_branch: typeof raw.default_branch === 'string' ? raw.default_branch : 'main',
    archived: raw.archived === true,
  }
}
