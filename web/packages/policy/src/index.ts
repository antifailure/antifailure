// The egress policy, in TypeScript, deciding exactly what the engine decides.
//
// There is a Go implementation of this in engine/internal/policy and it is the
// one that decides real traffic. This one exists because the control plane
// renders a policy page and answers "what would happen to this request", and
// doing that by calling the engine would mean the control plane could not
// answer without an environment running.
//
// Two implementations of one decision drift. The one that drifts is this one,
// because nothing here is on the path of a real request, and a policy page
// that confidently shows allow for something the sidecar blocks is worse than
// no page: somebody reads it and believes it.
//
// So the Go implementation emits its answers to schemas/policy-vectors.json
// and the test beside this file requires this code to reproduce every one of
// them, including the exact wording of the reason. A change to either side
// that alters a decision fails a test in both languages.
//
// The rules, restated because they are the reason the file is shaped this way:
// specificity decides rather than order, and the default is block.

export type Mode =
  | 'block'
  | 'allow'
  | 'capture'
  | 'mock'
  | 'emulate'
  | 'sandbox'
  | 'synth'

export const ALL_MODES: readonly Mode[] = [
  'block', 'allow', 'capture', 'mock', 'emulate', 'sandbox', 'synth',
]

export interface EgressRule {
  host: string
  mode: Mode
  paths?: string[]
  methods?: string[]
  rate_limit?: string
  credential?: string
  fixtures?: string
  webhook_path?: string
  note?: string
  /** The registered emulator that answers this host, for an emulate rule.
   *  A name and never an address: the sidecar looks the address up in the
   *  routes the engine wrote for it, so a rule cannot name a place to send
   *  traffic to. */
  emulator?: string
}

export interface Egress {
  default?: Mode
  allow_ipv6?: boolean
  rules?: EgressRule[]
}

export interface Request {
  host: string
  /** Zero or absent means the scheme's default. */
  port?: number
  method?: string
  path?: string
  tls?: boolean
}

export interface Decision {
  mode: Mode
  /** The host pattern of the rule that decided, or empty when the default did. */
  ruleHost: string
  rateLimit: string
  credential: string
  fixtures: string
  webhookPath: string
  /** The emulator that answers this request, for an emulate rule. */
  emulator: string
  matched: boolean
  /** Whether the request reaches the real destination. Only allow and sandbox
   *  do: capture and mock answer inside the environment, synth invents, and
   *  emulate is answered by a container on a network with no route out. */
  allowed: boolean
  reason: string
}

export interface Match {
  rule: EgressRule
  /** Position in the manifest, which breaks ties between equal specificity. */
  index: number
  specificity: number
  why: string
}

type HostMatch = 'any' | 'exactly' | 'address' | 'suffixed' | 'labelled'

interface Why {
  host: HostMatch
  suffix?: string
  path?: string
  method?: boolean
}

interface Compiled {
  rule: EgressRule
  index: number
  hostExact: string
  hostSuffix: string
  /** Set for a pattern carrying a star that is not the sole leading one,
   *  split into labels, where "*" stands for exactly one label. hostAnyPrefix
   *  records that the pattern also began with "*.", which covers one or more
   *  labels rather than one. hostPattern is the whole normalized pattern,
   *  which is what the decision quotes back. */
  hostLabels: string[] | null
  hostAnyPrefix: boolean
  hostPattern: string
  matchAll: boolean
  ip: string | null
  port: number
  paths: string[]
  written?: Map<string, string>
  /** The other readings of a rule's own unusual path. */
  respelled: { reading: string; rule: string }[]
  /** The same paths in lower case, for a request that only letter case keeps
   *  from this rule. odd marks a reading of an unusual path. */
  lowered: { reading: string; rule: string; odd: boolean }[]
  methods: Set<string> | null
  specificity: number
  /** Later rules that can win on a shorter path, including ties on manifest order. */
  rivals: Compiled[]
}

export class PolicyError extends Error {}

/** The one sentence a misplaced star gets, word for word as the engine says
 *  it, so that a manifest refused by one is refused the same way by the other. */
const STAR_PLACEMENT = 'a star stands for one whole label, as *.example.com or email.*.example.com'

/** Refuses a pattern made only of stars, which matches every host while
 *  reading as though it named one. */
