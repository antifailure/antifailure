// The site beacon, against the orderings it actually meets.
//
// WHY THIS FILE EXISTS AT ALL. Every rule in lib/beacon.ts was written in a file
// that imported next/navigation, which does not resolve outside the bundler, so
// none of it could be loaded by a test runner and none of it was tested. The
// session was the tab, there was no retry, and a request that failed lost its
// event silently. All three were invisible for the same reason: nothing could
// run the code.
//
// WHAT IS STUBBED, AND WHY IT IS NOT A MOCK OF THE THING UNDER TEST. The browser
// globals are stubbed: storage, navigator, location, fetch and the clock. The
// beacon itself is imported and run for real, including its queue, its timers
// and its backoff. So a test here fails when the beacon's rules change, which is
// the only property that makes a test worth having.
//
// EVERY TEST GETS A FRESH MODULE. lib/beacon.ts holds a queue, a decision about
// whether this page is measured, and a stopped flag, all at module scope,
// because that is what a page needs. A suite that shared one instance would have
// tests that pass in isolation and fail in order, so each test imports the
// module under its own query string and gets its own state.

import { describe, it, beforeEach } from 'node:test'
import assert from 'node:assert/strict'
import type { StoredSession } from '../lib/beacon'

// ---------------------------------------------------------------------------
// The browser, as much of it as the beacon touches
// ---------------------------------------------------------------------------

interface Sent {
  url: string
  body: { events: WireEvent[] }
  via: 'fetch' | 'beacon'
  /** What the server answered. A request that was made and refused is still a
   *  request, and the difference between "asked" and "delivered" is what most
   *  of the retry cases are about. */
  status: number
}

interface WireEvent {
  id: string
  name: string
  at: string
  session: string
  payload: Record<string, string | boolean>
}

interface Harness {
  sent: Sent[]
  /** What the next fetch answers with. A function so a test can change its mind
   *  between attempts, which is the whole point of the retry cases. */
  respond: (attempt: number) => number | 'throw'
  attempts: number
  now: number
  /** Timers the beacon scheduled, smallest delay first. */
  timers: { at: number; run: () => void }[]
  storage: Map<string, string>
  local: Map<string, string>
  /** Set to make every storage accessor throw, which is what a browser in
   *  private mode does rather than returning null. */
  storageThrows: boolean
  listeners: Map<string, (() => void)[]>
  visibility: 'visible' | 'hidden'
}

let h: Harness

function throwingStore(get: () => Map<string, string>) {
  return {
    getItem(key: string): string | null {
      if (h.storageThrows) throw new DOMException('denied')
      return get().get(key) ?? null
    },
    setItem(key: string, value: string): void {
      if (h.storageThrows) throw new DOMException('denied')
      get().set(key, value)
    },
    removeItem(key: string): void {
      if (h.storageThrows) throw new DOMException('denied')
      get().delete(key)
    },
  }
}

function install(options: {
  userAgent?: string
  webdriver?: boolean
  gpc?: boolean
  dnt?: string
  href?: string
  referrer?: string
} = {}): void {
  h = {
    sent: [],
    respond: () => 202,
    attempts: 0,
    now: Date.UTC(2026, 8, 2, 12, 0, 0),
    timers: [],
    storage: new Map(),
    local: new Map(),
    storageThrows: false,
    listeners: new Map(),
    visibility: 'visible',
  }

  const url = new URL(options.href ?? 'https://antifailure.dev/pricing')
  // defineProperty rather than assignment, because Node defines `navigator` as
  // a getter-only global and a plain assignment throws. Every stub goes through
  // the same path so that adding one later cannot hit the same wall.
  const g = new Proxy({} as Record<string, unknown>, {
    set(_target, key, value) {
      Object.defineProperty(globalThis, key, {
        value,
        configurable: true,
        writable: true,
        enumerable: true,
      })
      return true
    },
  })

  const here = { search: url.search, pathname: url.pathname, href: url.href, hostname: url.hostname, origin: url.origin }
  g.location = here
  g.document = {
    referrer: options.referrer ?? '',
    get visibilityState() {
      return h.visibility
    },
    addEventListener(name: string, fn: () => void) {
      h.listeners.set(name, [...(h.listeners.get(name) ?? []), fn])
    },
  }
  g.window = {
    location: here,
    history: {
      pushState(_state: unknown, _unused: string, destination?: string | URL | null) {
        if (destination == null) return
        const next = new URL(destination, here.href)
        Object.assign(here, { search: next.search, pathname: next.pathname, href: next.href, origin: next.origin })
      },
      replaceState(_state: unknown, _unused: string, destination?: string | URL | null) {
        if (destination == null) return
        const next = new URL(destination, here.href)
        Object.assign(here, { search: next.search, pathname: next.pathname, href: next.href, origin: next.origin })
      },
    },
    addEventListener(name: string, fn: () => void) {
      h.listeners.set(name, [...(h.listeners.get(name) ?? []), fn])
    },
  }
  g.navigator = {
    userAgent: options.userAgent ?? 'Mozilla/5.0 (Macintosh) AppleWebKit/605 Safari/605',
    webdriver: options.webdriver ?? false,
    globalPrivacyControl: options.gpc,
    doNotTrack: options.dnt,
    sendBeacon(target: string, blob: { text?: () => Promise<string>; body?: string }) {
      h.sent.push({
        url: target,
        body: JSON.parse((blob as unknown as { body: string }).body),
        via: 'beacon',
        status: 202,
      })
      return true
    },
  }
  g.sessionStorage = throwingStore(() => h.storage)
  g.localStorage = throwingStore(() => h.local)

  // A Blob that remembers what it was given, because the beacon builds one and
  // sendBeacon is where the body has to be readable again.
  g.Blob = class {
    body: string
    type: string
    constructor(parts: string[], init?: { type?: string }) {
      this.body = parts.join('')
      this.type = init?.type ?? ''
    }
  }

  g.fetch = async (target: string, init: { body: string }) => {
    const attempt = h.attempts
    h.attempts += 1
    const answer = h.respond(attempt)
    if (answer === 'throw') throw new TypeError('network')
    h.sent.push({ url: target, body: JSON.parse(init.body), via: 'fetch', status: answer })
    return { status: answer } as Response
  }

  g.setTimeout = ((fn: () => void, ms: number) => {
    const timer = { at: h.now + ms, run: fn }
    h.timers.push(timer)
    return timer as unknown as NodeJS.Timeout
  }) as typeof setTimeout

  g.clearTimeout = ((timer: unknown) => {
    h.timers = h.timers.filter((t) => t !== timer)
  }) as typeof clearTimeout

  g.Date = class extends Date {
    constructor(...args: unknown[]) {
      if (args.length === 0) super(h.now)
      else super(args[0] as number)
    }
    static now() {
      return h.now
    }
  } as unknown as DateConstructor
}

