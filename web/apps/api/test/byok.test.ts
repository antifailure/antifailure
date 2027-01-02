// Spending a customer's key against their cap.
//
// This is the half of BYOK that was missing. Storing a key, capping it and
// rotating it were all built and tested, and nothing ever used the key: the
// two functions that decrypt one and charge a budget had no call sites outside
// their own tests. So a cap was a number in a table.
//
// What is tested here is that it is now a cap:
//
//   - a request against an exhausted budget never reaches the provider, and
//     never causes the key to be decrypted;
//   - what is charged is what the provider itself said it used, not an
//     estimate computed here that would disagree with the invoice;
//   - a model with no price is refused BEFORE the call, because discovering it
//     afterwards means the money is spent and the only remaining choice is
//     whether to lie about it;
//   - and the customer's key never appears in anything this returns.
//
// No test here reaches a real provider. The base URL is pointed at a stub that
// records what it was sent, which is also how the key-in-the-request assertion
// is made: by reading the header the provider would have received.

import { test, describe, before, after, beforeEach } from 'node:test'
import assert from 'node:assert/strict'
import { createHash, randomBytes } from 'node:crypto'
import { createServer as createHttpServer, type Server } from 'node:http'
import { available, startApi, signInAs, seedOrg, dropOrg, type ApiHarness, type Org, testAnalytics } from './harness.ts'
import { saveKey, setBudget, listBudgets, borrowKey, recordSpend } from '../src/providers/store.ts'
import { Keyring } from '../src/providers/seal.ts'
import { costOf, pricesFrom, PricingError, usageFrom, DEFAULT_PRICES } from '../src/providers/pricing.ts'
import { neverReachedProvider, unboundedContent } from '../src/providers/proxy.ts'
import { createPostHogSink } from '../src/analytics/posthog-sink.ts'

interface Generation { event: string; distinctId: string; properties: Record<string, unknown> }
/** Everything the control plane reported about a brokered model call. */
const generations: Generation[] = []

const ANTHROPIC = ['sk', 'ant', 'api03'].join('-')
const KEY = `${ANTHROPIC}-dddddddddddddddddddddddddddd8888`

const PRICES = {
  'test-model': { inputPerMillion: 10, outputPerMillion: 30 },
}

// ---------------------------------------------------------------------------

describe('pricing', () => {
  test('an unpriced model throws rather than costing nothing', () => {
    // THE ONE THAT MATTERS. Charging zero for a model this does not know is a
    // request that spends a customer's money and adds nothing to the total,
    // which is exactly a spend cap that does not cap spending.
    assert.throws(
      () => costOf(PRICES, 'a-model-nobody-priced', { inputTokens: 1000, outputTokens: 1000 }),
      (err: Error) => err instanceof PricingError && /No price is configured/.test(err.message),
    )
  })

  test('the message says how to price it, because that is the fix', () => {
    try {
      costOf(PRICES, 'new-model', { inputTokens: 0, outputTokens: 0 })
      assert.fail('should have thrown')
    } catch (err) {
      assert.match(String((err as Error).message), /AF_MODEL_PRICES/)
      assert.match(String((err as Error).message), /new-model=/)
    }
  })

  test('cost is per million tokens, in and out separately', () => {
    // Input and output are priced differently by every provider, and a single
    // rate would undercharge output by three to five times.
    assert.equal(costOf(PRICES, 'test-model', { inputTokens: 1_000_000, outputTokens: 0 }), 10)
    assert.equal(costOf(PRICES, 'test-model', { inputTokens: 0, outputTokens: 1_000_000 }), 30)
    assert.equal(
      costOf(PRICES, 'test-model', { inputTokens: 500_000, outputTokens: 100_000 }),
      5 + 3,
    )
  })

  test('an override adds to the defaults rather than replacing them', () => {
    const prices = pricesFrom('my-model=1/2')
    assert.deepEqual(prices['my-model'], { inputPerMillion: 1, outputPerMillion: 2 })
    // The defaults survive, so overriding one model does not un-price the rest.
    assert.deepEqual(prices['gpt-4.1'], DEFAULT_PRICES['gpt-4.1'])
  })

  test('every default price names the page it was read from, and when', () => {
    // A default is the rate a customer's budget is charged at. On 2026-09-13 two
    // of them were a price the provider no longer charged, claude-sonnet-5 at
    // 3/15 against a published 2/10 and claude-opus-5 at 15/75 against 5/25,
    // and nothing beside either number said where it came from, so nothing
    // could be checked. A default with no source is refused here.
    const rows = Object.entries(DEFAULT_PRICES)
    assert.ok(rows.length >= 5, `only ${rows.length} default prices, so this checks almost nothing`)
    for (const [model, price] of rows) {
      const source = (price as { source?: { url?: unknown; fetched?: unknown } }).source
      assert.ok(source, `${model} has a default price and no source for it`)
      let protocol: string | null = null
      try {
        protocol = new URL(String(source.url)).protocol
      } catch {
        protocol = null
      }
      assert.equal(protocol, 'https:', `${model} cites ${JSON.stringify(source.url)}, which is not an https page`)
      const fetched = String(source.fetched)
      assert.match(fetched, /^\d{4}-\d{2}-\d{2}$/, `${model} does not say which day its price was read`)
      const day = new Date(`${fetched}T00:00:00Z`)
      assert.ok(
        !Number.isNaN(day.getTime()) && day.toISOString().slice(0, 10) === fetched,
        `${model} says its price was read on ${fetched}, which is not a real day`,
      )
    }
  })

  test('a default model is charged what its provider publishes', () => {
    // The overcharge as a budget saw it, a million tokens in and a million out.
    // One assertion per model, so a wrong row names itself.
    const prices = pricesFrom(undefined)
    const million = { inputTokens: 1_000_000, outputTokens: 1_000_000 }
    assert.equal(costOf(prices, 'claude-sonnet-5', million), 2 + 10)
    assert.equal(costOf(prices, 'claude-opus-5', million), 5 + 25)
    assert.equal(costOf(prices, 'claude-haiku-4-5-20251001', million), 1 + 5)
    assert.equal(costOf(prices, 'gpt-4.1', million), 2 + 8)
    assert.equal(costOf(prices, 'gpt-4.1-mini', million), 0.4 + 1.6)
  })

  test('a malformed override throws at start-up rather than being skipped', () => {
    // A skipped entry is a model that silently falls back to a different price,
    // which is the same failure this file exists to prevent.
    assert.throws(() => pricesFrom('nonsense'), PricingError)
    assert.throws(() => pricesFrom('m=1'), PricingError)
    assert.throws(() => pricesFrom('m=a/b'), PricingError)
  })

  test('unset is the defaults, not an empty table', () => {
    // An empty table would refuse every model, which is safe and useless.
    assert.ok(Object.keys(pricesFrom(undefined)).length > 0)
    assert.ok(Object.keys(pricesFrom('')).length > 0)
  })

  test('usage is read in the spelling each provider uses', () => {
    assert.deepEqual(
      usageFrom('anthropic', { usage: { input_tokens: 5, output_tokens: 7 } }),
      { inputTokens: 5, outputTokens: 7, cacheWrite5mTokens: 0, cacheWrite1hTokens: 0, cacheReadTokens: 0 },
    )
    assert.deepEqual(
      usageFrom('openai', { usage: { prompt_tokens: 5, completion_tokens: 7 } }),
      { inputTokens: 5, outputTokens: 7 },
    )
    // A response with no usage is null rather than zero. Zero would be a real
    // charge of nothing; null means there is nothing to charge.
    assert.equal(usageFrom('anthropic', {}), null)
  })

  test('a cached prompt is charged, because input_tokens leaves it out', () => {
    // Anthropic reports cache writes and reads beside input_tokens, not in it.
    // A request that cached a large system prompt reported one input token.
    const usage = usageFrom('anthropic', {
      usage: {
        input_tokens: 1,
        output_tokens: 0,
        cache_creation_input_tokens: 1_000_000,
        cache_read_input_tokens: 1_000_000,
        cache_creation: { ephemeral_5m_input_tokens: 600_000, ephemeral_1h_input_tokens: 400_000 },
      },
    })!
    const prices = { m: { inputPerMillion: 10, outputPerMillion: 50 } }
    // 600k x 1.25 + 400k x 2 + 1M x 0.1 + 1, at $10 a million.
    const cost = costOf(prices, 'm', usage)
    assert.ok(Math.abs(cost - (0.75 + 0.8 + 0.1 + 0.000001) * 10) < 1e-9, `charged ${cost}`)
  })
})

