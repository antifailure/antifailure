// Model calls, made with the customer's key, from here rather than from their
// machine.
//
// THE POINT. A budget is only a spend cap if it is checked at the moment money
// would be spent, and the only place that can happen is where the request to
// the provider is made. Storing a key and letting a build machine spend it is a
// cap on nothing: the machine has the key, the machine makes the call, and this
// process finds out afterwards if it finds out at all.
//
// So the key never leaves this process. `borrowKey` checks the budget BEFORE it
// decrypts, the plaintext exists for the length of one outbound request, and
// what is recorded afterwards is the usage the provider itself reported.
//
// WHY THE PATHS LOOK LIKE THIS. Both callers -- runner/src/model.ts and
// engine/cmd/af-proxy/synth.go -- build their URL by concatenating a base onto
// the provider's own path, and both take that base from an environment
// variable. So a control plane that answers on `<base>/v1/messages` needs no
// change in either of them: point ANTHROPIC_BASE_URL here, put an Antifailure
// token in ANTHROPIC_API_KEY, and the same code that called Anthropic directly
// now calls Anthropic through a budget.
//
// Nothing here logs a body. A prompt is the page a customer's application
// rendered, and a response is what a model said about it; neither belongs in
// this system's logs, which is the same rule the rest of the product follows
// about production data.

import { randomUUID } from 'node:crypto'
import type { Pool } from '@antifailure/db'
import type { Clock } from '../clock.ts'
import { borrowKey, recordSpend, ProviderKeyError } from './store.ts'
import { costOf, usageFrom, PricingError, type Price } from './pricing.ts'
import type { Keyring, Provider } from './seal.ts'
import type { PostHogSink } from '../analytics/posthog-sink.ts'

export class ProxyError extends Error {
  readonly status: number
  constructor(message: string, status = 400) {
    super(message)
    this.status = status
  }
}

/** A count the request names, which must be a positive whole number when it is
 *  there at all. Absent and null are both absent: OpenAI reads a null
 *  max_completion_tokens as no cap. */
function positiveCount(field: string, value: unknown): number | undefined {
  if (value === undefined || value === null) return undefined
  if (typeof value === 'number' && Number.isSafeInteger(value) && value > 0) return value
  throw new ProxyError(`"${field}" must be a positive whole number for a budgeted key.`, 400)
}

/**
 * Whether a failed call certainly never reached the provider, so nothing can
 * have been billed for it.
 *
 * Only a failure to connect says that. Every other way a call can fail after
 * the request went out, a timeout waiting for the answer, a connection that
 * closed mid-answer, says nothing about whether the provider finished the work,
 * and a provider bills a completion it finished whether or not anybody read it.
 * Node's fetch gives up on an answer after five minutes (undici's headers and
 * body timeouts), and a non-streaming completion the caller sized to take
 * longer than that is ordinary for a reasoning model or a long max_tokens. That
 * failure gave the whole reservation back, so a caller who asked for long
 * enough answers spent the key without limit and the budget recorded nothing.
 */
export function neverReachedProvider(err: unknown): boolean {
  const before = new Set([
    'ECONNREFUSED', 'ENOTFOUND', 'EAI_AGAIN', 'EHOSTUNREACH', 'ENETUNREACH',
    'UND_ERR_CONNECT_TIMEOUT',
  ])
  for (let e: unknown = err, depth = 0; e && depth < 5; e = (e as { cause?: unknown }).cause, depth++) {
    const code = (e as { code?: unknown }).code
    if (typeof code !== 'string') continue
    if (before.has(code) || code.startsWith('ERR_TLS_') || code.includes('CERT')) return true
  }
  return false
}

/** Where each provider lives, and what it calls its authorization header. */
/**
 * The completion reserved for an Anthropic request that names no max_tokens,
 * which Anthropic refuses before it costs anything. An OpenAI request with no
 * cap is refused here instead, because OpenAI would serve it.
 */
const DEFAULT_OUTPUT_RESERVATION = 8_192

