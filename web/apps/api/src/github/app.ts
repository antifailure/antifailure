// Acting as the GitHub App, rather than as a person.
//
// Three credentials, three lifetimes, and keeping them straight is most of what
// this file is for.
//
// The PRIVATE KEY is permanent and is the App's identity. It signs a JWT that
// proves "I am App 4756201" and nothing more: a JWT can list installations and
// mint tokens, and it cannot read a line of anybody's code.
//
// The APP JWT lives ten minutes. GitHub refuses one older than that, and it
// refuses one issued in the future, which is why `iat` is backdated by a minute
// rather than set to now. Clock skew between this container and GitHub is not
// hypothetical: it is the single most common cause of a 401 here, and the error
// GitHub returns for it says nothing about clocks.
//
// The INSTALLATION TOKEN lives an hour and is the one that can read a
// repository. It is scoped to one installation, so a token for one customer's
// installation cannot touch another's, and that is the property that makes it
// safe to hold in memory.
//
// Nothing here writes a credential anywhere. The key comes from the
// environment, the tokens live in a Map, and the process dying loses all of it,
// which is the correct amount of persistence for something that expires in an
// hour.

import { createPrivateKey, createSign, timingSafeEqual, createHmac } from 'node:crypto'
import type { Clock } from '../clock.ts'
import type { InstallationNow } from './api.ts'
import {
  GitHubError, GitHubUnavailable, gitHubAnswered, gitHubIsBusy, reachGitHub, readGitHub,
  type InstalledOn,
} from '../auth/github.ts'

/**
 * GitHub would not deal with this control plane as its App.
 *
 * A GitHubError, because the routes turn that class into an answer and this is
 * one: somebody has to look at the App's settings. While it was a class of its
 * own nothing caught it, and a wrong App ID reached the console as the control
 * plane having broken. GitHub's raw body is the `cause` and never the message.
 */
export class GitHubAppError extends GitHubError {
  /** What the failure store groups it under. */
  override readonly name = 'GitHubAppError'
}

export interface AppConfig {
  /** The numeric App ID from the App's settings page. */
  appId: string
  /** The PEM GitHub generated. PKCS#1 or PKCS#8; Node reads both. */
  privateKey: string
  /** The webhook secret, for verifying deliveries. */
  webhookSecret: string
  apiBase?: string
}

/**
 * Reads the App's configuration, or returns null when it is not configured.
 *
 * Null rather than throwing, because an installation without a GitHub App is a
 * supported state: the control plane serves, sign-in works, and the parts that
 * need an App say so. A self-hosted operator who has not created one yet should
 * get a working control plane and a clear message, not a crash loop.
 */
export function appConfigFrom(env: Record<string, string | undefined>): AppConfig | null {
  const appId = (env.AF_GITHUB_APP_ID ?? '').trim()
  const privateKey = normalisePem(env.AF_GITHUB_APP_PRIVATE_KEY ?? '')
  const webhookSecret = (env.AF_GITHUB_APP_WEBHOOK_SECRET ?? '').trim()
  if (!appId && !privateKey && !webhookSecret) return null
  if (!appId || !privateKey || !webhookSecret) {
    // Partial is refused rather than half-enabled. A webhook secret with no
    // private key produces an endpoint that verifies deliveries and can do
    // nothing with them, which looks like it is working.
    throw new GitHubAppError(
      'The GitHub App is half configured. AF_GITHUB_APP_ID, AF_GITHUB_APP_PRIVATE_KEY ' +
        'and AF_GITHUB_APP_WEBHOOK_SECRET are needed together, or none of them.',
    )
  }
  return { appId, privateKey, webhookSecret, apiBase: env.AF_GITHUB_API_BASE }
}

/**
 * Puts a PEM back together after an environment variable has flattened it.
 *
 * A PEM is multi-line and most ways of getting one into a container are not.
 * Docker `-e`, a Kubernetes secret edited by hand, and a shell that lost the
 * quoting all turn the newlines into the two characters backslash-n, and the
 * resulting string is a valid-looking key that Node refuses with
 * "error:1E08010C:DECODER routines::unsupported" -- a message that sends
 * whoever reads it to the wrong place entirely.
 */
export function normalisePem(raw: string): string {
  const value = raw.trim()
  if (!value) return ''
  // Base64 with no header is also accepted, because it is the one encoding that
  // survives every transport unchanged.
  if (!value.includes('-----BEGIN')) {
    try {
      const decoded = Buffer.from(value, 'base64').toString('utf8')
      if (decoded.includes('-----BEGIN')) return decoded.trim() + '\n'
    } catch {
      // Not base64. Fall through and let the caller fail on the real value.
    }
    return value
  }
  return value.replace(/\\n/g, '\n').trim() + '\n'
}