const STARS_ONLY = 'a pattern of stars alone matches every host. Only * may do that, and only in block mode'

/** Renders a request the way a decision log line does. */
export function requestString(req: Request): string {
  const scheme = req.tls ? 'https' : 'http'
  const port = req.port ?? 0
  let host = req.host
  const isDefaultPort = (req.tls && port === 443) || (!req.tls && port === 80)
  if (port !== 0 && !isDefaultPort) {
    host = host.includes(':') ? `[${host}]:${port}` : `${host}:${port}`
  }
  return `${req.method || 'GET'} ${scheme}://${host}${req.path ?? ''}`
}

/**
 * Parses an address the way Go's net.ParseIP does, and returns a canonical
 * form so that two spellings of one address compare equal.
 *
 * Only what a manifest can hold: dotted-quad IPv4 and colon-separated IPv6.
 * A hostname that happens to be all digits is not an address, and treating it
 * as one would silently widen a rule.
 */
export function parseIP(value: string): string | null {
  if (value.includes(':')) return parseIPv6(value)
  return parseIPv4(value)
}

function parseIPv4(value: string): string | null {
  const parts = value.split('.')
  if (parts.length !== 4) return null
  const octets: number[] = []
  for (const part of parts) {
    // Leading zeros are rejected rather than reinterpreted. Some parsers read
    // 0177.0.0.1 as octal and some as decimal, and a rule that means different
    // things to different readers is a rule nobody can review.
    if (!/^(0|[1-9][0-9]{0,2})$/.test(part)) return null
    const n = Number(part)
    if (n > 255) return null
    octets.push(n)
  }
  return octets.join('.')
}

function parseIPv6(value: string): string | null {
  const halves = value.split('::')
  if (halves.length > 2) return null
  const expand = (s: string): string[] => (s === '' ? [] : s.split(':'))
  const head = expand(halves[0] ?? '')
  const tail = halves.length === 2 ? expand(halves[1] ?? '') : []
  const groups: string[] = []
  if (halves.length === 2) {
    const fill = 8 - head.length - tail.length
    if (fill < 1) return null
    groups.push(...head, ...Array(fill).fill('0'), ...tail)
  } else {
    groups.push(...head)
  }
  if (groups.length !== 8) return null
  const out: string[] = []
  for (const g of groups) {
    if (!/^[0-9a-fA-F]{1,4}$/.test(g)) return null
    out.push(parseInt(g, 16).toString(16))
  }
  return out.join(':')
}

/** A rule's host with any user information replaced, for an error. */
function hostForMessage(host: string): string {
  const at = host.lastIndexOf('@')
  return at >= 0 ? `***${host.slice(at)}` : host
}

/** Splits a trailing :port the way Go's net.SplitHostPort does. */
function splitHostPort(value: string): { host: string; port: number } | null {
  const colon = value.lastIndexOf(':')
  if (colon < 0) return null
  // A bare IPv6 address has several colons and no port. Bracketed form is the
  // only way to write one with a port.
  if (value.indexOf(':') !== colon && !value.startsWith('[')) return null
  const host = value.startsWith('[') && value[colon - 1] === ']'
    ? value.slice(1, colon - 1)
    : value.slice(0, colon)
  const portText = value.slice(colon + 1)
  if (!/^[0-9]+$/.test(portText)) return null
  return { host, port: Number(portText) }
}

