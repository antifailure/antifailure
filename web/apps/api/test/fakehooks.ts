// A GitHub that delivers webhooks the way the real one does, over HTTP.
//
// It keeps a log of its deliveries, offers that log to the App, and sends one
// again when the App asks. IT NEVER SENDS ANYTHING AGAIN BY ITSELF, because
// GitHub does not: "GitHub does not automatically redeliver failed deliveries."
// A fake that retried would prove a control plane that loses events correct.
//
// What it copies from GitHub on purpose, because each one is a way to be wrong:
//
//   the ids        past what a JavaScript number holds exactly, and written into
//                  the JSON as numbers. A reader that rounds one asks for a
//                  delivery that never existed.
//   the guid       the same on every attempt at one event.
//   the log        newest first, in pages, and only three days of it.
//   the login      the App's own JWT, checked against its key.
//   ten seconds    after that the delivery counts as failed, whatever the
//                  handler goes on to do.

import { createHmac, createPublicKey, createVerify, generateKeyPairSync, randomUUID } from 'node:crypto'
import { createServer, type IncomingMessage, type Server, type ServerResponse } from 'node:http'
import type { AddressInfo } from 'node:net'

const DAY_MS = 24 * 60 * 60 * 1000
export const FAKE_RETENTION_MS = 3 * DAY_MS

export interface FakeAttempt {
  /** Text, because it does not fit a number. */
  id: string
  guid: string
  event: string
  action: string | null
  body: string
  deliveredAt: Date
  redelivery: boolean
  status: string
  statusCode: number
  /** What the control plane said. */
  answer: string
}

export interface FakePull {
  number: number
  title: string
  state: 'open' | 'closed'
  user?: { login: string }
  merged_by?: { login: string }
  merged_at?: string
  merged: boolean
  draft: boolean
  sha: string
  ref: string
  headRepository: string | null
  labels: string[]
}

export interface FakeRepo {
  id: number
  full_name: string
  private: boolean
  default_branch: string
  archived: boolean
}

export interface FakeRun {
  id: number
  status: string
  conclusion: string | null
  head_sha: string
  run_attempt: number
  name?: string
  path?: string
  event?: string
}

export class FakeHooks {
  readonly appId = '424242'
  readonly secret = 'a-webhook-secret-for-tests'
  readonly privateKey: string
  private readonly publicKey: string
  private server: Server | null = null
  private readonly now: () => Date
  private next = 3839993231035072513n

  /** Where deliveries go. Changing it is what a deploy looks like from here. */
  target = ''
  /** Shortened by a test that does not want to wait ten seconds. */
  timeoutMs = 10_000
  pageSize = 100

  readonly log: FakeAttempt[] = []
  /** The delivery ids the App asked for again, in order. */
  readonly asked: string[] = []
  /** Every request, as `METHOD /path`. */
  readonly requests: string[] = []
  readonly pulls = new Map<string, FakePull>()
  readonly runs = new Map<number, FakeRun>()
  /** One without `createdAt` was made just now. */
  readonly installations = new Map<number, { login: string; suspended: boolean; repos: FakeRepo[]; createdAt?: Date }>()
  /** Repositories no installation covers. */
  readonly elsewhere: FakeRepo[] = []
  readonly checks: { id: number; head_sha: string; status: string; conclusion: string | null; external_id: string | null }[] = []
  readonly comments: { id: number; issue: number; body: string }[] = []

  /** Answers a request itself when it returns true, for refusals and stalls. */
  intercept: ((method: string, path: string, res: ServerResponse) => boolean | Promise<boolean>) | null = null

  private readonly sending = new Set<Promise<unknown>>()

  constructor(now: () => Date = () => new Date()) {
    this.now = now
    const pair = generateKeyPairSync('rsa', {
      modulusLength: 2048,
      publicKeyEncoding: { type: 'spki', format: 'pem' },
      privateKeyEncoding: { type: 'pkcs1', format: 'pem' },
    })
    this.privateKey = pair.privateKey
    this.publicKey = pair.publicKey
  }

  get base(): string {
    const address = this.server!.address() as AddressInfo
    return `http://127.0.0.1:${address.port}`
  }

  async start(): Promise<void> {
    this.server = createServer((req, res) => {
      void this.answer(req, res).catch((err) => {
        if (!res.headersSent) res.writeHead(500)
        res.end(String(err))
      })
    })
    await new Promise<void>((resolve) => this.server!.listen(0, '127.0.0.1', resolve))
  }

