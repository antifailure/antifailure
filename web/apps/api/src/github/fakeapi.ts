// A GitHub repository that behaves, without the network.
//
// The same philosophy as auth/fakegithub.ts: it enforces the rules the real one
// enforces, because those rules are what the lifecycle has to handle. A fake
// that accepts every check run proves the happy path and nothing else, and the
// happy path is not where this breaks. What breaks it is an installation that
// does not hold `checks: write`, which is the state EVERY installation is in
// today and will be in until a person clicks Accept.
//
// So permissions are opt in here. A fake with no granted permissions refuses
// exactly the way the real one does, and a test that wants the granted world
// has to say so.

import {
  GitHubApiError,
  GitHubPermissionError,
  grantRemedy,
  type CheckRunInput,
  type CommitRun,
  type InstallationNow,
  type InstalledRepository,
  type IssueComment,
  type OpenedPullRequest,
  type PullRequestInput,
  type PullRequestNow,
  type Pushers,
  type PutFileInput,
  type RepositoryApi,
  type WorkflowRunStatus,
} from './api.ts'

/** One file on one branch of one repository. */
export interface FakeFile {
  repository: string
  branch: string
  path: string
  content: string
}

export interface FakePullRequest extends OpenedPullRequest, PullRequestInput {
  repository: string
}

/** What the setup sweeper asked of the repository, in order. A test asserting
 *  that the sweeper made four calls and not five reads this rather than
 *  inferring it from the end state. */
export interface RecordedCall {
  method:
    | 'fileExists'
    | 'branchHead'
    | 'createBranch'
    | 'putFile'
    | 'createPullRequest'
  repository: string
  detail: string
}

export interface FakeCheckRun extends CheckRunInput {
  id: number
  repository: string
  installationId: number
  /** How many times this run has been written since it was created. The
   *  lifecycle promises one stable check per head and one check run per attempt,
   *  so a test can assert that a second push did not create a second run. */
  updates: number
  /** How many writes tried to move this run out of `completed` and were kept.
   *  Zero is the claim worth making: a caller reaching for that transition has
   *  found a GitHub that will not perform it. */
  refusedRegressions: number
}

export interface FakeComment extends IssueComment {
  repository: string
  issueNumber: number
  /** Every body this comment has ever held, oldest first. A test asserting
   *  that an old head did not overwrite a new one needs the history, not the
   *  final state. */
  history: string[]
}

export interface FakeWorkflowRun {
  id: number
  repository: string
  status: string
  conclusion: string | null
  headSha: string
  reruns: number
  /** Since when it has been open, for a run of a pull request. */
  openSince?: Date
  name?: string
  path?: string
  event?: string
}

export class FakeRepositoryApi implements RepositoryApi {
  private readonly granted = new Set<string>()
  private readonly checkRuns = new Map<number, FakeCheckRun>()
  private readonly comments = new Map<number, FakeComment>()
  private readonly runs = new Map<number, FakeWorkflowRun>()
  /** Keyed `repository@branch`, the commit the branch points at. */
  private readonly branches = new Map<string, string>()
  /** Keyed `repository@branch:path`. */
  private readonly files = new Map<string, FakeFile>()
  private readonly pulls: FakePullRequest[] = []
  readonly calls: RecordedCall[] = []
  readonly headPushers = new Map<string, number | null>()
  /** Pushes to a branch, keyed `repository@ref`, for pushes no webhook told us about. */
  readonly pushedBefore = new Map<string, { by: number; at: string }[]>()
  /** What GitHub would answer now, keyed `repository#number`. */
  readonly pullsNow = new Map<string, PullRequestNow>()
  /** An installation nobody put here is live, on no account a test asked about. */
  readonly installationsNow = new Map<number, InstallationNow>()
  readonly repositoriesNow = new Map<number, InstalledRepository[]>()
  /** Runs before each of the "now" answers, for the test in which something
   *  newer is handled between the question and the write. */
  beforeAnswering: (() => Promise<void>) | null = null
  private nextId = 1000
  private failure: { message: string; status: number } | null = null

  /** Grants a permission, the way a person accepting a request does. */
  grant(...permissions: string[]): void {
    for (const p of permissions) this.granted.add(p)
  }