/**
 * Input tokens a request can cost beyond its own bytes, held as well.
 *
 * The bytes bound the text, because no tokenizer makes more than one token of
 * a byte. They do not bound an image: a small file of a large picture is
 * resized and billed by its pixels, so each inline image is held for more than
 * any provider charges for one. Nor the system prompt a provider adds when a
 * request carries tools, which is a few hundred tokens a tool type, held only
 * when there are tools.
 */
const IMAGE_TOKEN_ALLOWANCE = 6_000
const TOOLS_TOKEN_ALLOWANCE = 4_000

/** Client tools an Anthropic request may carry: the caller runs them, so they
 *  cost tokens and nothing else. Server tools (web search, web fetch, code
 *  execution and the rest) run at the provider, bill per use and pull content
 *  into the context that no byte of the request accounts for. */
const ANTHROPIC_CLIENT_TOOLS = /^(custom|bash_|text_editor_|computer_|memory_)/

/**
 * Refuses what the provider would bill for that the request's own bytes do not
 * bound, and counts the inline images it may hold for.
 *
 * The reservation is the most a call can cost, and it was taken from the
 * request's size. A document or image given by URL or file id is fetched by
 * the provider: `{"type":"document","source":{"type":"url",...}}` is under a
 * hundred bytes and can be a hundred page PDF, hundreds of thousands of input
 * tokens. A PDF inline is billed by its pages, and a small PDF can have many
 * pages that share one content stream. A server tool fetches pages, runs code
 * and bills per use. Each such call was held for a fraction of what it cost,
 * so a burst of them, which the route allows sixty at once, all fit under a cap
 * any one of them could exceed, and spent many times the cap before the first
 * one settled.
 */
export function unboundedContent(
  provider: Provider,
  body: Record<string, unknown>,
): { refused: string | null; images: number; tools: boolean } {
  const tools = Array.isArray(body.tools) && body.tools.length > 0
  let images = 0
  let refused: string | null = null
  const visit = (node: unknown, depth: number): void => {
    if (refused !== null) return
    if (depth > 64) {
      refused = 'a request nested deeper than 64 levels, which is not inspected'
      return
    }
    if (node === null || typeof node !== 'object') return
    if (Array.isArray(node)) {
      for (const item of node) visit(item, depth + 1)
      return
    }
    const o = node as Record<string, unknown>
    const type = typeof o.type === 'string' ? o.type : ''
    if (provider === 'anthropic') {
      const source = o.source && typeof o.source === 'object' ? (o.source as Record<string, unknown>) : null
      if (source && (source.type === 'url' || source.type === 'file')) {
        refused = 'a document or image the provider fetches by URL or file id'
        return
      }
      if (type === 'container_upload') {
        refused = 'a file uploaded to the provider'
        return
      }
      if (type === 'document' && source && source.type === 'base64') {
        refused = 'a PDF document, which is billed by its pages rather than its size'
        return
      }
      if (type === 'image') images++
    } else {
      if (type === 'image_url') {
        const url = o.image_url && typeof o.image_url === 'object'
          ? (o.image_url as Record<string, unknown>).url
          : o.image_url
        if (typeof url !== 'string' || !url.startsWith('data:')) {
          refused = 'an image the provider fetches by URL'
          return
        }
        images++
      }
      if (type === 'file' || type === 'input_file') {
        refused = 'a file, which is billed by its pages rather than its size'
        return
      }
    }
    for (const value of Object.values(o)) visit(value, depth + 1)
  }

  if (provider === 'anthropic') {
    for (const tool of Array.isArray(body.tools) ? body.tools : []) {
      const type = tool && typeof tool === 'object' ? (tool as Record<string, unknown>).type : undefined
      if (type !== undefined && (typeof type !== 'string' || !ANTHROPIC_CLIENT_TOOLS.test(type))) {
        return { refused: `the server tool ${String(type)}, which the provider runs and bills per use`, images, tools }
      }
    }
    if (body.mcp_servers !== undefined || body.container !== undefined) {
      return { refused: 'tools the provider runs and bills per use', images, tools }
    }
    visit(body.system, 0)
  } else if (body.web_search_options !== undefined) {
    return { refused: 'a web search, which the provider runs and bills per use', images, tools }
  }
  visit(body.messages, 0)
  return { refused, images, tools }
}