function compileRule(rule: EgressRule, index: number): Compiled {
  const c: Compiled = {
    rule, index, hostExact: '', hostSuffix: '',
    hostLabels: null, hostAnyPrefix: false, hostPattern: '',
    matchAll: false,
    ip: null, port: 0, paths: [], respelled: [], lowered: [], methods: null, specificity: 0, rivals: [],
  }

  let host = rule.host.trim().toLowerCase()
  if (host === '') throw new PolicyError(`policy: rule ${index}: the host is empty`)

  // A rule names a host, never a login. Refused before the port is split, as
  // the engine does, and without quoting the host, which would print the
  // password in front of it.
  if (host.includes('@')) {
    throw new PolicyError(
      `policy: rule ${index} for ${hostForMessage(rule.host)}: the host carries user information, and a rule names a host rather than a login`,
    )
  }

  const split = splitHostPort(host)
  // splitHostPort answers null for a port that is not digits, and the whole
  // string then fell through as an exact host: api.stripe.com:anything was
  // accepted here and refused by the engine. One colon outside brackets is a
  // port, so a port that is not a number is refused the way the engine
  // refuses it.
  if (!split && !host.startsWith('[') && host.split(':').length === 2) {
    throw new PolicyError(`policy: rule ${index} for ${rule.host}: the port is not valid`)
  }
  if (split) {
    if (split.port <= 0 || split.port > 65535) {
      throw new PolicyError(`policy: rule ${index} for ${rule.host}: the port is not valid`)
    }
    host = split.host
    c.port = split.port
  }

  // Checked before the trailing dot is trimmed. Otherwise "*." becomes "*" and
  // a typo silently widens a rule to every host, which is the worst way for a
  // security control to fail.
  if (host === '*.') {
    throw new PolicyError(`policy: rule ${index} for ${rule.host}: a wildcard needs a domain after it`)
  }
  host = host.replace(/\.$/, '')

  if (host === '*') {
    c.matchAll = true
  } else if (host.startsWith('*.') && !host.slice(2).includes('*')) {
    c.hostSuffix = host.slice(1) // keeps the leading dot
  } else if (host.includes('*')) {
    // A star is a whole label and never part of one, and it never covers a
    // dot: matching splits the host on dots once and compares label to label,
    // so there is no backtracking and no pattern whose cost depends on the
    // input. web-*.example.com is refused rather than read as a prefix match
    // nobody wrote. A LEADING star keeps the meaning it has always had, which
    // is one or more labels rather than exactly one.
    c.hostPattern = host
    let rest = host
    if (rest.startsWith('*.')) {
      c.hostAnyPrefix = true
      rest = rest.slice(2)
    }
    const labels = rest === '' ? [] : rest.split('.')
    if (labels.length === 0 || labels.some((l) => l === '' || (l !== '*' && l.includes('*')))) {
      throw new PolicyError(`policy: rule ${index} for ${rule.host}: ${STAR_PLACEMENT}`)
    }
    // A pattern of nothing but stars names no host at all. *.* reads as a
    // narrowing of *.example.com and is in fact every host with two or more
    // labels, which would walk past the rule that only * may match everything.
    if (labels.every((l) => l === '*')) {
      throw new PolicyError(`policy: rule ${index} for ${rule.host}: ${STARS_ONLY}`)
    }
    c.hostLabels = labels
  } else {
    const ip = parseIP(host)
    if (ip !== null) c.ip = ip
    else c.hostExact = host
  }

  for (const p of rule.paths ?? []) {
    c.paths.push(p.startsWith('/') ? p : `/${p}`)
  }
  // Longest first, so the most specific path in a rule decides the match.
  c.paths.sort((a, b) => byteLength(b) - byteLength(a))
  const decoded: string[] = []
  for (const p of c.paths) {
    if (ordinaryPath(p)) continue
    // A rule may name its path encoded. The service decodes it, so an ordinary
    // request for the decoded path is the one the rule means.
    const bytes = pathBytes(p)
    if (decodePath(bytes) !== bytes) {
      const alias = new TextDecoder().decode(Uint8Array.from(decodePath(bytes), (b) => b.charCodeAt(0)))
      c.written ??= new Map()
      if (!c.written.has(alias)) c.written.set(alias, p)
      decoded.push(alias)
    }
    for (const reading of pathReadings(bytes).readings) c.respelled.push({ reading, rule: p })
  }
  c.paths.push(...decoded)
  // Again, because a decoded form is shorter than the path it stands for.
  c.paths.sort((a, b) => byteLength(b) - byteLength(a))
  c.lowered = [
    ...c.paths.map((p) => ({ reading: lowerASCII(pathBytes(p)), rule: p, odd: false })),
    ...c.respelled.map((p) => ({ reading: lowerASCII(p.reading), rule: p.rule, odd: true })),
  ]

  if ((rule.methods ?? []).length > 0) {
    c.methods = new Set((rule.methods ?? []).map((m) => m.trim().toUpperCase()))
  }

  c.specificity = specificityOf(c)
  return c
}

/** What one more byte of a path adds to a rule's rank. */
const PER_PATH_CHAR = 1 << 2