  /** Takes one back, for the test that proves the degraded path. */
  revoke(permission: string): void {
    this.granted.delete(permission)
  }

  /** Makes the next call fail the way a network or a rate limit does, which is
   *  a different thing from a refusal and has to be handled differently. */
  breakWith(message: string, status = 502): void {
    this.failure = { message, status }
  }

  mend(): void {
    this.failure = null
  }

  /** Registers a workflow run, the way GitHub having started one does. */
  addWorkflowRun(run: Omit<FakeWorkflowRun, 'reruns'>): void {
    this.runs.set(run.id, { ...run, reruns: 0 })
  }

  finishWorkflowRun(id: number, conclusion: string): void {
    const run = this.runs.get(id)
    if (!run) throw new Error(`fakeapi: no workflow run ${id}`)
    run.status = 'completed'
    run.conclusion = conclusion
  }

  get checks(): readonly FakeCheckRun[] {
    return [...this.checkRuns.values()]
  }

  get issueComments(): readonly FakeComment[] {
    return [...this.comments.values()]
  }

  workflowRunById(id: number): FakeWorkflowRun | undefined {
    return this.runs.get(id)
  }

  /** Gives a repository a branch at a commit, the way a repository having a
   *  default branch does. The setup sweeper cannot start without one. */
  addBranch(repository: string, branch: string, sha: string): void {
    this.branches.set(`${repository}@${branch}`, sha)
  }

  /** Puts a file on a branch, the way a customer who already wrote their own
   *  workflow did. */
  addFile(file: FakeFile): void {
    this.files.set(`${file.repository}@${file.branch}:${file.path}`, file)
  }

  fileOn(repository: string, branch: string, path: string): FakeFile | undefined {
    return this.files.get(`${repository}@${branch}:${path}`)
  }

  branchSha(repository: string, branch: string): string | undefined {
    return this.branches.get(`${repository}@${branch}`)
  }

  get pullRequests(): readonly FakePullRequest[] {
    return this.pulls
  }

  private require(permission: string): void {
    if (this.failure) {
      const { message, status } = this.failure
      this.failure = null
      throw new GitHubApiError(message, status)
    }
    // Contents write implies read at GitHub, and a fake that made a test grant
    // both would be asking the test to know something the real one never asks.
    const held =
      this.granted.has(permission) ||
      (permission === 'contents: read' && this.granted.has('contents: write'))
    if (!held) {
      throw new GitHubPermissionError(permission, grantRemedy(permission))
    }
  }

  async fileExists(
    _installationId: number,
    repository: string,
    path: string,
    ref: string,
  ): Promise<boolean> {
    this.calls.push({ method: 'fileExists', repository, detail: `${path}@${ref}` })
    this.require('contents: read')
    return this.files.has(`${repository}@${ref}:${path}`)
  }

  async branchHead(_installationId: number, repository: string, branch: string): Promise<string> {
    this.calls.push({ method: 'branchHead', repository, detail: branch })
    this.require('contents: read')
    const sha = this.branches.get(`${repository}@${branch}`)
    if (!sha) throw new GitHubApiError(`no branch ${branch} in ${repository}`, 404)
    return sha
  }

  async createBranch(
    _installationId: number,
    repository: string,
    branch: string,
    sha: string,
  ): Promise<void> {
    this.calls.push({ method: 'createBranch', repository, detail: `${branch}@${sha}` })
    this.require('contents: write')
    // The real one answers 422 "Reference already exists" and the client
    // reuses the branch. The fake keeps the existing commit for the same
    // reason: a retry must not move a branch somebody has already pushed to.
    if (this.branches.has(`${repository}@${branch}`)) return
    this.branches.set(`${repository}@${branch}`, sha)
  }

  async putFile(_installationId: number, repository: string, input: PutFileInput): Promise<void> {
    this.calls.push({ method: 'putFile', repository, detail: `${input.path}@${input.branch}` })
    this.require('contents: write')
    if (!this.branches.has(`${repository}@${input.branch}`)) {
      throw new GitHubApiError(`no branch ${input.branch} in ${repository}`, 404)
    }
    this.files.set(`${repository}@${input.branch}:${input.path}`, {
      repository,
      branch: input.branch,
      path: input.path,
      content: input.content,
    })
  }