const PROVIDERS: Record<Provider, { base: string; path: string; auth: (key: string) => Record<string, string> }> = {
  anthropic: {
    base: 'https://api.anthropic.com',
    path: '/v1/messages',
    auth: (key) => ({ 'x-api-key': key, 'anthropic-version': '2023-06-01' }),
  },
  openai: {
    base: 'https://api.openai.com',
    path: '/v1/chat/completions',
    auth: (key) => ({ authorization: `Bearer ${key}` }),
  },
}

export interface ProxyOptions {
  pool: Pool
  clock: Clock
  keyring: Keyring
  prices: Record<string, Price>
  /** Overridden in tests. */
  fetchImpl?: typeof fetch
  /** Overridden in tests, so nothing here reaches a real provider. */
  bases?: Partial<Record<Provider, string>>
  /**
   * Where a brokered model call is reported, or absent.
   *
   * ONLY HERE, AND ONLY BECAUSE THIS IS WHERE THE CONTROL PLANE ITSELF BROKERS
   * AND BILLS THE CALL. What is sent is the model, the provider, the token
   * counts the provider itself reported, how long it took, and a pseudonymous
   * organization. NEVER THE PROMPT AND NEVER THE COMPLETION: the prompt is the
   * page a customer's application rendered and the completion is what a model
   * said about it, and this file already refuses to log either for the same
   * reason. PostHog's own schema makes those two fields optional, so leaving
   * them out is the supported shape rather than a workaround.
   */
  postHog?: PostHogSink | null
  /** The organization pseudonym, from analytics.surrogate. Never the org id. */
  orgSurrogate?: string | null
}

export interface ProxyResult {
  status: number
  body: string
  /** What this call cost, already charged. Null when the provider reported no
   *  usage, which happens on an error response. */
  costUsd: number | null
  model: string
}

/**
 * The most of a provider's answer this reads. A budgeted call is
 * non-streaming and capped by max_tokens, and even OpenAI's 128 choices of a
 * long completion come to a few megabytes of JSON; past this the answer is not
 * a completion, and it is not held in memory to find out.
 */
export const MAX_PROVIDER_ANSWER_BYTES = 16 * 1024 * 1024

/** Reads a body up to max bytes, and refuses one that is longer. */
export async function boundedText(res: Response, max: number): Promise<string> {
  const declared = Number(res.headers.get('content-length') ?? '')
  if (Number.isFinite(declared) && declared > max) {
    await res.body?.cancel().catch(() => {})
    throw new ProxyError(`The provider's answer was larger than ${max} bytes, so it was not read.`, 502)
  }
  if (!res.body) return ''
  const reader = res.body.getReader()
  const chunks: Uint8Array[] = []
  let total = 0
  for (;;) {
    const { done, value } = await reader.read()
    if (done) break
    total += value.byteLength
    if (total > max) {
      await reader.cancel().catch(() => {})
      throw new ProxyError(`The provider's answer was larger than ${max} bytes, so it was not read.`, 502)
    }
    chunks.push(value)
  }
  return Buffer.concat(chunks).toString('utf8')
}

/**
 * Forwards one request, with the budget checked on the way in and the spend
 * recorded on the way out.
 *
 * Streaming is refused rather than passed through, by design. A budgeted key is
 * non-streaming: the budget is a per-token spend limit, and a streamed response
 * carries no total token count until it has finished, so there is no figure to
 * meter the spend against while the tokens are on the wire. A pass-through that
 * could not read the usage out of the stream would record no spend, which is a
 * request that costs money and charges nothing. Refusing is the fail-closed
 * answer, and it is the correct one.
 */