/** A JWT proving this process holds the App's private key. */
export function appJwt(config: AppConfig, clock: Clock): string {
  const now = Math.floor(clock.now().getTime() / 1000)
  const header = { alg: 'RS256', typ: 'JWT' }
  const payload = {
    // Backdated by a minute. GitHub refuses a token issued in the future, and
    // a container whose clock is a few seconds ahead is ordinary.
    iat: now - 60,
    // Nine minutes, not ten. Ten is the maximum GitHub accepts, so asking for
    // exactly ten is asking to be refused the moment either clock disagrees.
    exp: now + 540,
    iss: config.appId,
  }
  const signingInput = `${base64url(JSON.stringify(header))}.${base64url(JSON.stringify(payload))}`

  let key
  try {
    key = createPrivateKey(config.privateKey)
  } catch (err) {
    throw new GitHubAppError(
      'AF_GITHUB_APP_PRIVATE_KEY is not a private key Node can read. It should be the ' +
        'PEM GitHub generated, newlines and all, or that PEM base64 encoded.',
      { cause: err },
    )
  }
  const signature = createSign('RSA-SHA256').update(signingInput).sign(key)
  return `${signingInput}.${signature.toString('base64url')}`
}

function base64url(s: string): string {
  return Buffer.from(s, 'utf8').toString('base64url')
}

interface CachedToken {
  token: string
  expiresAt: number
}

/**
 * Mints and reuses installation tokens.
 *
 * Cached because GitHub rate limits token creation, and because a page that
 * lists ten repositories would otherwise mint ten tokens. Expired a minute
 * early on purpose: a token that is valid when this process checks it and
 * expired when GitHub checks it produces a 401 in the middle of an operation,
 * and a minute is longer than any request here takes.
 */
export class InstallationTokens {
  private readonly config: AppConfig
  private readonly clock: Clock
  private readonly fetchImpl: typeof fetch
  private readonly cache = new Map<number, CachedToken>()

  constructor(config: AppConfig, clock: Clock, fetchImpl: typeof fetch = fetch) {
    this.config = config
    this.clock = clock
    this.fetchImpl = fetchImpl
  }

  get apiBase(): string {
    return this.config.apiBase ?? 'https://api.github.com'
  }

  async for(installationId: number, signal?: AbortSignal): Promise<string> {
    signal?.throwIfAborted()
    const now = this.clock.now().getTime()
    const cached = this.cache.get(installationId)
    if (cached && cached.expiresAt - 60_000 > now) return cached.token

    const res = await reachGitHub(
      this.fetchImpl,
      new URL(`/app/installations/${installationId}/access_tokens`, this.apiBase),
      {
        method: 'POST',
        signal,
        headers: {
          authorization: `Bearer ${appJwt(this.config, this.clock)}`,
          accept: 'application/vnd.github+json',
          'x-github-api-version': '2022-11-28',
        },
      },
      // A token nobody received changed nothing anybody can see, so losing the
      // answer to this POST leaves no doubt about whether work was started.
      false,
    )
    if (!res.ok) {
      const body = await res.text().catch(() => '')
      if (gitHubIsBusy(res, body)) {
        throw new GitHubUnavailable(
          `GitHub would not issue an access token just now (${res.status})`,
          { mayHaveActed: false, cause: gitHubAnswered(res, body) },
        )
      }
      // 404 here is the confusing one and is called out: GitHub answers 404 for
      // an installation this App cannot see, which is what a wrong App ID looks
      // like, not what a missing installation looks like.
      const hint =
        res.status === 404
          ? ' A 404 here usually means the App ID does not match the private key, not that the installation is gone.'
          : ''
      throw new GitHubAppError(
        `GitHub refused this control plane's GitHub App when it asked for access to ` +
          `installation ${installationId} (${res.status}). The App's settings need looking at: ` +
          `AF_GITHUB_APP_ID and AF_GITHUB_APP_PRIVATE_KEY on the control plane have to belong to ` +
          `the same App, and on GitHub the installation has to exist and not be suspended.${hint}`,
        { cause: gitHubAnswered(res, body) },
      )
    }
    const json = await readGitHub<{ token: string; expires_at: string }>(res, signal)
    this.cache.set(installationId, {
      token: json.token,
      expiresAt: new Date(json.expires_at).getTime(),
    })
    return json.token
  }

  /**
   * The installation covering a repository, or null when there is none.
   *
   * The App JWT, not an installation token, because only the App may ask which
   * installations exist. That is also what makes this the one honest answer to
   * "was this App granted Actions write here": the response carries the
   * permissions GitHub actually recorded for the installation, which is not
   * the same set the App declares. An App can declare `actions: write` and
   * every existing installation still hold none of it, because widening an
   * App's permissions asks each installation to accept the new grant and
   * changes nothing until somebody does.
   *
   * Not cached. It is read on a failure path and on a page load, both of them
   * rare next to the token this class exists for, and a cached permission map
   * would keep telling somebody their grant is missing for an hour after they
   * granted it, which is the moment they are most likely to be looking.
   */
  async onRepository(repository: string, signal?: AbortSignal): Promise<InstalledOn | null> {
    signal?.throwIfAborted()
    const path = `/repos/${repository.split('/').map(encodeURIComponent).join('/')}/installation`
    const res = await reachGitHub(this.fetchImpl, new URL(path, this.apiBase), {
      signal,
      headers: {
        authorization: `Bearer ${appJwt(this.config, this.clock)}`,
        accept: 'application/vnd.github+json',
        'x-github-api-version': '2022-11-28',
      },
    })
    // 404 is the answer, not a failure: it is what GitHub says for a
    // repository this App holds no installation on, and for one that does not
    // exist. The caller separates those with a second question.
    if (res.status === 404) return null
    if (!res.ok) {
      const body = await res.text().catch(() => '')
      throw new GitHubAppError(
        `GitHub refused to say which installation covers ${repository}: ${res.status}.`,
        { cause: gitHubAnswered(res, body) },
      )
    }
    const json = await readGitHub<{ id: number; permissions?: Record<string, string> }>(
      res,
      signal,
    )
    return { id: json.id, permissions: json.permissions ?? {} }
  }