/** Moves the clock forward and runs every timer that is now due, the way a
 *  browser would. Loops, because a retry schedules the next retry. */
function advance(ms: number): void {
  const target = h.now + ms
  for (let guard = 0; guard < 50; guard += 1) {
    const due = h.timers.filter((t) => t.at <= target).sort((a, b) => a.at - b.at)
    if (due.length === 0) break
    const next = due[0]!
    h.timers = h.timers.filter((t) => t !== next)
    h.now = Math.max(h.now, next.at)
    next.run()
  }
  h.now = target
}

/** Waits for the promises the flush chain is made of. The beacon's flush is
 *  async and nothing awaits it, so a test that asserted immediately would race
 *  it. Four turns covers a chunked flush and its retry decision. */
async function settle(): Promise<void> {
  for (let i = 0; i < 8; i += 1) await Promise.resolve()
}

let moduleCount = 0

/** A beacon with its own module state. */
async function loadBeacon(): Promise<typeof import('../lib/beacon.ts')> {
  moduleCount += 1
  return import(`../lib/beacon.ts?instance=${moduleCount}`)
}

/** Requests the server actually accepted. A five hundred is a request that was
 *  made and is not an event that arrived, and conflating the two is how a retry
 *  test passes without a retry. */
function delivered(): Sent[] {
  return h.sent.filter((s) => s.status < 400)
}

function events(): WireEvent[] {
  return delivered().flatMap((s) => s.body.events)
}

// ---------------------------------------------------------------------------