export async function forward(
  options: ProxyOptions,
  provider: Provider,
  orgId: string,
  requestBody: string,
): Promise<ProxyResult> {
  const spec = PROVIDERS[provider]
  if (!spec) throw new ProxyError(`Unknown provider ${provider}.`, 404)

  let parsed: { model?: unknown; stream?: unknown; max_tokens?: unknown }
  try {
    parsed = JSON.parse(requestBody) as typeof parsed
  } catch {
    throw new ProxyError('The request body is not JSON.', 400)
  }
  const model = typeof parsed.model === 'string' ? parsed.model : ''
  if (!model) throw new ProxyError('The request body names no model.', 400)
  // Anything but absent or false: a provider that reads "true" or 1 as true
  // streams a body this cannot meter, and that is charged as nothing.
  if (parsed.stream !== undefined && parsed.stream !== false && parsed.stream !== null) {
    throw new ProxyError(
      'A budgeted key is non-streaming by design. A streamed response carries no ' +
        'total token count until it finishes, so its spend cannot be metered against ' +
        'the budget; it is refused rather than charged as free. Send the request ' +
        'without "stream": true.',
      400,
    )
  }

  // The price is looked up BEFORE the call. A model this cannot price must not
  // reach the provider at all: discovering it afterwards means the money is
  // already spent and the only choice left is whether to lie about it.
  costOf(options.prices, model, { inputTokens: 0, outputTokens: 0 })

  const content = unboundedContent(provider, parsed as Record<string, unknown>)
  if (content.refused !== null) {
    throw new ProxyError(
      `A budgeted key is held for the most a call can cost before it is made, and this ` +
        `request carries ${content.refused}, whose cost nothing in the request bounds. ` +
        `Send the text, or images inline, instead.`,
      400,
    )
  }

  // The most this call can cost, reserved against the budget before it goes
  // out and settled to the real cost when it comes back. Both halves are upper
  // bounds: no prompt is more tokens than it is bytes, every prompt token is
  // priced as an hour-long cache write, the dearest way to pay for input, and
  // the completion is capped by max_tokens, or by a default for a request
  // that names none.
  //
  // An upper bound only when the provider is held to it. OpenAI bills every
  // one of the `n` choices a request asks for, up to 128 of them, and a
  // request with no completion cap can run to the model's own limit, which for
  // some models is four times the default below. Reserved for one choice of
  // 8192 tokens, sixty concurrent calls of n:128 held about a cent each and
  // were billed about a dollar each, and the cap was a hundredth of what was
  // spent. So the choices multiply the reservation, and an OpenAI call that
  // names no cap is refused rather than guessed at. Anthropic requires
  // max_tokens and refuses a request without it at no charge, so the default
  // only ever stands for a call that costs nothing.
  const bounds = parsed as { max_tokens?: unknown; max_completion_tokens?: unknown; n?: unknown }
  const caps = [
    positiveCount('max_tokens', bounds.max_tokens),
    positiveCount('max_completion_tokens', bounds.max_completion_tokens),
  ].filter((value): value is number => value !== undefined)
  if (provider === 'openai' && caps.length === 0) {
    throw new ProxyError(
      'A budgeted key needs a completion cap. Send "max_completion_tokens" (or ' +
        '"max_tokens") as a positive whole number, so the most this call can cost ' +
        'is known before it is made.',
      400,
    )
  }
  const perChoice = caps.length ? Math.max(...caps) : DEFAULT_OUTPUT_RESERVATION
  const maxOutput = perChoice * (positiveCount('n', bounds.n) ?? 1)
  const estimatedUsd = costOf(options.prices, model, {
    inputTokens: 0,
    outputTokens: maxOutput,
    cacheWrite1hTokens:
      Buffer.byteLength(requestBody, 'utf8') +
      content.images * IMAGE_TOKEN_ALLOWANCE +
      (content.tools ? TOOLS_TOKEN_ALLOWANCE : 0),
  })

  // Budget first, and the decrypt happens inside. A run with no allowance never
  // causes the key to exist in this process's memory.
  const borrowed = await borrowKey(options.pool, options.clock, options.keyring, {
    orgId,
    provider,
    estimatedUsd,
  })
  // Gives back what was held when the call costs nothing, or never happened.
  const release = () =>
    recordSpend(options.pool, options.clock, {
      orgId, provider, usd: 0, period: borrowed.budget.period, reservedUsd: borrowed.reservedUsd,
    })
  // Keeps what was held as spent, for a call that may have been served and
  // billed with nothing here to say what it cost. The reservation is the most
  // the call could cost, so the cap is never short of what was spent.
  const keepHeld = () =>
    recordSpend(options.pool, options.clock, {
      orgId, provider, usd: borrowed.reservedUsd, period: borrowed.budget.period,
      reservedUsd: borrowed.reservedUsd,
    })

  const doFetch = options.fetchImpl ?? fetch
  const base = options.bases?.[provider] ?? spec.base
  // Measured around the outbound call only, so it is the provider's latency
  // rather than this process's queueing. Milliseconds here; the sink converts
  // to seconds, which is what PostHog's $ai_latency means.
  const startedAt = Date.now()
  let res: Response
  let body: string
  // Whether what was held has been settled already, so the catch below does
  // not settle it a second time.
  let settled = false
  try {
    res = await doFetch(base + spec.path, {
      method: 'POST',
      headers: {
        'content-type': 'application/json',
        accept: 'application/json',
        ...spec.auth(borrowed.key),
      },
      body: requestBody,
      // Not followed. fetch drops only Authorization on a redirect to another
      // origin, and x-api-key is the header Anthropic reads: a base address
      // that answered 307 sent the customer's decrypted key, and the prompt,
      // to whatever host it named. The posthog relay refuses the same way.
      redirect: 'manual',
    })
    if (res.status >= 300 && res.status < 400) {
      await res.body?.cancel().catch(() => {})
      // A redirect is not a completion and costs nothing.
      settled = true
      await release()
      throw new ProxyError(
        `The provider answered ${res.status} and tried to redirect this request. It was not ` +
          'followed, because the key would have gone with it.',
        502,
      )
    }
    body = await boundedText(res, MAX_PROVIDER_ANSWER_BYTES)
  } catch (err) {
    // An answer too large to read may still have been served and billed, so
    // it keeps what it held, like any other failure after the call went out.
    if (!settled) {
      if (neverReachedProvider(err)) await release()
      else await keepHeld()
    }
    throw err
  }

  const latencyMs = Date.now() - startedAt

  // Usage comes from the provider's own answer rather than from counting
  // tokens here. A local estimate is a number that disagrees with the invoice,
  // and the whole reason to record spend is to agree with the invoice.
  let costUsd: number | null = null
  if (res.ok) {
    let usage = null
    try {
      usage = usageFrom(provider, JSON.parse(body))
    } catch {
      // A 200 whose body is not JSON. Nothing to charge and nothing to fix
      // here; the caller gets the body as it arrived.
    }
    if (usage) {
      costUsd = costOf(options.prices, model, usage)
      // Recorded even when it is tiny, and recorded after the call rather than
      // before, because what is charged has to be what was used. A failure to
      // record here would let a customer spend past the cap one request at a
      // time, so it is not swallowed.
      //
      // The period comes from the budget this call was authorised against
      // rather than from the clock now. A long completion that spans midnight
      // on the last day of a month used to be charged to a month with no budget
      // row, which meant charged to nothing at all.
      await recordSpend(options.pool, options.clock, {
        orgId,
        provider,
        usd: costUsd,
        period: borrowed.budget.period,
        reservedUsd: borrowed.reservedUsd,
      })
      // AFTER the spend is recorded, and never awaited. The spend is the thing
      // that must not be lost; an analytics event is not, and putting a
      // vendor's availability in front of a charge already made would be the
      // wrong order for the one path in this file that handles money.
      options.postHog?.aiGenerated({
        model,
        provider,
        inputTokens: usage.inputTokens,
        outputTokens: usage.outputTokens,
        latencyMs,
        // The trace is the run this call belongs to as far as anything here can
        // see, which is one request. A real chain would carry its own id in;
        // inventing one per call is honest about that rather than implying a
        // grouping this does not have.
        traceId: randomUUID(),
        costUsd,
        orgSurrogate: options.orgSurrogate ?? null,
      })
    }
  }
  // A 2xx answer whose body is not JSON, or carries no usage, keeps the
  // reservation as spent: the call may have been served and billed, and nothing
  // here says what it cost. An answer that was not 2xx gives it back, because
  // nothing was spent on a call that did not succeed.
  if (costUsd === null) {
    if (res.ok) await keepHeld()
    else await release()
  }

  return { status: res.status, body, costUsd, model }
}

export { ProviderKeyError, PricingError }