  async createPullRequest(
    _installationId: number,
    repository: string,
    input: PullRequestInput,
  ): Promise<OpenedPullRequest> {
    this.calls.push({ method: 'createPullRequest', repository, detail: `${input.head}->${input.base}` })
    this.require('pull requests: write')
    // GitHub refuses a second pull request with the same head and base, and
    // the client finds the open one instead. The fake does the same, because
    // a retry that opened a second pull request is the defect the sweeper's
    // idempotence is supposed to prevent.
    const open = this.pulls.find(
      (p) => p.repository === repository && p.head === input.head && p.base === input.base,
    )
    if (open) return { number: open.number, url: open.url }
    const number = this.nextId++
    const opened: FakePullRequest = {
      ...input,
      repository,
      number,
      url: `https://github.com/${repository}/pull/${number}`,
    }
    this.pulls.push(opened)
    return { number, url: opened.url }
  }

  async findCheckRun(
    _installationId: number,
    repository: string,
    headSha: string,
    name: string,
    externalId: string | null,
  ): Promise<number | null> {
    this.require('checks: write')
    // The MOST RECENT run of the name, which is what GitHub's own listing
    // returns by default and what it shows on the pull request, and only when it
    // is the attempt that was asked for. A fake that returned the oldest, or
    // returned any attempt's run, would let the code under test adopt a
    // completed check run and look correct doing it.
    let found: FakeCheckRun | null = null
    for (const run of this.checkRuns.values()) {
      if (run.repository !== repository || run.headSha !== headSha || run.name !== name) continue
      if (externalId !== null && run.externalId !== externalId) continue
      found = run
    }
    return found?.id ?? null
  }

  async rerunWorkflowRun(
    _installationId: number,
    _repository: string,
    runId: number,
  ): Promise<void> {
    this.require('actions: write')
    const run = this.runs.get(runId)
    if (!run) throw new GitHubApiError(`no workflow run ${runId}`, 404)
    if (run.status !== 'completed') {
      throw new GitHubApiError(`workflow run ${runId} is still going`, 409)
    }
    run.status = 'queued'
    run.conclusion = null
    run.reruns += 1
  }

  async createCheckRun(
    installationId: number,
    repository: string,
    input: CheckRunInput,
  ): Promise<number> {
    this.require('checks: write')
    const id = this.nextId++
    this.checkRuns.set(id, { ...input, id, repository, installationId, updates: 0, refusedRegressions: 0 })
    return id
  }

  async updateCheckRun(
    _installationId: number,
    _repository: string,
    checkRunId: number,
    input: CheckRunInput,
  ): Promise<void> {
    this.require('checks: write')
    const existing = this.checkRuns.get(checkRunId)
    if (!existing) throw new GitHubApiError(`no check run ${checkRunId}`, 404)
    // The head SHA of a check run is immutable at GitHub, and a caller trying
    // to move one is a caller that has confused two commits. Refusing here is
    // what makes that a test failure instead of a silently wrong check.
    if (existing.headSha !== input.headSha) {
      throw new GitHubApiError(
        `check run ${checkRunId} is for ${existing.headSha} and was updated with ${input.headSha}`,
        422,
      )
    }
    // A CHECK RUN THAT HAS CONCLUDED DOES NOT GO BACK, AND THIS FAKE SAYS SO.
    //
    // GitHub's own reset on a rerequest is the check SUITE's, and its
    // documentation is explicit that "the check run itself is not updated"; the
    // one way anybody has found to make a concluded run read as running again is
    // to create another with the same name. So a PATCH that carries a status of
    // queued or in_progress and no conclusion is taken here the way it is taken
    // there: the title and summary are written, and the status and the
    // conclusion stay exactly as they were.
    //
    // Modelled rather than refused, because "ignored" is the weaker assumption
    // of the two and a design that is right under it is right under a refusal
    // too. What it costs to leave out is the whole point of this comment: with
    // Object.assign alone a test could watch a completed check run move back to
    // in_progress, believe a re-run was visible on the pull request, and ship a
    // green tick that outlived the attempt it was about.
    if (existing.status === 'completed' && !input.conclusion) {
      Object.assign(existing, input, {
        status: existing.status,
        conclusion: existing.conclusion,
        refusedRegressions: existing.refusedRegressions + 1,
        updates: existing.updates + 1,
      })
      return
    }
    Object.assign(existing, input, { updates: existing.updates + 1 })
  }