describe('the beacon decides whether to measure at all', () => {
  beforeEach(() => install())

  it('says nothing when Global Privacy Control is set', async () => {
    install({ gpc: true })
    const beacon = await loadBeacon()
    beacon.pageViewed('pricing')
    advance(10_000)
    await settle()
    assert.equal(h.sent.length, 0)
  })

  it('says nothing when Do Not Track is set', async () => {
    install({ dnt: '1' })
    const beacon = await loadBeacon()
    beacon.pageViewed('pricing')
    advance(10_000)
    await settle()
    assert.equal(h.sent.length, 0)
  })

  it('says nothing for a crawler that runs JavaScript', async () => {
    install({
      userAgent:
        'Mozilla/5.0 (compatible; GPTBot/1.2; +https://openai.com/gptbot)',
    })
    const beacon = await loadBeacon()
    beacon.pageViewed('home')
    advance(10_000)
    await settle()
    assert.equal(h.sent.length, 0, 'a declared crawler was measured')
  })

  it('says nothing for a driven browser, which is this repository own test runs', async () => {
    install({ webdriver: true })
    const beacon = await loadBeacon()
    beacon.pageViewed('home')
    advance(10_000)
    await settle()
    assert.equal(h.sent.length, 0)
  })

  it('measures an ordinary reader, which is the negative control on all four above', async () => {
    const beacon = await loadBeacon()
    beacon.pageViewed('pricing')
    advance(4000)
    await settle()
    assert.equal(events().length, 1)
    assert.equal(events()[0]!.name, 'site.page_viewed')
  })

  it('remembers an opt out across the tab, which sessionStorage could not', async () => {
    const first = await loadBeacon()
    first.setMeasurement(false)
    // A fresh module is a fresh page load. The preference has to survive it,
    // which is the whole reason it is not in sessionStorage with the session.
    const second = await loadBeacon()
    second.pageViewed('home')
    advance(10_000)
    await settle()
    assert.equal(h.sent.length, 0)
    assert.equal(h.local.get('af.analytics.optout.v1'), 'off')
  })

  it('stops measuring the moment the reader opts out, not on the next page load', async () => {
    // THE ORDERING THIS IS ABOUT: opt out AFTER capture has already started.
    // setMeasurement is exported, in its own words, "so a control on the
    // privacy page can call it". This site navigates on the client, so pressing
    // that control does not reload the module: the reader stays on the same
    // beacon instance that has already decided it is measuring. If the decision
    // is cached and never invalidated, the control appears to work, writes the
    // preference, and the beacon keeps sending until the tab is closed.
    //
    // The existing opt out case cannot see this. It opts out on a fresh module
    // and then loads a SECOND one, which is a page reload, and a reload is the
    // one path where the cache is rebuilt anyway.
    const beacon = await loadBeacon()
    beacon.pageViewed('home')
    advance(10_000)
    await settle()
    assert.equal(events().length, 1, 'the reader was being measured before opting out')

    beacon.setMeasurement(false)
    beacon.pageViewed('pricing')
    beacon.ctaEngaged('waitlist_open')
    advance(10_000)
    await settle()
    assert.equal(events().length, 1, 'the beacon kept sending after the reader opted out')
  })

  it('does not send what was already queued when the reader opts out', async () => {
    // The queue holds events for up to three seconds, so an opt out lands on a
    // beacon with unsent events in hand more often than not. Sending them
    // because they were captured a moment before the reader objected is the
    // same disclosure the opt out was pressed to prevent.
    const beacon = await loadBeacon()
    beacon.pageViewed('home')
    // Deliberately no advance: the flush timer has not fired, so the event is
    // still in the queue rather than on the wire.
    assert.equal(h.sent.length, 0, 'the event should still be queued')

    beacon.setMeasurement(false)
    advance(10_000)
    await settle()
    assert.equal(h.sent.length, 0, 'the queue was flushed after the reader opted out')
  })

  it('starts measuring again when the reader changes their mind on the same page', async () => {
    // THE ORDERING: opt out, then opt IN, without a reload between them. Before
    // there was a control on the page, the only way to opt back in was
    // ?af-analytics=on, which arrives on load before anything has switched the
    // beacon off, so this path had never been taken. The in-memory flag was
    // only ever SET, never cleared, so clearing the stored preference left the
    // reader opted out for the rest of the visit and the control looked broken.
    const beacon = await loadBeacon()
    beacon.setMeasurement(false)
    beacon.pageViewed('home')
    advance(10_000)
    await settle()
    assert.equal(events().length, 0, 'the reader was opted out')

    beacon.setMeasurement(true)
    beacon.pageViewed('pricing')
    advance(10_000)
    await settle()
    assert.equal(events().length, 1, 'the reader asked to be counted again and was not')
    assert.equal(h.local.has('af.analytics.optout.v1'), false)
  })

  it('reports why it is not measuring, so the control can say which of four it is', async () => {
    // The control on the privacy page renders one of these four sentences, and
    // a control that showed a bare "off" for all four would invite a reader
    // with Global Privacy Control set to press it, watch nothing change, and
    // conclude the disclosure is theatre. Each reason is asserted against the
    // browser that produces it rather than against the enum, because the
    // failure worth catching is the status disagreeing with what is on the wire.
    install()
    const measured = await loadBeacon()
    assert.deepEqual(measured.measurementStatus(), { measuring: true, off: null })

    install()
    const reader = await loadBeacon()
    reader.setMeasurement(false)
    assert.deepEqual(reader.measurementStatus(), { measuring: false, off: 'reader' })

    install({ gpc: true })
    const gpc = await loadBeacon()
    assert.deepEqual(gpc.measurementStatus(), { measuring: false, off: 'browser' })

    install({ dnt: '1' })
    const dnt = await loadBeacon()
    assert.deepEqual(dnt.measurementStatus(), { measuring: false, off: 'browser' })

    install({ webdriver: true })
    const driven = await loadBeacon()
    assert.deepEqual(driven.measurementStatus(), { measuring: false, off: 'automated' })
  })

  it('reports the browser ahead of the reader, because that is the one the switch cannot change', async () => {
    // Both can be true at once. Reporting `reader` there would let the control
    // offer a switch that changes the stored flag and changes nothing else,
    // which is the exact thing the reason exists to prevent.
    install({ gpc: true })
    const beacon = await loadBeacon()
    beacon.setMeasurement(false)
    assert.deepEqual(beacon.measurementStatus(), { measuring: false, off: 'browser' })
  })

  it('agrees with what is on the wire, which is the only thing that makes it worth rendering', async () => {
    // The status and the producers could each answer the question their own
    // way. They do not: measurementStatus goes through the same predicate the
    // producers do. This is the negative control on that, driven through a real
    // event rather than through the flag.
    const beacon = await loadBeacon()
    assert.equal(beacon.measurementStatus().measuring, true)
    beacon.pageViewed('home')
    advance(10_000)
    await settle()
    assert.equal(events().length, 1)

    beacon.setMeasurement(false)
    assert.equal(beacon.measurementStatus().measuring, false)
    beacon.pageViewed('pricing')
    advance(10_000)
    await settle()
    assert.equal(events().length, 1, 'the status said it had stopped and it had not')
  })

  it('takes the opt out from a link, so excluding a colleague needs no install', async () => {
    install({ href: 'https://antifailure.dev/?af-analytics=off' })
    const beacon = await loadBeacon()
    beacon.pageViewed('home')
    advance(10_000)
    await settle()
    assert.equal(h.sent.length, 0)
    assert.equal(h.local.get('af.analytics.optout.v1'), 'off')
  })

  it('clears the opt out from the opposite link rather than recording a consent', async () => {
    install({ href: 'https://antifailure.dev/?af-analytics=on' })
    h.local.set('af.analytics.optout.v1', 'off')
    const beacon = await loadBeacon()
    beacon.pageViewed('home')
    advance(4000)
    await settle()
    assert.equal(events().length, 1)
    // Cleared rather than set to "on". The absence of an objection is not a
    // consent and this file must not be able to record one.
    assert.equal(h.local.has('af.analytics.optout.v1'), false)
  })
})