// ---------------------------------------------------------------------------

describe('spending a key against a budget', {
  skip: (await available()) ? false : 'no Postgres at AF_TEST_DATABASE_URL',
}, () => {
  let api: ApiHarness
  let org: Org
  let stub: Server
  let stubUrl: string
  const keyring = Keyring.of(randomBytes(32))

  /** What the stubbed provider was sent, so the key can be asserted on. */
  let seen: { headers: Record<string, string>; body: string }[] = []
  /** How long the stubbed provider takes to answer, so calls overlap. */
  let slowReplyMs = 0
  /** Whether the stubbed provider takes the request and closes the connection
   *  without answering, which is what a fetch timeout looks like from here. */
  let hangUp = false
  /** Where the stubbed provider redirects to, when it does. */
  let redirectTo: string | null = null
  /** An answer written as raw bytes rather than JSON of reply.body. */
  let rawReply: Buffer | null = null
  let reply: { status: number; body: unknown } = {
    status: 200,
    body: { usage: { input_tokens: 1_000_000, output_tokens: 0 }, content: [{ text: 'hi' }] },
  }

  before(async () => {
    stub = createHttpServer((req, res) => {
      const chunks: Buffer[] = []
      req.on('data', (c: Buffer) => chunks.push(c))
      req.on('end', () => {
        seen.push({
          headers: req.headers as Record<string, string>,
          body: Buffer.concat(chunks).toString('utf8'),
        })
        if (hangUp) {
          req.socket.destroy()
          return
        }
        if (redirectTo !== null) {
          res.writeHead(307, { location: redirectTo })
          res.end()
          return
        }
        if (rawReply !== null) {
          res.writeHead(200, { 'content-type': 'application/json' })
          res.end(rawReply)
          return
        }
        setTimeout(() => {
          res.writeHead(reply.status, { 'content-type': 'application/json' })
          res.end(JSON.stringify(reply.body))
        }, slowReplyMs)
      })
    })
    await new Promise<void>((resolve) => stub.listen(0, '127.0.0.1', resolve))
    const address = stub.address()
    stubUrl = `http://127.0.0.1:${typeof address === 'object' && address ? address.port : 0}`

    api = await startApi({
      keyring,
      modelPrices: PRICES,
      workflowModel: { dailyLimit: 1, endpoint: stubUrl, deployment: 'workflow-test', key: 'AF_FAKE_AZURE_KEY' },
      providerBases: { anthropic: stubUrl, openai: stubUrl },
      // The REAL sink with a fake transport, so what is asserted below is the
      // payload this process would actually send rather than a double's
      // reconstruction of it. A hand written double passed while the real sink
      // leaked, on this exact shape, in the MCP suite.
      postHogSink: createPostHogSink({
        projectKey: 'phc_public',
        region: 'us',
        client: {
          capture(payload: unknown) { generations.push(payload as Generation) },
          async shutdown() {},
        } as never,
      }),
    })
    org = await seedOrg(api.admin, 'byok-spend')
  })
  after(async () => {
    await dropOrg(api.admin, org.orgId)
    await api.close()
    await new Promise<void>((resolve) => stub.close(() => resolve()))
  })

  beforeEach(async () => {
    seen = []
    hangUp = false
    redirectTo = null
    rawReply = null
    generations.length = 0
    reply = {
      status: 200,
      body: { usage: { input_tokens: 1_000_000, output_tokens: 0 }, content: [{ text: 'hi' }] },
    }
    await api.admin`DELETE FROM provider_keys WHERE org_id = ${org.orgId}`
    await api.admin`DELETE FROM provider_budgets WHERE org_id = ${org.orgId}`
    api.clock.advance(120_000)
  })

  /** An engine token, which is what a build machine would hold. */
  async function engineToken(): Promise<string> {
    const token = 'afe_' + randomBytes(24).toString('hex')
    const hash = createHash('sha256').update(token).digest()
    await api.admin`
      INSERT INTO engine_tokens (org_id, token_hash, prefix, name, kind)
      VALUES (${org.orgId}, ${hash}, ${token.slice(0, 12)}, 'a build machine', 'engine')`
    return token
  }

  async function call(token: string | null, body: unknown, header: 'x-api-key' | 'authorization' = 'x-api-key') {
    const headers: Record<string, string> = { 'content-type': 'application/json' }
    if (token) headers[header] = header === 'authorization' ? `Bearer ${token}` : token
    const res = await api.fetch('/byok/anthropic/v1/messages', {
      method: 'POST',
      headers,
      body: JSON.stringify(body),
    })
    return { status: res.status, text: await res.text(), headers: res.headers }
  }

  async function ready(capUsd: number) {
    await setBudget(api.pool, api.clock, {
      analytics: testAnalytics(),
      orgId: org.orgId, provider: 'anthropic', capUsd,
      actorLabel: 'a test', actorUserId: null,
    })
    await saveKey(api.pool, api.clock, keyring, {
      analytics: testAnalytics(),
      orgId: org.orgId, provider: 'anthropic', key: KEY,
      actorLabel: 'a test', actorUserId: null,
    })
  }

  // -------------------------------------------------------------------------

  test('a call goes through with the customer key and charges what it used', async () => {
    await ready(100)
    const token = await engineToken()
    const res = await call(token, { model: 'test-model', messages: [] })
    assert.equal(res.status, 200, res.text)

    // The provider received the CUSTOMER's key, not ours and not the token.
    assert.equal(seen.length, 1)
    assert.equal(seen[0]!.headers['x-api-key'], KEY)
    assert.equal(seen[0]!.headers['anthropic-version'], '2023-06-01')

    // A million input tokens at ten dollars a million.
    const budgets = await listBudgets(api.pool, api.clock, org.orgId)
    assert.equal(budgets[0]!.spentUsd, 10)
    assert.equal(res.headers.get('x-antifailure-cost-usd'), '10.000000')
  })

  test('an exhausted budget is refused and never reaches the provider', async () => {
    // The claim the whole feature rests on. Not "the call is recorded as over
    // budget afterwards": the request does not happen.
    await ready(5)
    const token = await engineToken()
    const res = await call(token, { model: 'test-model', messages: [] })
    assert.equal(res.status, 200, 'the first call should fit')
    assert.equal(seen.length, 1)

    const second = await call(token, { model: 'test-model', messages: [] })
    assert.equal(second.status, 402)
    assert.match(second.text, /budget/)
    assert.equal(seen.length, 1, 'a refused call still reached the provider')
  })

  test('a burst of calls cannot all fit under a cap that fits one', async () => {
    // Each call can cost up to 100 output tokens at $30 a million, and the
    // provider is slow. Checked rather than reserved, all eight read the same
    // spend, all eight fitted, and all eight went out against a cap with room
    // for three.
    await ready(0.01)
    reply = { status: 200, body: { usage: { input_tokens: 0, output_tokens: 100 }, content: [] } }
    slowReplyMs = 300
    try {
      const token = await engineToken()
      const results = await Promise.all(
        Array.from({ length: 8 }, () => call(token, { model: 'test-model', max_tokens: 100, messages: [] })),
      )
      const admitted = results.filter((r) => r.status === 200).length
      assert.ok(admitted >= 1, 'not even one call fitted')
      assert.equal(seen.length, admitted)
    } finally {
      slowReplyMs = 0
    }
    // Settled to what was used, with nothing left held, and within the cap.
    const budgets = await listBudgets(api.pool, api.clock, org.orgId)
    assert.ok(Math.abs(budgets[0]!.spentUsd - seen.length * 0.003) < 1e-9, `spent ${budgets[0]!.spentUsd}`)
    assert.ok(budgets[0]!.spentUsd <= 0.01, `${seen.length} concurrent calls spent ${budgets[0]!.spentUsd} against a cap of 0.01`)
  })

  test('a call that fails gives back what it held', async () => {
    await ready(1)
    reply = { status: 500, body: { error: { message: 'overloaded' } } }
    const res = await call(await engineToken(), { model: 'test-model', max_tokens: 1000, messages: [] })
    assert.equal(res.status, 500)
    const budgets = await listBudgets(api.pool, api.clock, org.orgId)
    assert.equal(budgets[0]!.spentUsd, 0, 'a failed call kept its reservation')
  })

  test('a call that may have been served keeps what it held, rather than costing nothing', async () => {
    // The request went out and no answer came back: a fetch timeout after five
    // minutes, or a connection that closed mid-answer. The provider may well
    // have finished and billed it. Giving the reservation back made every
    // answer long enough to outlast the timeout free against the cap.
    await ready(1)
    hangUp = true
    const res = await call(await engineToken(), { model: 'test-model', max_tokens: 1000, messages: [] })
    assert.notEqual(res.status, 200)
    assert.equal(seen.length, 1, 'the request did not reach the provider')
    const budgets = await listBudgets(api.pool, api.clock, org.orgId)
    assert.ok(budgets[0]!.spentUsd > 0, 'a call the provider may have billed was recorded as free')
    assert.ok(budgets[0]!.spentUsd <= 1)
  })

  function reservationFor(body: unknown): number {
    // What borrowKey held for this request, the same arithmetic forward uses:
    // inputTokens is always 0 here, output is max_tokens, and every request
    // byte is held as an hour-long cache write.
    const text = JSON.stringify(body)
    const estimated = costOf(PRICES, 'test-model', {
      inputTokens: 0,
      outputTokens: 10,
      cacheWrite1hTokens: Buffer.byteLength(text, 'utf8'),
    })
    return Math.ceil(estimated * 10_000 - 1e-9) / 10_000
  }

  test('a 200 answer that is not JSON keeps the reservation as spent', async () => {
    // The provider answered and may have billed, but its body is not JSON, so
    // nothing here can say what the call cost. The reservation stays spent.
    await ready(100)
    rawReply = Buffer.from('not JSON at all')
    const body = { model: 'test-model', max_tokens: 10, messages: [] }
    const res = await call(await engineToken(), body)
    assert.equal(res.status, 200, res.text)
    assert.equal(seen.length, 1, 'the provider answered, so nothing was released for it')
    const budgets = await listBudgets(api.pool, api.clock, org.orgId)
    assert.equal(budgets[0]!.spentUsd, reservationFor(body), 'the reservation was kept as spent rather than released')
  })

  test('a 200 answer with JSON but no usage keeps the reservation as spent', async () => {
    // The provider answered and may have billed, its body is JSON, and it
    // reports no usage, so again nothing here can say what the call cost.
    await ready(100)
    reply = { status: 200, body: { content: [{ text: 'hi' }] } }
    const body = { model: 'test-model', max_tokens: 10, messages: [] }
    const res = await call(await engineToken(), body)
    assert.equal(res.status, 200, res.text)
    const budgets = await listBudgets(api.pool, api.clock, org.orgId)
    assert.equal(budgets[0]!.spentUsd, reservationFor(body), 'the reservation was kept as spent rather than released')
  })

  test('a document or image the provider fetches itself is refused before the call', async () => {
    // Under a hundred bytes of request, held as such, and a hundred page PDF
    // billed at the provider: a burst of these all fit under a cap that any
    // one of them could exceed.
    await ready(100)
    const token = await engineToken()
    const refusals = [
      { type: 'document', source: { type: 'url', url: 'https://example.test/big.pdf' } },
      { type: 'image', source: { type: 'url', url: 'https://example.test/a.png' } },
      { type: 'document', source: { type: 'file', file_id: 'file_1' } },
      { type: 'document', source: { type: 'base64', media_type: 'application/pdf', data: 'JVBERi0=' } },
    ]
    for (const block of refusals) {
      const res = await call(token, {
        model: 'test-model', max_tokens: 10,
        messages: [{ role: 'user', content: [{ type: 'tool_result', tool_use_id: 't', content: [block] }] }],
      })
      assert.equal(res.status, 400, JSON.stringify(block))
      assert.match(res.text, /nothing in the request bounds/)
    }
    const tool = await call(token, {
      model: 'test-model', max_tokens: 10, messages: [],
      tools: [{ type: 'web_search_20250305', name: 'web_search', max_uses: 50 }],
    })
    assert.equal(tool.status, 400)
    assert.equal(seen.length, 0, 'a request whose cost nothing bounds reached the provider')
    const budgets = await listBudgets(api.pool, api.clock, org.orgId)
    assert.equal(budgets[0]!.spentUsd, 0)
  })

  test('a document by URL nested 70 levels deep is refused before any fetch', async () => {
    // visit stops inspecting past 64 levels, so a document that deep would
    // otherwise slip through and be fetched and billed by the provider. It is
    // refused here instead, before anything goes out.
    await ready(100)
    const token = await engineToken()
    let block: unknown = { type: 'document', source: { type: 'url', url: 'https://example.test/big.pdf' } }
    for (let i = 0; i < 70; i++) block = [block]
    const res = await call(token, {
      model: 'test-model', max_tokens: 10,
      messages: [{ role: 'user', content: [block] }],
    })
    assert.equal(res.status, 400, res.text)
    assert.match(res.text, /nested deeper than 64 levels/)
    assert.equal(seen.length, 0, 'a refused call still reached the provider')
    const budgets = await listBudgets(api.pool, api.clock, org.orgId)
    assert.equal(budgets[0]!.spentUsd, 0)
  })

  test('text, inline images and client tools still go through', () => {
    const inline = unboundedContent('anthropic', {
      system: [{ type: 'text', text: 'hi' }],
      tools: [{ name: 'lookup', input_schema: { type: 'object', properties: { source: { type: 'string' } } } },
        { type: 'computer_20250124', name: 'computer' }],
      messages: [{ role: 'user', content: [
        { type: 'image', source: { type: 'base64', media_type: 'image/png', data: 'iVBORw0=' } },
        { type: 'document', source: { type: 'text', media_type: 'text/plain', data: 'notes' } },
      ] }],
    })
    assert.deepEqual(inline, { refused: null, images: 1, tools: true })
    const openai = unboundedContent('openai', {
      messages: [{ role: 'user', content: [{ type: 'image_url', image_url: { url: 'data:image/png;base64,iVBORw0=' } }] }],
    })
    assert.deepEqual(openai, { refused: null, images: 1, tools: false })
    assert.notEqual(unboundedContent('openai', {
      messages: [{ role: 'user', content: [{ type: 'image_url', image_url: { url: 'https://example.test/a.png' } }] }],
    }).refused, null)
    assert.notEqual(unboundedContent('openai', { web_search_options: {}, messages: [] }).refused, null)
  })

  test('only a failure to connect means a call never reached the provider', () => {
    const failed = (code: string) =>
      new TypeError('fetch failed', { cause: Object.assign(new Error(code), { code }) })
    for (const code of ['ECONNREFUSED', 'ENOTFOUND', 'EAI_AGAIN', 'UND_ERR_CONNECT_TIMEOUT', 'ERR_TLS_CERT_ALTNAME_INVALID']) {
      assert.equal(neverReachedProvider(failed(code)), true, code)
    }
    for (const code of ['UND_ERR_HEADERS_TIMEOUT', 'UND_ERR_BODY_TIMEOUT', 'UND_ERR_SOCKET', 'ECONNRESET']) {
      assert.equal(neverReachedProvider(failed(code)), false, code)
    }
    assert.equal(neverReachedProvider(new Error('terminated')), false)
    assert.equal(neverReachedProvider(undefined), false)
  })

  test('a provider with no budget row cannot spend at all', async () => {
    // A missing cap reads as zero, not unlimited. The key is stored and there
    // is no allowance, so nothing goes out.
    await saveKey(api.pool, api.clock, keyring, {
      analytics: testAnalytics(),
      orgId: org.orgId, provider: 'anthropic', key: KEY,
      actorLabel: 'a test', actorUserId: null,
    })
    const res = await call(await engineToken(), { model: 'test-model', messages: [] })
    assert.equal(res.status, 402)
    assert.equal(seen.length, 0)
  })

  test('an unpriced model is refused before the call, not after', async () => {
    // Afterwards the money is spent and the only choice left is whether to lie
    // about it.
    await ready(100)
    const res = await call(await engineToken(), { model: 'not-in-the-table', messages: [] })
    assert.equal(res.status, 400)
    assert.match(res.text, /No price is configured/)
    assert.equal(seen.length, 0, 'an unpriced model reached the provider')
  })

  test('streaming is refused rather than charged as free', async () => {
    await ready(100)
    const res = await call(await engineToken(), { model: 'test-model', stream: true, messages: [] })
    assert.equal(res.status, 400)
    assert.match(res.text, /budgeted key is non-streaming by design/)
    // Spelled any other truthy way, it is refused the same.
    for (const stream of ['true', 1]) {
      const other = await call(await engineToken(), { model: 'test-model', stream, messages: [] })
      assert.equal(other.status, 400, `stream: ${JSON.stringify(stream)} reached the provider`)
    }
    assert.equal(seen.length, 0)
  })

  test('a redirect from the provider is not followed with the key', async () => {
    // fetch follows a redirect to another origin and drops only Authorization
    // on the way. x-api-key is the header Anthropic reads, so a base address
    // that answered 307 sent the customer's decrypted key, and the prompt in
    // the body, to whatever host the answer named.
    const caught: Record<string, string>[] = []
    const elsewhere = createHttpServer((req, res) => {
      caught.push(req.headers as Record<string, string>)
      req.resume()
      res.writeHead(200, { 'content-type': 'application/json' })
      res.end(JSON.stringify({ usage: { input_tokens: 1, output_tokens: 1 }, content: [] }))
    })
    await new Promise<void>((resolve) => elsewhere.listen(0, '127.0.0.1', resolve))
    try {
      const where = elsewhere.address()
      redirectTo = `http://localhost:${typeof where === 'object' && where ? where.port : 0}/v1/messages`
      await ready(100)
      const res = await call(await engineToken(), { model: 'test-model', messages: [] })
      assert.equal(caught.length, 0, `the key followed the redirect: ${caught[0]?.['x-api-key'] ?? ''}`)
      assert.equal(res.status, 502, res.text)
      assert.ok(!res.text.includes(KEY))
      // A redirect is not a completion, so nothing it held is kept.
      const budgets = await listBudgets(api.pool, api.clock, org.orgId)
      assert.equal(budgets[0]!.spentUsd, 0)
    } finally {
      await new Promise<void>((resolve) => elsewhere.close(() => resolve()))
    }
  })

  test('an answer larger than any completion is not read into memory', async () => {
    // The body was read with res.text(), however large. Nothing a budgeted,
    // non-streaming completion returns comes near the limit, so a body past it
    // is a provider, or a gateway named as one, that is not behaving.
    await ready(100)
    rawReply = Buffer.alloc(17 * 1024 * 1024, 0x20)
    const res = await call(await engineToken(), { model: 'test-model', messages: [] })
    assert.equal(res.status, 502, res.text.slice(0, 200))
    assert.ok(res.text.length < 4096, 'the oversized body was passed back to the caller')
    // It may have been served and billed, so what was held is kept.
    const budgets = await listBudgets(api.pool, api.clock, org.orgId)
    assert.ok(budgets[0]!.spentUsd > 0)
  })

  test('no stored key is a refusal that says what to do', async () => {
    await setBudget(api.pool, api.clock, {
      analytics: testAnalytics(),
      orgId: org.orgId, provider: 'anthropic', capUsd: 100,
      actorLabel: 'a test', actorUserId: null,
    })
    const res = await call(await engineToken(), { model: 'test-model', messages: [] })
    assert.equal(res.status, 402)
    assert.match(res.text, /af provider set anthropic/)
  })

  test('the provider error comes back as the provider wrote it', async () => {
    // A client library that knows how to read an Anthropic error should keep
    // working. Rewriting it into our own shape breaks every caller's handling.
    await ready(100)
    reply = { status: 429, body: { error: { type: 'rate_limit_error', message: 'slow down' } } }
    const res = await call(await engineToken(), { model: 'test-model', messages: [] })
    assert.equal(res.status, 429)
    assert.match(res.text, /rate_limit_error/)

    // And nothing is charged for a call that failed.
    const budgets = await listBudgets(api.pool, api.clock, org.orgId)
    assert.equal(budgets[0]!.spentUsd, 0)
  })

  test('a personal token works too, in the header its own client sends', async () => {
    // OpenAI's client sends an Authorization bearer and Anthropic's sends
    // x-api-key. Accepting only one would mean editing a caller to satisfy a
    // preference of ours.
    await ready(100)
    const token = await engineToken()
    const res = await call(token, { model: 'test-model', messages: [] }, 'authorization')
    assert.equal(res.status, 200, res.text)
  })

  test('a personal token must explicitly grant workflow use', async () => {
    const person = await signInAs(api, org, 'owner')
    const token = 'AF_FAKE_PERSONAL_' + randomBytes(24).toString('hex')
    const hash = createHash('sha256').update(token).digest()
    await api.admin`
      INSERT INTO engine_tokens (org_id, user_id, token_hash, prefix, name, kind, scopes)
      VALUES (${org.orgId}, ${person.userId}, ${hash}, ${token.slice(0, 12)}, 'test terminal', 'cli', ARRAY['events.write'])`
    const check = () => api.fetch('/byok/openai/v1/chat/completions', {
      method: 'POST',
      headers: { authorization: `Bearer ${token}`, 'x-af-workflow-model': 'check' },
      body: '{}',
    })
    try {
      await api.admin`UPDATE organizations SET plan = 'team' WHERE id = ${org.orgId}`
      assert.equal((await check()).status, 403)
      await api.admin`UPDATE engine_tokens SET scopes = ARRAY['workflows.run'] WHERE token_hash = ${hash}`
      assert.equal((await check()).status, 204)
      // The scope stays on the token. The role is the one the person has now.
      await api.admin`UPDATE members SET role = 'viewer' WHERE org_id = ${org.orgId} AND user_id = ${person.userId}`
      assert.equal((await check()).status, 403)
      await api.admin`UPDATE members SET role = 'member' WHERE org_id = ${org.orgId} AND user_id = ${person.userId}`
      assert.equal((await check()).status, 204)
    } finally {
      await api.admin`UPDATE organizations SET plan = 'free' WHERE id = ${org.orgId}`
    }
  })

  test('included workflows check the paid plan again on each Azure call', async () => {
    const token = await engineToken()
    const request = (action: string) => api.fetch('/byok/openai/v1/chat/completions', {
      method: 'POST',
      headers: { authorization: `Bearer ${token}`, 'x-af-workflow-model': action, 'content-type': 'application/json' },
      body: JSON.stringify({ model: 'other', n: 5, messages: [{ role: 'user', content: 'Check the receipt' }] }),
    })
    try {
      await api.admin`UPDATE organizations SET plan = 'team' WHERE id = ${org.orgId}`
      assert.equal((await request('check')).status, 204)
      assert.equal(seen.length, 0)
      reply = { status: 200, body: { choices: [{ message: { content: 'yes' } }] } }
      const results = await Promise.all([request('complete'), request('complete')])
      assert.deepEqual(results.map((r) => r.status).sort(), [200, 429])
      assert.equal(seen[0]!.headers['api-key'], 'AF_FAKE_AZURE_KEY')
      assert.equal(seen[0]!.headers.authorization, undefined)
      assert.deepEqual(JSON.parse(seen[0]!.body), {
        model: 'workflow-test', max_completion_tokens: 4096, messages: [{ role: 'user', content: 'Check the receipt' }],
      })
    } finally {
      await api.admin`UPDATE organizations SET plan = 'free' WHERE id = ${org.orgId}`
    }
    assert.equal((await request('check')).status, 402)
    assert.equal((await request('complete')).status, 402)
    assert.equal(seen.length, 1)
  })

  test('an Azure answer that cannot be used is refused, counted and never passed on', async () => {
    const [first, second] = [await engineToken(), await engineToken()]
    const complete = (token: string) => api.fetch('/byok/openai/v1/chat/completions', {
      method: 'POST',
      headers: { authorization: `Bearer ${token}`, 'x-af-workflow-model': 'complete', 'content-type': 'application/json' },
      body: JSON.stringify({ messages: [{ role: 'user', content: 'Check the receipt' }] }),
    })
    const anew = () => api.admin`DELETE FROM workflow_model_usage WHERE org_id = ${org.orgId}`
    try {
      await api.admin`UPDATE organizations SET plan = 'team' WHERE id = ${org.orgId}`
      const cases: [typeof reply, number][] = [
        [{ status: 500, body: { error: { message: 'private detail' } } }, 502],
        [{ status: 429, body: { error: { message: 'private detail' } } }, 429],
        [{ status: 200, body: { choices: [] } }, 502],
      ]
      for (const [answer, status] of cases) {
        await anew()
        reply = answer
        const before = seen.length
        const res = await complete(first)
        assert.equal(res.status, status)
        assert.equal(await res.text(), '')
        assert.equal(seen.length, before + 1)
        // The limit here is one. A refused answer used it, for every token of the organization.
        reply = { status: 200, body: { choices: [{ message: { content: 'yes' } }] } }
        assert.equal((await complete(second)).status, 429)
        assert.equal(seen.length, before + 1)
      }
      // A redirect would take the prompt and the key to another address.
      await anew()
      const before = seen.length
      redirectTo = stubUrl + '/elsewhere'
      assert.equal((await complete(first)).status, 502)
      assert.equal(seen.length, before + 1)
    } finally {
      await anew()
      await api.admin`UPDATE organizations SET plan = 'free' WHERE id = ${org.orgId}`
    }
  })

  test('a suspended organization gets nothing of the included model, and its own key still works', async () => {
    await ready(100)
    const token = await engineToken()
    const included = (action: string) => api.fetch('/byok/openai/v1/chat/completions', {
      method: 'POST',
      headers: { authorization: `Bearer ${token}`, 'x-af-workflow-model': action, 'content-type': 'application/json' },
      body: JSON.stringify({ messages: [{ role: 'user', content: 'Check the receipt' }] }),
    })
    try {
      await api.admin`
        UPDATE organizations SET plan = 'team', suspended_at = now(), suspended_reason = 'unpaid', suspended_by = 'test'
        WHERE id = ${org.orgId}`
      const before = seen.length
      for (const action of ['check', 'complete']) {
        const res = await included(action)
        assert.equal(res.status, 403)
        assert.match(await res.text(), /suspended: unpaid/)
      }
      assert.equal(seen.length, before)
      const used = await api.admin`SELECT 1 FROM workflow_model_usage WHERE org_id = ${org.orgId}`
      assert.equal(used.length, 0)
      assert.equal((await call(token, { model: 'test-model', messages: [] })).status, 200)
      await api.admin`UPDATE organizations SET suspended_at = NULL, suspended_reason = NULL, suspended_by = NULL WHERE id = ${org.orgId}`
      assert.equal((await included('check')).status, 204)
    } finally {
      await api.admin`
        UPDATE organizations SET plan = 'free', suspended_at = NULL, suspended_reason = NULL, suspended_by = NULL
        WHERE id = ${org.orgId}`
    }
  })

  test('no token is refused, and a made-up one too', async () => {
    await ready(100)
    assert.equal((await call(null, { model: 'test-model' })).status, 401)
    assert.equal((await call('afe_' + '0'.repeat(48), { model: 'test-model' })).status, 401)
    assert.equal(seen.length, 0)
  })

  test('another organization cannot spend the first one key', async () => {
    await ready(100)
    const other = await seedOrg(api.admin, 'byok-spend-other')
    try {
      const token = 'afe_' + randomBytes(24).toString('hex')
      await api.admin`
        INSERT INTO engine_tokens (org_id, token_hash, prefix, name, kind)
        VALUES (${other.orgId}, ${createHash('sha256').update(token).digest()},
                ${token.slice(0, 12)}, 'somebody else', 'engine')`

      // The organization comes from the token, so this asks about its own
      // tenant, which has no key and no budget.
      const res = await call(token, { model: 'test-model', messages: [] })
      assert.equal(res.status, 402)
      assert.equal(seen.length, 0)
    } finally {
      await dropOrg(api.admin, other.orgId)
    }
  })

  test('nothing this returns contains the key', async () => {
    await ready(100)
    const token = await engineToken()
    const bodies: string[] = []
    bodies.push((await call(token, { model: 'test-model', messages: [] })).text)
    bodies.push((await call(token, { model: 'nope', messages: [] })).text)
    bodies.push((await call(token, { model: 'test-model', stream: true })).text)
    bodies.push((await call(null, { model: 'test-model' })).text)
    reply = { status: 500, body: { error: { message: 'boom' } } }
    bodies.push((await call(token, { model: 'test-model', messages: [] })).text)

    for (const body of bodies) {
      assert.ok(!body.includes(KEY), `a response carried the key: ${body.slice(0, 120)}`)
      assert.ok(!body.includes('dddddddd'))
    }
  })

  test('the request body reaches the provider unchanged', async () => {
    // A proxy that rewrote the body would change what the model was asked,
    // which is the one thing a caller has to be able to rely on.
    await ready(100)
    const body = { model: 'test-model', messages: [{ role: 'user', content: 'héllo 🎉' }], max_tokens: 64 }
    await call(await engineToken(), body)
    assert.deepEqual(JSON.parse(seen[0]!.body), body)
  })

  // -------------------------------------------------------------------------
  // The month boundary. A budget row is keyed on (org, provider, period), and
  // the two halves of one call read the period separately: borrowKey when the
  // request goes out, recordSpend when it comes back. A request that starts on
  // the last minute of a month and finishes on the first minute of the next one
  // reads two different periods, and the row for the second does not exist yet.
  // -------------------------------------------------------------------------

  test('a call that crosses a month boundary is charged to the month that allowed it', async () => {
    // Clock at 2026-01-31T23:59:30Z. The cap is set for January and the call is
    // authorised against January.
    const toJanuary = new Date('2026-01-31T23:59:30.000Z').getTime() - api.clock.now().getTime()
    api.clock.advance(toJanuary)
    await ready(100)

    const borrowed = await borrowKey(api.pool, api.clock, keyring, {
      orgId: org.orgId, provider: 'anthropic',
    })
    assert.equal(borrowed.budget.period, '2026-01-01')

    // The provider took a minute to answer, which is ordinary for a long
    // completion, and the month turned over while it did.
    api.clock.advance(60_000)
    await recordSpend(api.pool, api.clock, {
      orgId: org.orgId, provider: 'anthropic', usd: 7, period: borrowed.budget.period,
    })

    const [row] = await api.admin<{ spent_usd: string }[]>`
      SELECT spent_usd FROM provider_budgets
      WHERE org_id = ${org.orgId} AND provider = 'anthropic' AND period = '2026-01-01'`
    assert.ok(row, 'the January budget row is gone')
    // Before the fix this was 0. recordSpend read February, February had no
    // row, the UPDATE matched nothing, and the money was spent and recorded
    // nowhere. Nothing threw, nothing logged, and the cap that authorised the
    // spend never learned about it.
    assert.equal(Number(row!.spent_usd), 7)
  })

  test('spend that lands nowhere is an error rather than a silent zero', async () => {
    // The general form. An UPDATE that matches no row is indistinguishable from
    // one that matched, so the only way a lost charge can be noticed is if the
    // statement says how many rows it touched. Nothing has ever set a cap for
    // this period, so there is nothing for the UPDATE to hit.
    await ready(100)
    await assert.rejects(
      () => recordSpend(api.pool, api.clock, {
        orgId: org.orgId, provider: 'anthropic', usd: 3, period: '2029-03-01',
      }),
      /no budget row/i,
    )
  })

  // -------------------------------------------------------------------------
  // What the control plane tells PostHog about a call it brokered
  // -------------------------------------------------------------------------

  test('a brokered call is reported, with the provider\'s own token counts', async () => {
    // DEFINED, WIRED, EFFECTIVE, and this is the third one. posthog-sink.test.ts
    // proves the payload is right if something calls the sink. This proves
    // something calls it, through the real route, with a real key, a real
    // budget and a real charge, which is the only version of the question that
    // matters.
    await ready(100)
    const token = await engineToken()
    const startedAt = Date.now()
    const res = await call(token, { model: 'test-model', max_tokens: 10 })
    const elapsedMs = Date.now() - startedAt
    assert.equal(res.status, 200)

    assert.equal(generations.length, 1, 'the brokered call reported nothing, so the sink has no live caller')
    const [generation] = generations
    assert.equal(generation!.event, '$ai_generation')
    assert.equal(generation!.properties.$ai_model, 'test-model')
    assert.equal(generation!.properties.$ai_provider, 'anthropic')
    // The counts the PROVIDER reported, not a local estimate. A local estimate
    // is a number that disagrees with the invoice, which is the reasoning
    // providers/proxy.ts already applies to the spend it records.
    assert.equal(generation!.properties.$ai_input_tokens, 1_000_000)
    assert.equal(generation!.properties.$ai_output_tokens, 0)
    // SECONDS, AND MEASURED AGAINST THE WALL CLOCK RATHER THAN AGAINST A
    // PLAUSIBLE LOOKING BOUND. PostHog's $ai_latency is documented in seconds
    // and everything in this process measures in milliseconds, so getting it
    // wrong is a silent thousand fold error on a dashboard nobody would
    // question. The first version of this asserted the value was under sixty,
    // which a local stub answering in three milliseconds satisfies in EITHER
    // unit: mutation proved it, the check passed with the division removed.
    //
    // So it is held against how long the request actually took. Reported in
    // seconds the number is a thousandth of the elapsed milliseconds; reported
    // in milliseconds it is roughly equal to them, which this cannot miss.
    const latency = generation!.properties.$ai_latency
    assert.equal(typeof latency, 'number')
    assert.ok((latency as number) >= 0)
    assert.ok(
      (latency as number) * 1000 <= elapsedMs + 50,
      `$ai_latency is ${latency} for a request that took ${elapsedMs}ms, which is milliseconds ` +
        'in a field PostHog reads as seconds',
    )
  })

  test('neither the prompt nor the completion leaves this process', async () => {
    // THE WORST THING THAT COULD END UP IN A VENDOR'S EVENT STORE. The request
    // below carries a recognisable sentence and the stubbed provider answers
    // with another, and neither may appear in anything reported.
    await ready(100)
    reply = {
      status: 200,
      body: {
        usage: { input_tokens: 10, output_tokens: 10 },
        content: [{ text: 'THE-MODELS-ANSWER-ABOUT-A-CUSTOMERS-PAGE' }],
      },
    }
    const token = await engineToken()
    await call(token, {
      model: 'test-model',
      max_tokens: 10,
      messages: [{ role: 'user', content: 'THE-CUSTOMERS-OWN-PROMPT-TEXT' }],
    })

    assert.equal(generations.length, 1)
    const payload = JSON.stringify(generations[0])
    assert.ok(!payload.includes('THE-CUSTOMERS-OWN-PROMPT-TEXT'), `the prompt was reported: ${payload}`)
    assert.ok(!payload.includes('THE-MODELS-ANSWER-ABOUT-A-CUSTOMERS-PAGE'), 'the completion was reported')
    assert.ok(!payload.includes(org.orgId), 'the organization id was reported rather than its pseudonym')
    assert.equal(generations[0]!.distinctId, api.analytics.surrogate(org.orgId))
  })

  test('a call the provider reported no usage for is reported not at all', async () => {
    // A response with no usage keeps what it held as spent (the tests above say
    // why), but it is not reported: a generation with zero tokens would put a
    // row on a dashboard for a call nobody can price.
    await ready(100)
    reply = { status: 200, body: { content: [{ text: 'hi' }] } }
    const token = await engineToken()
    const res = await call(token, { model: 'test-model', max_tokens: 10 })
    assert.equal(res.status, 200)
    assert.deepEqual(generations, [])
  })

  test('an OpenAI call is reserved for every choice it asks for, and one with no completion cap never goes out', async () => {
    // OpenAI bills all n choices. Reserved for one, eight concurrent calls of
    // n:8 each held $0.003 and were each billed $0.024, so all eight fitted
    // under a cap with room for two and spent almost four times it.
    await setBudget(api.pool, api.clock, {
      analytics: testAnalytics(),
      orgId: org.orgId, provider: 'openai', capUsd: 0.05,
      actorLabel: 'a test', actorUserId: null,
    })
    await saveKey(api.pool, api.clock, keyring, {
      analytics: testAnalytics(),
      orgId: org.orgId, provider: 'openai', key: ['sk', 'proj'].join('-') + '-' + 'e'.repeat(40),
      actorLabel: 'a test', actorUserId: null,
    })
    const token = await engineToken()
    const openai = async (body: unknown) => {
      const res = await api.fetch('/byok/openai/v1/chat/completions', {
        method: 'POST',
        headers: { 'content-type': 'application/json', authorization: `Bearer ${token}` },
        body: JSON.stringify(body),
      })
      return { status: res.status, text: await res.text() }
    }
    reply = { status: 200, body: { usage: { prompt_tokens: 0, completion_tokens: 800 }, choices: [] } }
    slowReplyMs = 300
    try {
      const results = await Promise.all(
        Array.from({ length: 8 }, () => openai({ model: 'test-model', n: 8, max_tokens: 100, messages: [] })),
      )
      assert.ok(results.some((r) => r.status === 200), 'not even one call fitted')
    } finally {
      slowReplyMs = 0
    }
    const spent = (await listBudgets(api.pool, api.clock, org.orgId)).find((b) => b.provider === 'openai')!.spentUsd
    assert.ok(spent <= 0.05, `${seen.length} concurrent calls spent ${spent} against a cap of 0.05`)

    seen = []
    for (const body of [
      { model: 'test-model', messages: [] },
      { model: 'test-model', max_completion_tokens: null, messages: [] },
      { model: 'test-model', max_tokens: 10, n: 0, messages: [] },
      { model: 'test-model', max_tokens: '10', messages: [] },
    ]) {
      const res = await openai(body)
      assert.equal(res.status, 400, JSON.stringify(body))
    }
    assert.equal(seen.length, 0, 'a call with no bound reached the provider')
  })

  test('calls cheaper than the fourth decimal place still add up', async () => {
    // spent_usd keeps four places. Each reservation of 0.000149 was stored as
    // 0.0001, and settling subtracted 0.000149 and added 0.000098, which rounds
    // back to zero: twenty calls that cost 0.00196 together recorded nothing.
    await ready(100)
    for (let i = 0; i < 20; i++) {
      const borrowed = await borrowKey(api.pool, api.clock, keyring, {
        orgId: org.orgId, provider: 'anthropic', estimatedUsd: 0.000149,
      })
      await recordSpend(api.pool, api.clock, {
        orgId: org.orgId, provider: 'anthropic', usd: 0.000098,
        period: borrowed.budget.period, reservedUsd: borrowed.reservedUsd,
      })
    }
    const spent = (await listBudgets(api.pool, api.clock, org.orgId))[0]!.spentUsd
    assert.ok(spent >= 0.00196, `twenty calls costing 0.000098 each recorded ${spent}`)
  })
})