  async findComment(
    _installationId: number,
    repository: string,
    issueNumber: number,
    marker: string,
  ): Promise<IssueComment | null> {
    this.require('pull requests: write')
    for (const comment of this.comments.values()) {
      if (comment.repository !== repository || comment.issueNumber !== issueNumber) continue
      if (comment.body.includes(marker)) return { id: comment.id, body: comment.body }
    }
    return null
  }

  async createComment(
    _installationId: number,
    repository: string,
    issueNumber: number,
    body: string,
  ): Promise<number> {
    this.require('pull requests: write')
    const id = this.nextId++
    this.comments.set(id, { id, repository, issueNumber, body, history: [body] })
    return id
  }

  async updateComment(
    _installationId: number,
    _repository: string,
    commentId: number,
    body: string,
  ): Promise<void> {
    this.require('pull requests: write')
    const comment = this.comments.get(commentId)
    if (!comment) throw new GitHubApiError(`no comment ${commentId}`, 404)
    comment.body = body
    comment.history.push(body)
  }

  /** Deletes a comment, the way a person clicking delete does. The lifecycle
   *  has to survive it: the id it remembers stops resolving. */
  deleteComment(commentId: number): void {
    this.comments.delete(commentId)
  }

  async workflowRun(
    _installationId: number,
    _repository: string,
    runId: number,
  ): Promise<WorkflowRunStatus | null> {
    this.require('actions: read')
    const run = this.runs.get(runId)
    if (!run) return null
    return {
      id: run.id, status: run.status, conclusion: run.conclusion, headSha: run.headSha,
      runAttempt: run.reruns + 1,
    }
  }

  async pushers(
    _installationId: number, repository: string, ref: string, sha: string, since: string | null,
  ): Promise<Pushers> {
    this.require('contents: read')
    const before = this.pushedBefore.get(`${repository}@${ref}`) ?? []
    return {
      head: this.headPushers.get(`${repository}@${ref}:${sha}`) ?? null,
      all: before.filter((push) => since === null || push.at >= since).map((push) => push.by),
    }
  }

  async pullRequestNow(
    _installationId: number,
    repository: string,
    number: number,
  ): Promise<PullRequestNow | null> {
    this.require('pull requests: write')
    const answer = structuredClone(this.pullsNow.get(`${repository}#${number}`) ?? null)
    await this.beforeAnswering?.()
    return answer
  }