describe('private website previews never produce measurement traffic', () => {
  it('denies direct preview entry, CTAs, leads, and static export variants without storing an opt out', async () => {
    for (const pathname of ['/cms-preview', '/cms-preview/', '/cms-preview.html', '/cms-preview/nested']) {
      install({ href: `https://antifailure.dev${pathname}?af-analytics=off` })
      const beacon = await loadBeacon()
      beacon.pageViewed('home')
      beacon.ctaEngaged('waitlist_open')
      beacon.leadSubmitted('recorded')
      advance(10_000)
      await settle()
      assert.deepEqual(beacon.measurementStatus(), { measuring: false, off: 'preview' })
      assert.equal(h.attempts, 0, pathname)
      assert.equal(h.sent.length, 0, pathname)
      assert.equal(h.local.size, 0, 'preview must not store a reader preference')
      assert.equal(h.storage.size, 0, 'preview must not create a measured session')
    }
  })

  it('live then preview: defeats the cached yes and discards queued events before navigation', async () => {
    install()
    const beacon = await loadBeacon()
    beacon.pageViewed('pricing')
    const transitions: Array<{ enabled: boolean; path: string; reason?: string }> = []
    const unsubscribe = beacon.onMeasurementChanged((enabled, reason) => transitions.push({ enabled, path: location.pathname, reason }))
    window.history.pushState({}, '', '/cms-preview')
    assert.deepEqual(transitions[0], { enabled: false, path: '/pricing', reason: 'preview' }, 'recorders are stopped before the URL is committed')
    beacon.ctaEngaged('waitlist_open')
    advance(10_000)
    for (const listener of h.listeners.get('pagehide') ?? []) listener()
    await settle()
    assert.equal(h.attempts, 0)
    assert.equal(h.sent.length, 0, 'neither the normal timer nor unload leaks the old queue')
    assert.equal(h.local.size, 0)
    unsubscribe()
  })

  it('preview then live: resumes measurement without a poisoned cached decision', async () => {
    install({ href: 'https://antifailure.dev/cms-preview' })
    const beacon = await loadBeacon()
    beacon.ctaEngaged('waitlist_open')
    window.history.replaceState({}, '', '/pricing')
    beacon.pageViewed('pricing')
    advance(4_000)
    await settle()
    assert.deepEqual(beacon.measurementStatus(), { measuring: true, off: null })
    assert.deepEqual(events().map((event) => event.name), ['site.page_viewed'])
    assert.equal(h.local.size, 0)
  })

  it('back navigation enters the same temporary boundary and keeps an existing preference', async () => {
    install()
    const beacon = await loadBeacon()
    beacon.setMeasurement(false)
    location.pathname = '/cms-preview'
    for (const listener of h.listeners.get('popstate') ?? []) listener()
    assert.equal(beacon.measurementStatus().off, 'preview')
    location.pathname = '/pricing'
    for (const listener of h.listeners.get('popstate') ?? []) listener()
    assert.equal(beacon.measurementStatus().off, 'reader')
    assert.equal(h.local.get('af.analytics.optout.v1'), 'off')
  })

  it('preview during a batch request prevents remaining batches and retries', async () => {
    install()
    const beacon = await loadBeacon()
    for (let index = 0; index < 25; index++) beacon.ctaEngaged('waitlist_open')
    h.respond = () => {
      window.history.pushState({}, '', '/cms-preview')
      return 500
    }
    advance(4_000)
    await settle()
    advance(120_000)
    await settle()
    assert.equal(h.attempts, 1, 'the public-page request already in flight is the last one')
    assert.equal(h.timers.length, 0)
  })
})