/** What a rule ranks at for a request that falls under one of its paths, which for a
 *  rule with several is less than its specificity. */
function rankAt(c: Compiled, path: string): number {
  if (c.paths.length === 0) return c.specificity
  return c.specificity - PER_PATH_CHAR * (byteLength(c.paths[0]!) - byteLength(path))
}

/** A decoded spelling carries the rank of the path as written. */
function matchRank(c: Compiled, path: string): number {
  return rankAt(c, c.written?.get(path) ?? path)
}

/**
 * Gives the highest rank a rule can reach.
 *
 * The weights are chosen so that no combination of weaker signals outranks a
 * stronger one: an exact host always beats a wildcard however many paths the
 * wildcard names. That is what makes the ranking explainable in one sentence.
 */
function specificityOf(c: Compiled): number {
  const EXACT_HOST = 1 << 20
  const IP_HOST = 1 << 20 // an address is as specific as an exact name
  const WILDCARD_HOST = 1 << 12
  const LABELLED_HOST = 1 << 16
  const HAS_METHOD = 1 << 10
  const HAS_PORT = 1 << 11

  let score = 0
  if (c.hostExact !== '') {
    // No length term. Two exact hosts can never both match one request, so
    // ranking them against each other decides nothing and only makes the
    // printed order look arbitrary.
    score += EXACT_HOST
  } else if (c.ip !== null) {
    score += IP_HOST
  } else if (c.hostSuffix !== '') {
    score += WILDCARD_HOST + c.hostSuffix.length
  } else if (c.hostLabels !== null && c.hostAnyPrefix) {
    // Still a suffix rule, so it is ranked as one and by the same measure:
    // the text after the leading star.
    score += WILDCARD_HOST + c.hostPattern.length - 1
  } else if (c.hostLabels !== null) {
    // A pattern with no leading star pins the label count as well as both
    // ends, so it says strictly more than any suffix.
    score += LABELLED_HOST + c.hostPattern.length
  }
  if (c.paths.length > 0) score += PER_PATH_CHAR * byteLength(c.paths[0]!)
  if (c.methods !== null) score += HAS_METHOD
  if (c.port !== 0) score += HAS_PORT
  return score
}

interface Normalized {
  host: string
  port: number
  method: string
  path: string
}

function normalize(req: Request): Normalized {
  // A trailing dot is the fully qualified form of a name and means the same
  // thing. Not normalizing it is a way to walk straight past a rule.
  const host = req.host.trim().toLowerCase().replace(/\.$/, '')
  const port = req.port && req.port !== 0 ? req.port : req.tls ? 443 : 80
  return {
    host,
    port,
    method: (req.method || 'GET').toUpperCase(),
    path: req.path && req.path !== '' ? req.path : '/',
  }
}

/**
 * Reports whether a request path is under a prefix.
 *
 * The boundary check is what stops /admin from matching /administrator, which
 * is the classic way a path rule turns out to cover far more than its author
 * meant.
 */
function pathMatches(path: string, prefix: string): boolean {
  if (prefix === '/') return true
  const trimmed = prefix.replace(/\/$/, '')
  return path === trimmed || path.startsWith(`${trimmed}/`)
}

/** Orders the modes by how much of a request leaves the environment. */
function reach(mode: Mode): number {
  switch (mode) {
    case 'allow': return 4
    case 'sandbox': return 3
    case 'synth': return 2
    case 'capture': case 'mock': case 'emulate': return 1
    default: return 0
  }
}

/** Lowers the letters every service agrees on. */
function lowerASCII(s: string): string {
  return s.replace(/[A-Z]+/g, (run) => run.toLowerCase())
}