  async stop(): Promise<void> {
    await this.settled()
    this.server?.closeAllConnections()
    await new Promise<void>((resolve) => this.server?.close(() => resolve()) ?? resolve())
  }

  /** Waits for every delivery that is on its way. */
  async settled(): Promise<void> {
    while (this.sending.size > 0) await Promise.allSettled([...this.sending])
  }

  /** Something happened on GitHub. One attempt, and never a second by itself. */
  async emit(event: string, payload: Record<string, unknown>): Promise<FakeAttempt> {
    return this.send({
      guid: randomUUID(),
      event,
      action: typeof payload.action === 'string' ? payload.action : null,
      body: JSON.stringify(payload),
      redelivery: false,
    })
  }

  /** The Redeliver button, and what the App's own request does. */
  redeliver(id: string): Promise<FakeAttempt> | null {
    const original = this.log.find((a) => a.id === id && this.kept(a))
    if (!original) return null
    return this.send({ ...original, redelivery: true })
  }

  attemptsOf(guid: string): FakeAttempt[] {
    return this.log.filter((a) => a.guid === guid)
  }

  private kept(a: FakeAttempt): boolean {
    return this.now().getTime() - a.deliveredAt.getTime() < FAKE_RETENTION_MS
  }

  private send(
    what: Pick<FakeAttempt, 'guid' | 'event' | 'action' | 'body' | 'redelivery'>,
  ): Promise<FakeAttempt> {
    const work = (async () => {
      const deliveredAt = this.now()
      let status = 'OK'
      let statusCode = 0
      let answer = ''
      try {
        const res = await fetch(`${this.target}/webhooks/github`, {
          method: 'POST',
          signal: AbortSignal.timeout(this.timeoutMs),
          headers: {
            'content-type': 'application/json',
            'x-github-event': what.event,
            'x-github-delivery': what.guid,
            'x-hub-signature-256':
              'sha256=' + createHmac('sha256', this.secret).update(what.body, 'utf8').digest('hex'),
          },
          body: what.body,
        })
        answer = await res.text()
        statusCode = res.status
        if (!res.ok) status = `Invalid HTTP Response: ${res.status}`
      } catch (err) {
        status = err instanceof Error && err.name === 'TimeoutError' ? 'timed out' : 'failed to connect to host'
      }
      this.next += 1n
      const attempt: FakeAttempt = {
        guid: what.guid, event: what.event, action: what.action, body: what.body,
        redelivery: what.redelivery, id: String(this.next), deliveredAt, status, statusCode, answer,
      }
      this.log.push(attempt)
      return attempt
    })()
    this.sending.add(work)
    void work.finally(() => this.sending.delete(work))
    return work
  }

  private isTheApp(req: IncomingMessage): boolean {
    const token = (req.headers.authorization ?? '').replace(/^Bearer /, '')
    const [head, body, signature] = token.split('.')
    if (!head || !body || !signature) return false
    const claims = JSON.parse(Buffer.from(body, 'base64url').toString('utf8')) as { iss?: string }
    return (
      claims.iss === this.appId &&
      createVerify('RSA-SHA256')
        .update(`${head}.${body}`)
        .verify(createPublicKey(this.publicKey), Buffer.from(signature, 'base64url'))
    )
  }