  /**
   * Makes GitHub be as an event says it is, which is what is true at the moment
   * an event happens. A test about an old event does not call this for it.
   */
  happened(event: string, payload: Record<string, unknown>): void {
    type Repo = Partial<InstalledRepository> & { owner?: { login?: string } }
    const installation = payload.installation as { id?: number; account?: { login?: string } } | undefined
    const id = installation?.id
    if (typeof id !== 'number') return
    const repo = payload.repository as Repo | undefined
    const login =
      installation?.account?.login ??
      (payload.organization as { login?: string } | undefined)?.login ?? repo?.owner?.login ?? null
    const action = payload.action
    const full = (r: Repo): InstalledRepository => ({
      id: r.id!, full_name: r.full_name!, private: r.private ?? true,
      default_branch: r.default_branch ?? 'main', archived: r.archived ?? false,
    })
    const covers = (gone: Repo[], come: Repo[]) => {
      const left = [...gone, ...come].map((r) => r.id)
      this.repositoriesNow.set(id, [
        ...(this.repositoriesNow.get(id) ?? []).filter((r) => !left.includes(r.id)),
        ...come.map(full),
      ])
    }
    if (event === 'installation') {
      this.installationsNow.set(
        id,
        action === 'deleted'
          ? { state: 'gone', login: null }
          : { state: action === 'suspend' ? 'suspended' : 'live', login },
      )
      covers([], (payload.repositories as Repo[] | undefined) ?? [])
    } else if (event === 'installation_repositories' || event === 'repository') {
      if (action === 'transferred' && repo) {
        for (const [other, held] of this.repositoriesNow) {
          this.repositoriesNow.set(other, held.filter((r) => r.id !== repo.id))
        }
        // An installation stays on its account, whoever owns the repository now.
        const on = this.installationsNow.get(id)?.login
        if (on && on !== login) return
      }
      this.installationsNow.set(id, { state: 'live', login })
      if (event === 'repository' && repo) {
        if (action === 'deleted') covers([repo], [])
        else covers([], [{ ...repo, archived: action === 'archived' }])
      } else {
        covers(
          (payload.repositories_removed as Repo[] | undefined) ?? [],
          (payload.repositories_added as Repo[] | undefined) ?? [],
        )
      }
    } else if (event === 'pull_request' && repo?.full_name) {
      const pr = payload.pull_request as {
        user?: { id?: number; login?: string } | null; merged_at?: string; merged_by?: { login?: string } | null
        number?: number; title?: string; draft?: boolean; state?: string; merged?: boolean
        labels?: { name: string }[]
        head?: { sha?: string; ref?: string; repo?: { full_name?: string } | null }
        base?: { ref?: string }
      } | undefined
      const number = pr?.number ?? (payload.number as number | undefined)
      if (!pr?.head?.sha || typeof number !== 'number') return
      const key = `${repo.full_name}#${number}`
      const label = (payload.label as { name?: string } | undefined)?.name
      const labels = new Set(pr.labels?.map((l) => l.name) ?? this.pullsNow.get(key)?.labels ?? [])
      if (label && action === 'labeled') labels.add(label)
      if (label && action === 'unlabeled') labels.delete(label)
      this.pullsNow.set(key, {
        authorId: typeof pr.user?.id === 'number' ? pr.user.id : null,
        authorLogin: pr.user?.login, mergedAt: pr.merged_at, mergedBy: pr.merged_by?.login,
        number, title: pr.title ?? null, draft: pr.draft ?? false, merged: pr.merged ?? false,
        state: pr.state === 'closed' ? 'closed' : 'open', labels: [...labels],
        head: { sha: pr.head.sha, ref: pr.head.ref ?? '', repository: pr.head.repo?.full_name ?? null },
        base: { ref: pr.base?.ref ?? '', repository: repo.full_name },
      })
    }
  }

  async installationNow(installationId: number): Promise<InstallationNow> {
    const answer = this.installationsNow.get(installationId) ?? { state: 'live' as const, login: null }
    await this.beforeAnswering?.()
    return answer
  }

  async repositoryNow(installationId: number, repositoryId: number): Promise<InstalledRepository | null> {
    return (await this.installedRepositories(installationId)).find((r) => r.id === repositoryId) ?? null
  }

  async installedRepositories(installationId: number): Promise<InstalledRepository[]> {
    const answer = structuredClone(this.repositoriesNow.get(installationId) ?? [])
    await this.beforeAnswering?.()
    return answer
  }

  async workflowRunsFor(
    _installationId: number,
    repository: string,
    headSha: string,
  ): Promise<CommitRun[]> {
    this.require('actions: read')
    return [...this.runs.values()]
      .filter((r) => r.repository === repository && r.headSha === headSha)
      .reverse()
      .map((r) => ({
        id: r.id, status: r.status, conclusion: r.conclusion, headSha: r.headSha,
        runAttempt: r.reruns + 1, name: r.name, path: r.path, event: r.event,
      }))
  }

  async unfinishedSince(
    _installationId: number,
    repository: string,
    headSha: string,
  ): Promise<Date | null> {
    this.require('actions: read')
    const open = [...this.runs.values()].filter(
      (r) => r.repository === repository && r.headSha === headSha && r.status !== 'completed' && r.openSince,
    )
    return open.map((r) => r.openSince!).sort((a, b) => a.getTime() - b.getTime())[0] ?? null
  }
}