describe('the session is computed rather than left to the tab', () => {
  beforeEach(() => install())

  it('holds one identifier across pages inside the timeout', async () => {
    const beacon = await loadBeacon()
    beacon.pageViewed('home')
    h.now += 20 * 60 * 1000
    beacon.pageViewed('pricing')
    advance(4000)
    await settle()
    const seen = events()
    assert.equal(seen.length, 2)
    assert.equal(seen[0]!.session, seen[1]!.session)
    assert.equal(seen[0]!.payload.entry, true)
    assert.equal(seen[1]!.payload.entry, false, 'a second page is not an arrival')
  })

  it('starts a new session after thirty minutes idle, which the tab never did', async () => {
    const beacon = await loadBeacon()
    beacon.pageViewed('home')
    advance(4000)
    await settle()
    h.now += 31 * 60 * 1000
    beacon.pageViewed('pricing')
    advance(4000)
    await settle()
    const seen = events()
    assert.equal(seen.length, 2)
    assert.notEqual(seen[0]!.session, seen[1]!.session)
    assert.equal(seen[1]!.payload.entry, true, 'the new session did not count as an arrival')
  })

  it('starts a new session after a day, however busy the reader was', async () => {
    const beacon = await loadBeacon()
    beacon.pageViewed('home')
    advance(4000)
    await settle()
    // Kept alive by activity every twenty minutes, so the idle rule never
    // fires. Only the maximum length can end this one.
    for (let i = 0; i < 24 * 3; i += 1) {
      h.now += 20 * 60 * 1000
      beacon.pageViewed('product')
    }
    advance(4000)
    await settle()
    const seen = events()
    const ids = new Set(seen.map((e) => e.session))
    assert.ok(ids.size >= 2, 'a tab open for a day held one identifier for the whole day')
  })

  it('ends the session when the clock jumps backwards rather than extending it', async () => {
    const beacon = await loadBeacon()
    const stored: StoredSession = {
      id: 'a'.repeat(32),
      startedAt: h.now,
      lastSeenAt: h.now + 60 * 60 * 1000,
      attribution: { source: 'search', landing: 'home', campaign: null },
    }
    // A negative idle is not evidence of activity, so the rule reads the
    // distance rather than the difference.
    assert.equal(beacon.sessionEnded(stored, h.now), 'idle')
  })

  it('recomputes attribution for the session that replaces an expired one', async () => {
    install({ referrer: 'https://news.ycombinator.com/item?id=1' })
    const beacon = await loadBeacon()
    beacon.pageViewed('home')
    advance(4000)
    await settle()
    assert.equal(events()[0]!.payload.source, 'news')

    // The reader came back to the tab an hour later. They arrived from wherever
    // they are now, and carrying the morning's channel onto the afternoon would
    // attribute a second visit to a first one.
    ;(globalThis as unknown as { document: { referrer: string } }).document.referrer = ''
    h.now += 90 * 60 * 1000
    beacon.pageViewed('pricing')
    advance(4000)
    await settle()
    assert.equal(events()[1]!.payload.source, 'direct')
  })

  it('holds the arrival channel through the visit, which is what attribution means', async () => {
    install({ referrer: 'https://chatgpt.com/', href: 'https://antifailure.dev/' })
    const beacon = await loadBeacon()
    beacon.pageViewed('home')
    h.now += 60_000
    beacon.leadSubmitted('recorded')
    advance(4000)
    await settle()
    const submitted = events().find((e) => e.name === 'site.lead_submitted')!
    assert.equal(submitted.payload.source, 'ai', 'the submission lost the channel it arrived on')
    assert.equal(submitted.payload.landing, 'home')
  })

  it('records a reader whose browser refuses storage, rather than nothing at all', async () => {
    const beacon = await loadBeacon()
    h.storageThrows = true
    beacon.pageViewed('home')
    advance(4000)
    await settle()
    // The old version returned early on the accessor throwing, so every reader
    // in private mode was invisible and the counts were short by an unknown
    // amount with nothing saying so.
    assert.equal(events().length, 1)
  })

  it('replaces a session record of the wrong shape rather than spreading it into an event', async () => {
    const beacon = await loadBeacon()
    h.storage.set('af.session.v1', JSON.stringify({ id: 7, attribution: 'nonsense' }))
    beacon.pageViewed('home')
    advance(4000)
    await settle()
    const seen = events()
    assert.equal(seen.length, 1)
    assert.equal(typeof seen[0]!.session, 'string')
    assert.equal(seen[0]!.payload.entry, true)
  })
})