  private async answer(req: IncomingMessage, res: ServerResponse): Promise<void> {
    const url = new URL(req.url ?? '/', this.base)
    const method = req.method ?? 'GET'
    const path = url.pathname
    this.requests.push(`${method} ${path}`)
    const chunks: Buffer[] = []
    for await (const chunk of req) chunks.push(chunk as Buffer)
    const input = chunks.length ? (JSON.parse(Buffer.concat(chunks).toString('utf8')) as Record<string, unknown>) : {}
    if (this.intercept && (await this.intercept(method, path, res))) return

    const json = (status: number, body: unknown, headers: Record<string, string> = {}) => {
      res.writeHead(status, { 'content-type': 'application/json', ...headers })
      res.end(typeof body === 'string' ? body : JSON.stringify(body))
    }
    const missing = () => json(404, { message: 'Not Found' })

    if (path.startsWith('/app/')) {
      if (!this.isTheApp(req)) return json(401, { message: 'A JSON web token could not be decoded' })
      if (method === 'GET' && path === '/app/hook/deliveries') return this.page(url, json)
      const again = /^\/app\/hook\/deliveries\/(\d+)\/attempts$/.exec(path)
      if (method === 'POST' && again) {
        this.asked.push(again[1]!)
        return this.redeliver(again[1]!) ? json(202, {}) : missing()
      }
      const token = /^\/app\/installations\/(\d+)\/access_tokens$/.exec(path)
      if (method === 'POST' && token) {
        const held = this.installations.get(Number(token[1]))
        if (!held) return missing()
        if (held.suspended) return json(403, { message: 'This installation has been suspended' })
        return json(201, {
          token: `installation-${token[1]}`,
          expires_at: new Date(this.now().getTime() + 60 * 60 * 1000).toISOString(),
        })
      }
      const one = /^\/app\/installations\/(\d+)$/.exec(path)
      if (method === 'GET' && one) {
        const held = this.installations.get(Number(one[1]))
        if (!held) return missing()
        return json(200, {
          id: Number(one[1]),
          account: { login: held.login, type: 'Organization' },
          created_at: (held.createdAt ?? this.now()).toISOString(),
          suspended_at: held.suspended ? this.now().toISOString() : null,
        })
      }
      return missing()
    }

    const covering = /^\/repos\/([^/]+\/[^/]+)\/installation$/.exec(path)
    if (method === 'GET' && covering) {
      if (!this.isTheApp(req)) return json(401, { message: 'A JSON web token could not be decoded' })
      for (const [id, one] of this.installations) {
        if (one.repos.some((r) => r.full_name === covering[1])) return json(200, { id, permissions: {} })
      }
      return missing()
    }

    const installationId = Number(/installation-(\d+)/.exec(req.headers.authorization ?? '')?.[1])
    const held = this.installations.get(installationId)
    if (!held) return json(401, { message: 'Bad credentials' })

    if (method === 'GET' && path === '/installation/repositories') {
      const size = Number(url.searchParams.get('per_page') ?? 30)
      const page = Number(url.searchParams.get('page') ?? 1)
      return json(200, {
        total_count: held.repos.length,
        repositories: held.repos.slice((page - 1) * size, page * size),
      })
    }

    const byId = /^\/repositories\/(\d+)$/.exec(path)
    if (method === 'GET' && byId) {
      // Any token may read a public repository, covered or not, as at GitHub.
      const all = [...[...this.installations.values()].flatMap((i) => i.repos), ...this.elsewhere]
      const found = all.find((r) => r.id === Number(byId[1]))
      return found && (!found.private || held.repos.includes(found)) ? json(200, found) : missing()
    }

    const inRepo = /^\/repos\/([^/]+\/[^/]+)(\/.*)$/.exec(path)
    if (!inRepo) return missing()
    const repository = decodeURIComponent(inRepo[1]!)
    const rest = inRepo[2]!

    const pull = /^\/pulls\/(\d+)$/.exec(rest)
    if (method === 'GET' && pull) {
      const pr = this.pulls.get(`${repository}#${pull[1]}`)
      return pr ? json(200, this.pullBody(repository, pr)) : missing()
    }
    if (method === 'GET' && rest === '/actions/runs') {
      const sha = url.searchParams.get('head_sha')
      const runs = [...this.runs.values()].filter((r) => r.head_sha === sha).reverse()
      return json(200, { total_count: runs.length, workflow_runs: runs })
    }
    const run = /^\/actions\/runs\/(\d+)(\/\w+)?$/.exec(rest)
    if (run) {
      const found = this.runs.get(Number(run[1]))
      if (!found) return missing()
      if (method === 'GET') return json(200, found)
      if (run[2] === '/rerun') {
        if (found.status !== 'completed') return json(403, { message: 'This workflow is already running' })
        Object.assign(found, { status: 'queued', conclusion: null, run_attempt: found.run_attempt + 1 })
        return json(201, {})
      }
      return json(202, {})
    }
    if (method === 'GET' && /^\/commits\/\w+\/check-runs$/.test(rest)) {
      const sha = rest.split('/')[2]!
      const runs = this.checks.filter((c) => c.head_sha === sha).reverse()
      return json(200, { total_count: runs.length, check_runs: runs })
    }
    if (method === 'POST' && rest === '/check-runs') {
      const check = {
        id: 1000 + this.checks.length,
        head_sha: String(input.head_sha),
        status: String(input.status),
        conclusion: (input.conclusion as string | undefined) ?? null,
        external_id: (input.external_id as string | undefined) ?? null,
      }
      this.checks.push(check)
      return json(201, check)
    }
    const patch = /^\/check-runs\/(\d+)$/.exec(rest)
    if (method === 'PATCH' && patch) {
      const check = this.checks.find((c) => c.id === Number(patch[1]))
      if (!check) return missing()
      if (check.status !== 'completed' || input.conclusion) {
        check.status = String(input.status)
        check.conclusion = (input.conclusion as string | undefined) ?? null
      }
      return json(200, check)
    }
    const thread = /^\/issues\/(\d+)\/comments$/.exec(rest)
    if (thread && method === 'GET') {
      return json(200, this.comments.filter((c) => c.issue === Number(thread[1])))
    }
    if (thread && method === 'POST') {
      const comment = { id: 5000 + this.comments.length, issue: Number(thread[1]), body: String(input.body) }
      this.comments.push(comment)
      return json(201, comment)
    }
    const edit = /^\/issues\/comments\/(\d+)$/.exec(rest)
    if (edit && method === 'PATCH') {
      const comment = this.comments.find((c) => c.id === Number(edit[1]))
      if (!comment) return missing()
      comment.body = String(input.body)
      return json(200, comment)
    }
    return missing()
  }