/** Whether every server reads a path the same way. */
function ordinaryPath(path: string): boolean {
  return !/[%;\\?#]|\/\/|\/\.{1,2}(\/|$)/.test(path)
}

const MAX_PATH_DECODES = 3
const MAX_PATH_READINGS = 128

/** The ways a service might read a path, beginning with the one that only
 *  decodes it, and whether that is all of them. engine/internal/policy says why
 *  each step is here, and the shared vectors hold the two to the same answers. */
function pathReadings(sent: string): { readings: string[]; complete: boolean } {
  const out = new Set([decodePath(sent)])
  let level = rewritePaths([sent])
  for (let i = 0; i < MAX_PATH_DECODES; i += 1) {
    if (level.length >= MAX_PATH_READINGS) return { readings: [...out], complete: false }
    level = rewritePaths(level.map(decodePath))
    for (const p of level) out.add(p)
    if (out.size >= MAX_PATH_READINGS) return { readings: [...out], complete: false }
  }
  return { readings: [...out], complete: level.every((p) => decodePath(p) === p) }
}

function rewritePaths(paths: string[]): string[] {
  const out = new Set(paths)
  // A set hands out what is added while it is walked.
  for (const p of out) {
    if (out.size >= MAX_PATH_READINGS) break
    if (p.includes(';')) out.add(cutParameters(p))
    if (p.includes('\\')) out.add(p.replaceAll('\\', '/'))
    if (p.includes('//')) out.add(p.replace(/\/{2,}/g, '/'))
    if (/[?#]/.test(p)) out.add(p.split(/[?#]/)[0]!)
    // new URL(path, base) takes what follows two leading slashes for a host.
    if (p.startsWith('//')) out.add(p.replace(/^\/+[^/]*/, '') || '/')
    out.add(resolvePath(p))
  }
  return [...out]
}

/** The spelling a refusal suggests: everything unusual undone. */
function plainPath(path: string): string {
  let p = path
  for (let i = 0; i < MAX_PATH_DECODES; i += 1) p = decodePath(cutParameters(p))
  p = p.split(/[?#]/)[0]!
  return resolvePath(cutParameters(p.replaceAll('\\', '/')).replace(/\/{2,}/g, '/'))
}

/** Prints a path in a sentence, with only the characters a path has. */
function quotePath(bytes: string): string {
  let out = ''
  for (const c of bytes) {
    if (out.length >= 200) return `${out}...`
    out += /[a-zA-Z0-9/%\-._~!$&'()*+,;=:@]/.test(c)
      ? c
      : `%${c.charCodeAt(0).toString(16).toUpperCase().padStart(2, '0')}`
  }
  return out
}

function resolvePath(path: string): string {
  const kept: string[] = []
  for (const segment of path.replace(/^\//, '').split('/')) {
    if (segment === '.') continue
    if (segment === '..') kept.pop()
    else kept.push(segment)
  }
  return `/${kept.join('/')}`
}

function cutParameters(path: string): string {
  return path.split('/').map((s) => s.split(';')[0]!).join('/')
}

/** The bytes of a path, one character each. The engine compares bytes, and an
 *  escape may hold one that is no character by itself. */
function byteLength(path: string): number {
  return new TextEncoder().encode(path).length
}

function pathBytes(path: string): string {
  return Array.from(new TextEncoder().encode(path), (b) => String.fromCharCode(b)).join('')
}

/** Undoes one round of percent encoding, leaving what is not an escape. */
function decodePath(bytes: string): string {
  return bytes.replace(/%([0-9a-fA-F]{2})/g, (_, hex: string) => String.fromCharCode(parseInt(hex, 16)))
}

function whyString(w: Why): string {
  let out: string
  switch (w.host) {
    case 'any': out = 'it matches every host'; break
    case 'exactly': out = 'the host matches exactly'; break
    case 'address': out = 'the address matches'; break
    case 'suffixed': out = `the host ends in ${w.suffix}`; break
    case 'labelled': out = `one label fills each star in ${w.suffix}`; break
  }
  if (w.method) out += ' and the method is listed'
  if (w.path) out += ` and the path is under ${w.path}`
  return out
}

function matchRule(c: Compiled, n: Normalized, respelled: boolean, bytes = respelled): Why | { near: string } | null {
  if (c.port !== 0 && c.port !== n.port) return null

  const w: Why = { host: 'any' }
  if (c.matchAll) {
    w.host = 'any'
  } else if (c.hostExact !== '') {
    if (c.hostExact !== n.host) return null
    w.host = 'exactly'
  } else if (c.ip !== null) {
    // An address rule matches only an address. A name that resolves to the
    // address is a different request, and treating them alike is how a rule
    // ends up covering traffic nobody intended.
    const ip = parseIP(n.host)
    if (ip === null || ip !== c.ip) return null
    w.host = 'address'
  } else if (c.hostSuffix !== '') {
    if (!n.host.endsWith(c.hostSuffix)) return null
    // The wildcard must cover at least one label, so *.example.com does not
    // match example.com itself. An apex and its subdomains are frequently
    // operated differently.
    if (n.host.length <= c.hostSuffix.length) return null
    w.host = 'suffixed'
    w.suffix = c.hostSuffix
  } else if (c.hostLabels !== null) {
    if (!matchStarLabels(c.hostLabels, c.hostAnyPrefix, n.host)) return null
    w.host = 'labelled'
    w.suffix = c.hostPattern
  } else {
    return null
  }

  if (c.methods !== null) {
    if (!c.methods.has(n.method)) return null
    w.method = true
  }

  if (c.paths.length > 0) {
    const matched =
      c.paths.find((p) => pathMatches(n.path, bytes ? pathBytes(p) : p)) ??
      (respelled ? c.respelled.find((p) => pathMatches(n.path, p.reading))?.rule : undefined)
    if (matched === undefined) {
      const path = lowerASCII(bytes ? n.path : pathBytes(n.path))
      const near = c.lowered.find((p) => (respelled || !p.odd) && pathMatches(path, p.reading))
      return near ? { near: near.rule } : null
    }
    w.path = matched
  }
  return w
}

/** Whether a mode can be served without reading the request. Only block and
 *  allow can: one refuses everything to the host, the other forwards it. */
function inspectMode(m: Mode): boolean {
  return (
    m === 'capture' ||
    m === 'mock' ||
    m === 'emulate' ||
    m === 'sandbox' ||
    m === 'synth'
  )
}

export class PolicyEngine {
  private readonly rules: Compiled[]
  private readonly fallback: Mode
  private readonly allowIPv6: boolean

  /**
   * Compiles an egress section.
   *
   * A rule that cannot be compiled is refused rather than skipped. Skipping
   * would produce an engine that silently enforces less than the manifest
   * says, which for a security control looks exactly like working.
   */
  constructor(egress: Egress | null | undefined) {
    this.fallback = egress?.default || 'block'
    this.allowIPv6 = egress?.allow_ipv6 ?? false
    this.rules = (egress?.rules ?? []).map((r, i) => compileRule(r, i))
    // Sorted once so evaluation is a scan. Ties break on manifest order, so a
    // policy prints in the order it was written.
    this.rules.sort((a, b) =>
      a.specificity !== b.specificity ? b.specificity - a.specificity : a.index - b.index,
    )
    this.rules.forEach((c, i) => {
      if (c.paths.length < 2) return
      const lowest = rankAt(c, c.paths[c.paths.length - 1]!)
      for (let j = i + 1; j < this.rules.length; j++) {
        const later = this.rules[j]!
        if (later.specificity < lowest) break
        if (later.specificity > lowest || later.index < c.index) c.rivals.push(later)
      }
    })
  }

  evaluate(req: Request): Decision {
    const n = normalize(req)
    if (!this.unusual(n)) return this.decide(n, false).decision

    // Every reading of the path is decided. One rule for all of them decides;
    // more than one is a refusal, because nothing here can know which reading
    // the service takes.
    const sent = pathBytes(n.path)
    const { readings, complete } = pathReadings(sent)
    // The first reading only decodes and is decided as an ordinary path is, so a rule
    // for /bucket//key does not open /bucket/key, which nobody wrote.
    const decided = readings.map((path, i) => this.decide({ ...n, path }, i > 0, true))
    const first = decided[0]!
    const other = decided.find((d) => d.rule !== first.rule)
    if (decided.every((d) => d.decision.mode === 'block') || (!other && complete)) {
      const near = decided.find((d) => d.near)?.near
      return near ? nearDecision(near, sent) : first.decision
    }
    const why = other
      ? `can be read in more than one way, and the readings fall under different rules: ${first.name} and ${other.name}`
      : 'has more readings than can be checked'
    const ruleHost = first.decision.ruleHost || (other?.decision.ruleHost ?? '')
    return {
      mode: 'block', ruleHost,
      rateLimit: '', credential: '', fixtures: '', webhookPath: '', emulator: '',
      matched: ruleHost !== '', allowed: false,
      reason:
        `The path ${quotePath(sent)} ${why}. It is refused, because the service may read it another ` +
        `way than the rules do. Send it in its plain form, such as ${quotePath(plainPath(sent))}.`,
    }
  }

  /** Whether how the path is written can matter to the decision: only for a host and
   *  port that a rule with a path fits. */
  private unusual(n: Normalized): boolean {
    if (ordinaryPath(n.path)) return false
    return this.rules.some((c) => c.paths.length > 0 && matchRule({ ...c, paths: [], methods: null }, n, false) !== null)
  }

  private decide(n: Normalized, respelled: boolean, bytes = false): { decision: Decision; rule: Compiled | null; name: string; near?: Near } {
    // The highest ranked rule that only letter case keeps from the request, and the
    // strictest of several: the one a service that ignores letter case would be under.
    let near: Near | undefined
    const consider = (rule: Compiled, path: string) => {
      const rank = rankAt(rule, path)
      if (!near || rank > near.rank || (rank === near.rank && reach(rule.rule.mode) < reach(near.rule.rule.mode))) {
        near = { rule, path, rank }
      }
    }
    // A path at least as long as the near one names the request itself.
    const refuses = (mode: Mode, matched: string): Near | undefined =>
      near && byteLength(matched) < byteLength(near.path) && reach(near.rule.rule.mode) < reach(mode)
        ? near : undefined
    for (let c of this.rules) {
      let w = matchRule(c, n, respelled, bytes)
      if (w === null) continue
      if ('near' in w) {
        consider(c, w.near)
        continue
      }
      for (const later of c.rivals) {
        const l = matchRule(later, n, respelled, bytes)
        if (l === null) continue
        if ('near' in l) {
          consider(later, l.near)
          continue
        }
        const rank = matchRank(later, l.path ?? '')
        const best = matchRank(c, w.path ?? '')
        if (rank > best || (rank === best && later.index < c.index)) {
          c = later
          w = l
        }
      }
      const stricter = refuses(c.rule.mode, w.path ?? '')
      if (stricter) return refuseNear(stricter, c, n.path, bytes)
      const path = w.path ? ` with the path ${w.path}` : ''
      return { rule: c, name: `the rule for ${c.rule.host}${path} (${c.rule.mode})`, decision: {
        mode: c.rule.mode,
        ruleHost: c.rule.host,
        rateLimit: c.rule.rate_limit ?? '',
        credential: c.rule.credential ?? '',
        fixtures: c.rule.fixtures ?? '',
        webhookPath: c.rule.webhook_path ?? '',
        emulator: c.rule.emulator ?? '',
        matched: true,
        allowed: c.rule.mode === 'allow' || c.rule.mode === 'sandbox',
        reason: ruleReason(c.rule, w),
      } }
    }
    const stricter = refuses(this.fallback, '')
    if (stricter) return refuseNear(stricter, null, n.path, bytes)
    return { rule: null, name: `the default (${this.fallback})`, decision: {
      mode: this.fallback,
      ruleHost: '',
      rateLimit: '', credential: '', fixtures: '', webhookPath: '', emulator: '',
      matched: false,
      allowed: this.fallback === 'allow' || this.fallback === 'sandbox',
      reason: defaultReason(this.fallback, n.host),
    } }
  }

  /**
   * The decision together with every rule that matched, most specific first.
   *
   * A surprising decision is diagnosable when you can see the rules that lost,
   * and mysterious when you can only see the one that won.
   */
  explain(req: Request): { decision: Decision; chain: Match[] } {
    const n = normalize(req)
    const unusual = this.unusual(n)
    const paths = unusual ? pathReadings(pathBytes(n.path)).readings : [n.path]
    const chain: Match[] = []
    for (const c of this.rules) {
      for (const [i, path] of paths.entries()) {
        const w = matchRule(c, { ...n, path }, unusual && i > 0, unusual)
        if (w === null || 'near' in w) continue
        chain.push({ rule: c.rule, index: c.index, specificity: matchRank(c, w.path ?? ''), why: whyString(w) })
        break
      }
    }
    chain.sort((a, b) => b.specificity - a.specificity || a.index - b.index)
    return { decision: this.evaluate(req), chain }
  }

  /** Whether the environment may open IPv6 connections. Off by default: an
   *  IPv6 path that bypasses the proxy is the most common way an egress
   *  control is silently defeated. */
  allowsIPv6(): boolean {
    return this.allowIPv6
  }

  default(): Mode {
    return this.fallback
  }

  /** The compiled rules in evaluation order, which is what a policy view
   *  renders so a reader sees them in the order that decides. */
  compiledRules(): EgressRule[] {
    return this.rules.map((c) => c.rule)
  }

  hosts(): string[] {
    return [...new Set(this.rules.map((c) => c.rule.host))].sort()
  }

  /**
   * Whether decisions for a host need to see inside TLS.
   *
   * A host reached over HTTPS arrives as a tunnel, and a tunnel shows only the
   * name. That is enough when the answer is the same for every request to that
   * host and not enough otherwise. Getting it wrong in the safe direction
   * costs a tunnel that could have been inspected; the other way silently
   * applies a host rule where a path rule was written.
   */
  inspectsHost(host: string, port = 0): boolean {
    const h = host.trim().toLowerCase().replace(/\.$/, '')
    const p = port === 0 ? 443 : port
    if (inspectMode(this.fallback)) return true
    for (const c of this.rules) {
      if (!matchesHostOnly(c, h, p)) continue
      if (c.paths.length > 0 || c.methods !== null || inspectMode(c.rule.mode)) return true
    }
    return false
  }
}

interface Near { rule: Compiled; path: string; rank: number }

function refuseNear(near: Near, winner: Compiled | null, path: string, bytes: boolean) {
  return { rule: winner, name: `the rule for ${near.rule.rule.host} (block)`, near, decision: nearDecision(near, bytes ? path : pathBytes(path)) }
}

/** The refusal of a path that only letter case keeps from a stricter rule. */
function nearDecision(near: Near, sent: string): Decision {
  const { host, mode } = near.rule.rule
  return {
    mode: 'block', ruleHost: host,
    rateLimit: '', credential: '', fixtures: '', webhookPath: '', emulator: '',
    matched: true, allowed: false,
    reason:
      `The path ${quotePath(sent)} differs only in letter case from ${quotePath(pathBytes(near.path))}, ` +
      `which the rule for ${host} sets to ${mode}. It is refused, because many services do not tell ` +
      `the two apart. If they are different paths there, name this one in a rule of its own.`,
  }
}

function matchesHostOnly(c: Compiled, host: string, port: number): boolean {
  if (c.port !== 0 && c.port !== port) return false
  if (c.matchAll) return true
  if (c.hostExact !== '') return c.hostExact === host
  if (c.ip !== null) {
    const ip = parseIP(host)
    return ip !== null && ip === c.ip
  }
  if (c.hostSuffix !== '') {
    return host.endsWith(c.hostSuffix) && host.length > c.hostSuffix.length
  }
  if (c.hostLabels !== null) {
    return matchStarLabels(c.hostLabels, c.hostAnyPrefix, host)
  }
  return false
}

/** Reports whether a host satisfies a compiled label vector. */
function matchStarLabels(labels: string[], anyPrefix: boolean, host: string): boolean {
  let parts = host.split('.')
  if (anyPrefix) {
    // The leading star covers at least one label, so *.s3.*.amazonaws.com does
    // not match s3.us-east-1.amazonaws.com itself.
    if (parts.length <= labels.length) return false
    parts = parts.slice(parts.length - labels.length)
  } else if (parts.length !== labels.length) {
    return false
  }
  for (let i = 0; i < labels.length; i += 1) {
    if (parts[i] === '') return false
    if (labels[i] !== '*' && labels[i] !== parts[i]) return false
  }
  return true
}

function defaultReason(mode: Mode, host: string): string {
  if (mode === 'block') {
    return `No rule matches ${host}, and the default is block. Add an egress rule for it if the environment should reach it.`
  }
  return `No rule matches ${host}, so the default of ${mode} applies.`
}

function ruleReason(rule: EgressRule, w: Why): string {
  const base = `The rule for ${rule.host} decided ${rule.mode} because ${whyString(w)}.`
  if (rule.note) return `${base} ${rule.note}`
  if (rule.mode === 'synth') {
    return `${base} A workflow that touches a synthesized response reports unverified rather than passed.`
  }
  if (rule.mode === 'emulate' && rule.emulator) {
    return `${base} The ${rule.emulator} emulator answers it inside the environment, so the application needs no endpoint override.`
  }
  return base
}