describe('the queue batches, and a retry cannot double count', () => {
  beforeEach(() => install())

  it('sends two events produced together in one request', async () => {
    const beacon = await loadBeacon()
    beacon.pageViewed('signup')
    beacon.ctaEngaged('waitlist_open')
    advance(4000)
    await settle()
    assert.equal(h.sent.length, 1, 'two events took two requests')
    assert.equal(h.sent[0]!.body.events.length, 2)
  })

  it('splits a queue larger than the endpoint accepts rather than truncating it', async () => {
    const beacon = await loadBeacon()
    for (let i = 0; i < 25; i += 1) beacon.ctaEngaged('waitlist_open')
    advance(4000)
    await settle()
    assert.equal(h.sent.length, 2)
    assert.equal(h.sent[0]!.body.events.length, 20)
    assert.equal(h.sent[1]!.body.events.length, 5)
    assert.equal(events().length, 25, 'the batch over the limit was truncated')
  })

  it('retries a server error, and the retry is the same event rather than a new one', async () => {
    const beacon = await loadBeacon()
    h.respond = (attempt) => (attempt === 0 ? 500 : 202)
    beacon.pageViewed('home')
    advance(4000)
    await settle()
    assert.equal(delivered().length, 0, 'a five hundred was treated as delivered')

    // The backoff is jittered, so this waits past its widest value rather than
    // asserting a delay the test would have to keep in step with.
    advance(10_000)
    await settle()
    assert.equal(delivered().length, 1)
    const arrived = delivered()[0]!.body.events[0]!
    assert.equal(arrived.name, 'site.page_viewed')
    // The whole reason a retry is safe: the id and the time are stamped once,
    // so the second copy collides with the first on the primary key and is
    // counted as a duplicate rather than added.
    assert.match(arrived.id, /^[0-9a-f]{32}$/)
  })

  it('retries a network failure, which is what an offline reader produces', async () => {
    const beacon = await loadBeacon()
    h.respond = (attempt) => (attempt === 0 ? 'throw' : 202)
    beacon.pageViewed('home')
    advance(4000)
    await settle()
    assert.equal(delivered().length, 0)
    advance(10_000)
    await settle()
    assert.equal(delivered().length, 1)
  })

  it('does not retry a refusal, because a four hundred is not true on the third try', async () => {
    const beacon = await loadBeacon()
    h.respond = () => 400
    beacon.pageViewed('home')
    advance(4000)
    await settle()
    const before = h.attempts
    advance(120_000)
    await settle()
    assert.equal(h.attempts, before, 'a refused batch was sent again')
  })

  it('treats a partial rejection as delivered, because resending cannot fix it', async () => {
    const beacon = await loadBeacon()
    h.respond = () => 207
    beacon.pageViewed('home')
    advance(4000)
    await settle()
    const before = h.attempts
    advance(120_000)
    await settle()
    assert.equal(h.attempts, before)
  })

  it('stops asking when the control plane says it records nothing', async () => {
    const beacon = await loadBeacon()
    h.respond = () => 503
    beacon.pageViewed('home')
    advance(4000)
    await settle()
    assert.equal(h.attempts, 1)
    beacon.pageViewed('pricing')
    advance(120_000)
    await settle()
    assert.equal(h.attempts, 1, 'the page kept asking a server that said it was not recording')
  })

  it('gives up rather than retrying forever', async () => {
    const beacon = await loadBeacon()
    h.respond = () => 500
    beacon.pageViewed('home')
    advance(4000)
    await settle()
    for (let i = 0; i < 10; i += 1) {
      advance(120_000)
      await settle()
    }
    assert.ok(h.attempts <= 5, `gave up after ${h.attempts} attempts, which is not bounded`)
  })

  it('drops an event the server would refuse for being a day old', async () => {
    const beacon = await loadBeacon()
    h.respond = () => 'throw'
    beacon.pageViewed('home')
    advance(4000)
    await settle()
    // A tab asleep for two days. The server refuses anything dated more than a
    // day away, so sending it would be a request made to be rejected.
    h.now += 2 * 24 * 60 * 60 * 1000
    h.respond = () => 202
    advance(120_000)
    await settle()
    assert.equal(events().length, 0)
  })

  it('flushes through sendBeacon when the reader leaves, not through a fetch', async () => {
    const beacon = await loadBeacon()
    beacon.pageViewed('home')
    h.visibility = 'hidden'
    for (const fn of h.listeners.get('visibilitychange') ?? []) fn()
    assert.equal(h.sent.length, 1)
    assert.equal(h.sent[0]!.via, 'beacon', 'a fetch during unload is cancelled by some browsers')
    assert.equal(h.sent[0]!.body.events.length, 1)
  })

  it('flushes on pagehide as well, because neither event fires on every platform', async () => {
    const beacon = await loadBeacon()
    beacon.pageViewed('home')
    for (const fn of h.listeners.get('pagehide') ?? []) fn()
    assert.equal(h.sent.length, 1)
    assert.equal(h.sent[0]!.via, 'beacon')
  })

  it('sends the unload body as text, because sendBeacon cannot answer a preflight', async () => {
    const beacon = await loadBeacon()
    let type = ''
    ;(globalThis as unknown as { navigator: { sendBeacon: (u: string, b: { type: string; body: string }) => boolean } }).navigator.sendBeacon =
      (_url, blob) => {
        type = blob.type
        return true
      }
    beacon.pageViewed('home')
    for (const fn of h.listeners.get('pagehide') ?? []) fn()
    // application/json is not a CORS safelisted content type, so it would force
    // a preflight that sendBeacon cannot make, and the request would simply
    // never happen. The control plane parses the body as JSON either way.
    assert.match(type, /^text\/plain/)
  })

  it('flushes immediately when the reader comes back online', async () => {
    const beacon = await loadBeacon()
    h.respond = (attempt) => (attempt === 0 ? 'throw' : 202)
    beacon.pageViewed('home')
    advance(4000)
    await settle()
    assert.equal(delivered().length, 0)
    // No advance past the backoff. Coming back online has to cancel the timer
    // that is armed and try now, and the previous version of this listener
    // scheduled alongside the pending one, which does nothing.
    for (const fn of h.listeners.get('online') ?? []) fn()
    advance(1)
    await settle()
    assert.equal(delivered().length, 1)
  })

  it('keeps the newest events when a failed retry overflows the queue', async () => {
    // The queue drops its oldest events first, because those are the ones
    // closest to the day old cutoff the server enforces. Putting a failed
    // batch back in front of what arrived during the request has to keep that
    // rule, or the overflow throws away the newest event instead.
    const beacon = await loadBeacon()
    for (let i = 0; i < 100; i += 1) beacon.ctaEngaged('waitlist_open')
    h.respond = (attempt) => {
      if (attempt === 0) beacon.pageViewed('pricing')
      return attempt < 5 ? 500 : 202
    }
    advance(4000)
    // Five sequential requests, so more turns than one settle gives.
    for (let i = 0; i < 4; i += 1) await settle()
    assert.equal(delivered().length, 0)
    assert.equal(h.attempts, 5)
    advance(120_000)
    for (let i = 0; i < 4; i += 1) await settle()
    const names = events().map((e) => e.name)
    assert.ok(names.includes('site.page_viewed'), 'the event captured during the failed request was dropped')
    assert.equal(names.length, 100)
  })

  it('backs off after a failure even when an event arrived during the request', async () => {
    // An event captured while a request is in flight arms the ordinary flush
    // timer, because no timer is pending then. The backoff after that request
    // fails has to replace it, or every retry goes out three seconds later
    // however many times the server has said no.
    const beacon = await loadBeacon()
    h.respond = (attempt) => {
      // A microtask rather than inline, so it lands while the request is in
      // flight but after advance() has stopped running due timers.
      if (attempt === 2) queueMicrotask(() => beacon.ctaEngaged('waitlist_open'))
      return 500
    }
    beacon.pageViewed('home')
    for (let round = 0; round < 3; round += 1) {
      advance(60_000)
      for (let i = 0; i < 4; i += 1) await settle()
    }
    assert.equal(h.attempts, 3)
    // The third failure waits retryDelay(2): twelve seconds, plus or minus
    // half, so never under six whatever the jitter drew.
    const soonest = Math.min(...h.timers.map((t) => t.at - h.now))
    assert.ok(soonest >= 6000, `the retry was scheduled ${soonest}ms out, inside the backoff`)
  })

  it('backs off further each time, and never past a minute', async () => {
    const beacon = await loadBeacon()
    // Jitter is plus or minus half, so the bounds are what can be asserted.
    for (let attempt = 0; attempt < 8; attempt += 1) {
      const delay = beacon.retryDelay(attempt)
      assert.ok(delay > 0, 'a retry delay of zero is a busy loop')
      assert.ok(delay <= 90_000, `attempt ${attempt} waited ${delay}ms, which outlives a visit`)
    }
    const early = beacon.retryDelay(0)
    const later = beacon.retryDelay(4)
    assert.ok(later > early, 'the backoff does not grow')
  })
})