  private page(url: URL, json: (status: number, body: unknown, headers?: Record<string, string>) => void): void {
    const size = Math.min(Number(url.searchParams.get('per_page') ?? 30), this.pageSize)
    const cursor = url.searchParams.get('cursor')
    const all = this.log
      .filter((a) => this.kept(a))
      .sort((a, b) => b.deliveredAt.getTime() - a.deliveredAt.getTime() || (BigInt(b.id) > BigInt(a.id) ? 1 : -1))
    let from = 0
    if (cursor) {
      from = all.findIndex((a) => `v1_${a.id}` === cursor)
      if (from < 0) return json(422, { message: 'Invalid cursor' })
    }
    const shown = all.slice(from, from + size)
    const after = all[from + size]
    // Written by hand, because an id past 2^53 has to reach the wire as the
    // number it is and JSON.stringify cannot be given one.
    const body = `[${shown
      .map(
        (a) =>
          `{"id":${a.id},"guid":"${a.guid}","delivered_at":"${a.deliveredAt.toISOString()}",` +
          `"redelivery":${a.redelivery},"duration":0.2,"status":${JSON.stringify(a.status)},` +
          `"status_code":${a.statusCode},"event":"${a.event}","action":${JSON.stringify(a.action)},` +
          `"installation_id":${(JSON.parse(a.body) as { installation?: { id?: number } }).installation?.id ?? null},"repository_id":null,"throttled_at":null}`,
      )
      .join(',')}]`
    json(200, body, after ? { link: `<${this.base}/app/hook/deliveries?per_page=${size}&cursor=v1_${after.id}>; rel="next"` } : {})
  }

  private repoNamed(name: string): FakeRepo | undefined {
    return [...[...this.installations.values()].flatMap((i) => i.repos), ...this.elsewhere].find((r) => r.full_name === name)
  }

  private pullBody(repository: string, pr: FakePull): Record<string, unknown> {
    return {
      number: pr.number,
      title: pr.title,
      state: pr.state,
      user: pr.user, merged_by: pr.merged_by, merged_at: pr.merged_at,
      merged: pr.merged,
      draft: pr.draft,
      updated_at: this.now().toISOString(),
      labels: pr.labels.map((name) => ({ name })),
      head: { sha: pr.sha, ref: pr.ref, repo: pr.headRepository ? { full_name: pr.headRepository } : null },
      base: { ref: 'main', repo: { id: this.repoNamed(repository)?.id, full_name: repository } },
    }
  }

  /** The body of a pull_request event, from the pull request as it is now. */
  pullEvent(action: string, repository: string, installationId: number, number: number, extra: Record<string, unknown> = {}): Record<string, unknown> {
    const pr = this.pulls.get(`${repository}#${number}`)!
    const owner = repository.split('/')[0]!
    return {
      action,
      number,
      pull_request: this.pullBody(repository, pr),
      repository: { full_name: repository, owner: { login: owner, type: 'Organization' } },
      organization: { login: owner },
      installation: { id: installationId },
      sender: { login: 'maintainer' },
      ...extra,
    }
  }
}