  /**
   * Whether an installation exists and may be used, as GitHub has it now.
   *
   * Asked for an event that arrived late. An old "created" says the App is
   * installed, and by the time it is handled the owner may have suspended or
   * removed it, which is not something an old event may undo.
   */
  async now(installationId: number): Promise<InstallationNow> {
    const res = await reachGitHub(
      this.fetchImpl,
      new URL(`/app/installations/${installationId}`, this.apiBase),
      {
        headers: {
          authorization: `Bearer ${appJwt(this.config, this.clock)}`,
          accept: 'application/vnd.github+json',
          'x-github-api-version': '2022-11-28',
        },
      },
    )
    if (res.status === 404) return { state: 'gone', login: null }
    if (!res.ok) {
      const body = await res.text().catch(() => '')
      throw new GitHubAppError(
        `GitHub refused to say whether installation ${installationId} exists: ${res.status}.`,
        { cause: gitHubAnswered(res, body) },
      )
    }
    const json = await readGitHub<{
      suspended_at?: string | null
      created_at?: unknown
      account?: { login?: unknown } | null
    }>(res)
    const createdAt = typeof json.created_at === 'string' ? new Date(json.created_at) : null
    return {
      createdAt: createdAt && Number.isFinite(createdAt.getTime()) ? createdAt : null,
      state: json.suspended_at ? 'suspended' : 'live',
      login: typeof json.account?.login === 'string' ? json.account.login : null,
    }
  }

  /** Drops a cached token, for when GitHub says one is no longer valid. */
  forget(installationId: number): void {
    this.cache.delete(installationId)
  }

  /**
   * Uninstalls the App from an account.
   *
   * The App JWT rather than an installation token, because an installation
   * token is minted BY the installation and cannot outlive it: asking an
   * installation to remove itself with its own credential is a request that
   * races its own authorisation.
   *
   * 404 is success. GitHub answers 404 for an installation that is already
   * gone, and a deletion that has to be re-entered after an interruption will
   * reach this a second time; treating "already gone" as a failure would make
   * the resumable path the one that cannot complete. The cached token is
   * dropped either way, because keeping a token for an installation that no
   * longer exists is how a permission change once took an hour to take effect.
   */
  async revoke(installationId: number): Promise<{ removed: boolean }> {
    const res = await reachGitHub(
      this.fetchImpl,
      new URL(`/app/installations/${installationId}`, this.apiBase),
      {
        method: 'DELETE',
        headers: {
          authorization: `Bearer ${appJwt(this.config, this.clock)}`,
          accept: 'application/vnd.github+json',
          'x-github-api-version': '2022-11-28',
        },
      },
    )
    this.forget(installationId)
    if (res.status === 404) return { removed: false }
    if (!res.ok) {
      const body = await res.text().catch(() => '')
      throw new GitHubAppError(
        `GitHub refused to uninstall ${installationId}: ${res.status}.`,
        { cause: gitHubAnswered(res, body) },
      )
    }
    return { removed: true }
  }
}

/**
 * Is this delivery really from GitHub?
 *
 * HMAC-SHA256 over the RAW body with the webhook secret. The raw body, not a
 * re-serialised object: JSON.stringify(JSON.parse(body)) differs from body
 * whenever key order, unicode escaping or number formatting differ, and every
 * one of those happens in real payloads. A verifier that re-serialises works in
 * testing and fails on the first delivery containing an emoji.
 *
 * Compared with timingSafeEqual, because a byte-at-a-time comparison leaks the
 * expected signature to anybody willing to send a few thousand requests.
 */
export function verifySignature(secret: string, rawBody: string, header: string | undefined): boolean {
  if (!header) return false
  const expected = 'sha256=' + createHmac('sha256', secret).update(rawBody, 'utf8').digest('hex')
  const a = Buffer.from(expected, 'utf8')
  const b = Buffer.from(header, 'utf8')
  // Length is checked first because timingSafeEqual throws on a mismatch, and a
  // throw here would be a 500 for what is simply a wrong signature.
  if (a.length !== b.length) return false
  return timingSafeEqual(a, b)
}