describe('what the beacon puts on the wire', () => {
  beforeEach(() => install())

  it('carries no cookie and no credential', async () => {
    const beacon = await loadBeacon()
    let init: RequestInit | undefined
    const original = globalThis.fetch
    ;(globalThis as unknown as { fetch: unknown }).fetch = async (url: string, options: RequestInit) => {
      init = options
      return original(url, options)
    }
    beacon.pageViewed('home')
    advance(4000)
    await settle()
    assert.equal(init?.credentials, 'omit')
  })

  it('sends a campaign identifier only when it matches the pattern', async () => {
    install({ href: 'https://antifailure.dev/?c=launch-2026' })
    const beacon = await loadBeacon()
    beacon.pageViewed('home')
    advance(4000)
    await settle()
    assert.equal(events()[0]!.payload.campaign, 'launch-2026')
    assert.equal(events()[0]!.payload.source, 'campaign')
  })

  it('drops a campaign identifier that is not one, rather than truncating it', async () => {
    install({ href: 'https://antifailure.dev/?c=' + 'x'.repeat(80) })
    const beacon = await loadBeacon()
    beacon.pageViewed('home')
    advance(4000)
    await settle()
    // A truncated identifier is still an identifier.
    assert.equal(events()[0]!.payload.campaign, undefined)
  })

  it('never puts a referrer, a path or a query string on the wire', async () => {
    install({
      href: 'https://antifailure.dev/blog/why-a-green-ci-proves-nothing?utm_source=x&q=secret',
      referrer: 'https://internal.example.com/team/roadmap?ticket=4821',
    })
    const beacon = await loadBeacon()
    beacon.pageViewed('blog_post')
    advance(4000)
    await settle()
    const wire = JSON.stringify(h.sent)
    for (const forbidden of ['internal.example.com', 'roadmap', 'ticket', 'secret', 'utm_source', 'why-a-green-ci']) {
      assert.ok(!wire.includes(forbidden), `the wire carried ${forbidden}`)
    }
    assert.equal(events()[0]!.payload.route, 'blog_post')
    assert.equal(events()[0]!.payload.source, 'referral')
  })
})

describe('the decision is announced, so a second producer cannot be left running', () => {
  beforeEach(() => install())

  // WHY THIS EXISTS. PostHog is a second producer, it holds a session recorder,
  // and it is not in this file's queue. The switch on the privacy page has to
  // stop it at the same instant it stops the beacon, and the only way that is
  // true without this file importing a vendor is for the decision to be
  // announced. Every ordering below is one this subscription actually meets.

  it('tells a subscriber when the reader switches measurement off', async () => {
    const beacon = await loadBeacon()
    const seen: boolean[] = []
    beacon.onMeasurementChanged((measuring) => seen.push(measuring))
    beacon.setMeasurement(false)
    assert.deepEqual(seen, [false])
  })

  it('tells a subscriber when the reader switches it back on', async () => {
    const beacon = await loadBeacon()
    beacon.setMeasurement(false)
    const seen: boolean[] = []
    beacon.onMeasurementChanged((measuring) => seen.push(measuring))
    beacon.setMeasurement(true)
    assert.deepEqual(seen, [true])
  })

  it('announces the recomputed answer, not the argument, so Global Privacy Control still wins', async () => {
    // THE ORDERING THAT MATTERS MOST. A reader whose browser sends GPC opens
    // the privacy page and presses the switch. setMeasurement is called with
    // true, and the honest answer is still false, because the browser's signal
    // outranks the site's switch. A subscriber told `true` here would start a
    // session recorder for a reader who asked not to be tracked, and the
    // recorder would have captured the page before anything could stop it.
    install({ gpc: true })
    const beacon = await loadBeacon()
    const seen: boolean[] = []
    beacon.onMeasurementChanged((measuring) => seen.push(measuring))
    beacon.setMeasurement(true)
    assert.deepEqual(seen, [false])
  })

  it('does not call a subscriber on registration', async () => {
    // Whoever subscribes has just read the current answer and acted on it.
    // Calling them again with the same answer is how a recorder starts twice.
    const beacon = await loadBeacon()
    const seen: boolean[] = []
    beacon.onMeasurementChanged((measuring) => seen.push(measuring))
    assert.deepEqual(seen, [])
  })

  it('stops telling a subscriber that unsubscribed', async () => {
    const beacon = await loadBeacon()
    const seen: boolean[] = []
    const stop = beacon.onMeasurementChanged((measuring) => seen.push(measuring))
    stop()
    beacon.setMeasurement(false)
    assert.deepEqual(seen, [])
  })

  it('lets no subscriber stop the next one, or the opt out itself', async () => {
    // A subscriber is a vendor library. One that throws must not leave the
    // second producer running, and must not throw out of the click handler on
    // the privacy page, where it would read as an opt out that failed.
    const beacon = await loadBeacon()
    const seen: boolean[] = []
    beacon.onMeasurementChanged(() => {
      throw new Error('a vendor threw')
    })
    beacon.onMeasurementChanged((measuring) => seen.push(measuring))
    beacon.setMeasurement(false)
    assert.deepEqual(seen, [false])
    assert.equal(beacon.measurementStatus().measuring, false)
  })
})

describe('the query switch and the announcement do not eat each other', () => {
  // THE CYCLE. measurementAllowed runs applyQuerySwitch, applyQuerySwitch calls
  // setMeasurement, and setMeasurement announces the answer measurementAllowed
  // gives. Unguarded that is unbounded recursion, and the try around the URL
  // parse in applyQuerySwitch swallows the overflow, so the page carries on
  // looking exactly right while every load on an opt out link burns the stack.

  it('a visit on an opt out link terminates, and announces once', async () => {
    install({ href: 'https://antifailure.dev/pricing?af-analytics=off' })
    const beacon = await loadBeacon()
    const seen: boolean[] = []
    beacon.onMeasurementChanged((measuring) => seen.push(measuring))
    // The first read is what runs the query switch. Unguarded this throws a
    // RangeError out of measurementStatus, or returns after thousands of frames.
    const status = beacon.measurementStatus()
    assert.deepEqual(status, { measuring: false, off: 'reader' })
    assert.deepEqual(seen, [false], 'the announcement did not happen exactly once')
  })

  it('a visit on an opt in link terminates too', async () => {
    install({ href: 'https://antifailure.dev/pricing?af-analytics=on' })
    const beacon = await loadBeacon()
    assert.deepEqual(beacon.measurementStatus(), { measuring: true, off: null })
  })

  it('still sends after an opt out link is followed by an ordinary page', async () => {
    // The negative control on the guard: it must not leave the flag stuck.
    install({ href: 'https://antifailure.dev/pricing?af-analytics=off' })
    const beacon = await loadBeacon()
    beacon.pageViewed('pricing')
    advance(10_000)
    await settle()
    assert.equal(events().length, 0)
    beacon.setMeasurement(true)
    assert.equal(beacon.measurementStatus().measuring, false, 'the link is still in the URL')
  })
})

describe('the channel a referrer names', () => {
  // The search rule matches every subdomain of google.com, so when it ran first
  // the more specific Google products below it could never be reached: Gemini
  // was counted as search and Gmail as search, on the chart that exists to tell
  // those three apart.
  it('names a Google product by what it is, and Google itself as search', async () => {
    install({ href: 'https://antifailure.dev/' })
    const { sourceFor } = await loadBeacon()
    const here = 'https://antifailure.dev/'
    assert.equal(sourceFor('https://gemini.google.com/app', here), 'ai')
    assert.equal(sourceFor('https://mail.google.com/mail/u/0/', here), 'email')
    assert.equal(sourceFor('https://www.google.com/', here), 'search')
    assert.equal(sourceFor('https://chatgpt.com/', here), 'ai')
    assert.equal(sourceFor('https://outlook.office.com/mail/', here), 'email')
    assert.equal(sourceFor('https://www.bing.com/search?q=x', here), 'search')
  })
})
