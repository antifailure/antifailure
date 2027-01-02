// One answer to what a customer is entitled to, held in three places at once.
//
// Not MIT. Covered by the Antifailure Enterprise License; see ee/LICENSE.md.
//
// THE FEATURE CATALOGUE EXISTS FOUR TIMES IN THIS REPOSITORY and no import
// joins any two of them:
//
//   ee/engine/license/license.go       the Feature constants, which are Go
//   ee/web/features/src/features.ts    this package, which is TypeScript
//   tools/licensegen/main.go           an MIT tool that must not import ee
//   docs/.../licensing.md              what a buyer reads
//
// Three of those four boundaries are structural and permanent. Go cannot import
// TypeScript. The MIT tools module cannot import the enterprise one, which its
// own comment says and which the edition boundary job enforces. Prose cannot
// import anything. So every one of them is a COPY, and a copy with no gate is a
// copy that drifts.
//
// licensegen already held its copy to the Go original by parsing license.go,
// which is the pattern this file extends to the other two ends. Drift here is
// silent in the direction that costs money: a feature added to the licence and
// not to the control plane is a capability nobody can be refused, and one
// removed from the licence and left in the documentation is a page selling
// something that no longer exists.
//
// THE PRECEDENT THIS IS BUILT ON is web/apps/api/test/admin-platform.test.ts,
// which compares the TypeScript MCP tool list to serve.go in BOTH directions
// and caught three registered and unlisted tools the day it was written. One
// direction is not enough and never has been: a check that only fails on a
// missing entry is passed by an extra one, which is the shape every catalogue
// drifts in first.

import { describe, it } from 'node:test'
import assert from 'node:assert/strict'
import { readdir, readFile } from 'node:fs/promises'
import path from 'node:path'
import { fileURLToPath } from 'node:url'
import { FEATURES, declared, sites, type Feature } from '../src/index.ts'

// Imported for their side effects, which is the entire point. Declaring a site
// happens at module scope in the package that enforces the feature, so a
// package nothing imports declares nothing, and this file importing them is
// what makes the registry a statement about code that exists rather than a
// list somebody maintains.
//
// THE FAILURE THIS AVOIDS is in the engine's own version of this test, which
// asserts that Sites(FeatureCompliance) is EMPTY from a test binary that links
// none of the enforcing packages. It cannot fail. A check that cannot say no is
// worse than no check, and it was living inside the file it was checking.
import '@antifailure-ee/sso'
import '@antifailure-ee/scim'
import '@antifailure-ee/rbac'
import '@antifailure-ee/record'
// The audit stream's site is declared by the enterprise entry point rather than
// by ee/web/audit, because forwarding is not a route and the licence question
// is asked where the forwarder is built, not where the bytes are sent.
import '@antifailure-ee/server'

const here = path.dirname(fileURLToPath(import.meta.url))
const repo = path.resolve(here, '..', '..', '..', '..')

const licenseGo = await readFile(path.join(repo, 'ee/engine/license/license.go'), 'utf8')
const licensegenGo = await readFile(path.join(repo, 'tools/licensegen/main.go'), 'utf8')
const catalogueGo = await readFile(
  path.join(repo, 'ee/engine/feature/catalogue.go'), 'utf8')
const licensingDoc = await readFile(
  path.join(repo, 'docs/src/content/docs/enterprise/licensing.md'), 'utf8')
const issuingDoc = await readFile(
  path.join(repo, 'docs/src/content/docs/enterprise/issuing-licenses.md'), 'utf8')
const entitlementsTs = await readFile(
  path.join(repo, 'web/apps/api/src/entitlements.ts'), 'utf8')

/**
 * The string values of the Feature constants in license.go.
 *
 * A regular expression over a declaration rather than a search for the names,
 * because the names appear in prose in that file more often than they appear as
 * constants, and a check that matched the paragraph explaining the catalogue
 * would pass whatever the catalogue said.
 */
function goFeatures(source: string): string[] {
  const out: string[] = []
  for (const line of source.split('\n')) {
    const m = /^\s*Feature[A-Za-z]+\s+Feature\s*=\s*"([a-z_]+)"\s*$/.exec(line)
    if (m?.[1]) out.push(m[1])
  }
  return out.sort()
}

/**
 * The keys of a named Feature-keyed map in license.go, resolved through the
 * constants.
 *
 * One map is read by this file today, notShipped. A second, unenforced, was
 * read by the same function until custom roles were gated and it was deleted;
 * the reader stays general so that map can come back under the same check. A map name that is not in the file asserts rather than returning
 * empty: "the map is gone" and "the map is empty" are different facts and a
 * reader that answered the same for both could not say no about either.
 */
function goFeatureMap(source: string, mapName: string): string[] {
  const constants = new Map<string, string>()
  for (const line of source.split('\n')) {
    const m = /^\s*(Feature[A-Za-z]+)\s+Feature\s*=\s*"([a-z_]+)"\s*$/.exec(line)
    if (m?.[1] && m[2]) constants.set(m[1], m[2])
  }
  const block = new RegExp(`var ${mapName} = map\\[Feature\\]string\\{([\\s\\S]*?)\\n\\}`).exec(source)
  assert.ok(block?.[1], `no ${mapName} map was found in license.go`)
  const out: string[] = []
  for (const m of block[1].matchAll(/^\t(Feature[A-Za-z]+):/gm)) {
    const name = constants.get(m[1]!)
    assert.ok(name, `${mapName} names ${m[1]}, which is not a Feature constant`)
    out.push(name)
  }
  return out.sort()
}

/** The names inside a fenced-free run of backticked identifiers in a document
 *  section, so a page that lists the catalogue can be compared to it. */
function backticked(section: string): string[] {
  return [...section.matchAll(/`([a-z_]+)`/g)]
    .map((m) => m[1]!)
    .filter((n) => (FEATURES as readonly string[]).includes(n))
}

describe('the feature catalogue is one answer in four places', () => {
  it('change records are a plan entitlement included with every licence', () => {
    assert.match(entitlementsTs, /^  merge_rule: \{/m)
    assert.ok(!FEATURES.some((name: string) => name === 'merge_rule'))
    assert.match(entitlementsTs, /^  change_record: \{/m)
    assert.ok(!FEATURES.some((name: string) => name === 'change_record'))
  })

  it('this package and the Go licence name exactly the same features', () => {
    const go = goFeatures(licenseGo)
    assert.ok(
      go.length > 0,
      'no Feature constants were read out of license.go, so this test is reading the wrong ' +
        'file or the constants moved, and it would pass whatever the catalogue said',
    )
    // BOTH DIRECTIONS. deepEqual on sorted arrays fails on a name in either one
    // that is not in the other, which is what one-sided containment would miss.
    assert.deepEqual([...FEATURES].sort(), go)
  })

  it('licensegen names exactly the same features', () => {
    // Read out of the tool's own list rather than assumed from the Go
    // constants, because that list is the third copy and it is the one that
    // decides what can actually be signed.
    const block = /var knownFeatures = \[\]string\{([\s\S]*?)\n\}/.exec(licensegenGo)
    assert.ok(block?.[1], 'no knownFeatures list was found in licensegen')
    const names = [...block[1].matchAll(/"([a-z_]+)"/g)].map((m) => m[1]!).sort()
    assert.deepEqual(names, [...FEATURES].sort())
  })

  it('the documentation lists exactly the same features', () => {
    for (const [name, doc, heading] of [
      ['licensing.md', licensingDoc, '## What is in `ee/`'],
      ['issuing-licenses.md', issuingDoc, 'The features are'],
    ] as const) {
      const at = doc.indexOf(heading)
      assert.ok(at >= 0, `${name} no longer contains ${heading}, so nothing was compared`)
      // Bounded to the paragraph that lists them. Reading the whole page would
      // pick up every feature mentioned in prose anywhere on it, which passes
      // for a page that has stopped listing the catalogue at all.
      const listed = new Set(backticked(doc.slice(at, at + 700)))
      const missing = FEATURES.filter((f) => !listed.has(f))
      const extra = [...listed].filter((f) => !(FEATURES as readonly string[]).includes(f))
      assert.deepEqual(missing, [], `${name} does not list ${missing.join(', ')}`)
      assert.deepEqual(extra, [], `${name} lists ${extra.join(', ')}, which is not a feature`)
    }
  })

  it('a feature the licence refuses to permit is named as such in the documentation', () => {
    // The one asymmetry that is allowed and has to be stated. Two names in the
    // catalogue are refused at issue and at evaluation, so a page that lists
    // them without saying so is selling them.
    const refused = goFeatureMap(licenseGo, 'notShipped')
    assert.ok(refused.length > 0, 'nothing is marked unshipped, so this test proves nothing')
    for (const feature of refused) {
      assert.match(
        licensingDoc, new RegExp(`cannot be sold[\\s\\S]*\`${feature}\``),
        `licensing.md lists ${feature} and never says it cannot be sold`,
      )
      assert.match(
        issuingDoc, new RegExp(`cannot be issued[\\s\\S]*\`${feature}\``),
        `issuing-licenses.md does not say ${feature} cannot be issued`,
      )
    }
  })
})

describe('every declared enforcement site names something that can refuse', () => {
  it('the control plane features this edition enforces have declared a site', () => {
    // Not a count of twelve. Most of these are enforced in the engine, where
    // the licence key lives and where this registry cannot see them; asserting
    // twelve here would be asserting something false about a different process.
    // What is asserted is that the features enforced HERE say so.
    assert.deepEqual(
      declared(), ['audit_stream', 'rbac', 'scim', 'sso'] as Feature[],
      'the set of features enforced in the control plane changed. If one was added, import ' +
        'its package at the top of this file so the registry can see it and add it here. If ' +
        'one disappeared, a declare() call was removed and a feature is silently free again.',
    )
  })

  it('the named symbol is in the named file', async () => {
    // THE FAILURE THIS EXISTS FOR, and it has already shipped once. The engine
    // declared compliance's site as Pack.Evaluate, a method that takes no
    // context and therefore cannot ask the licence anything; the real refusal
    // was seventy lines away in another file. The declaration was true about
    // the feature and false about the symbol, which is the same lie one level
    // down and is invisible to any check that only counts declarations.
    let checked = 0
    for (const feature of declared()) {
      const declaredSites = sites(feature)
      assert.ok(declaredSites.length > 0, `${feature} is declared with no site`)
      for (const site of declaredSites) {
        const [file, symbol] = site.split(':')
        assert.ok(file && symbol, `${feature} has an unreadable site: ${site}`)
        const source = await readFile(path.join(repo, file), 'utf8')
        assert.ok(
          source.includes(symbol),
          `${feature} claims to be enforced at ${site}, and ${file} never defines ${symbol}`,
        )
        // And the symbol has to be somewhere that can actually answer. A site
        // that names a file which never asks the entitlement question is a
        // declaration about the wrong function.
        assert.match(
          source, /licensed\(|licensedIn\(|requireFeature\(/,
          `${file} declares an enforcement site and never asks whether the feature is licensed`,
        )
        checked += 1
      }
    }
    assert.ok(checked >= 3, `only ${checked} sites were checked, and there are at least three`)
  })
})


// ---------------------------------------------------------------------------
// Is every feature accounted for, anywhere in the product
// ---------------------------------------------------------------------------
//
// THE GAP THIS CLOSES, and it is a gap between two checks rather than inside
// either of them. The block above asserts that the features enforced in the
// CONTROL PLANE have declared a site, and it is deliberately not a count of
// twelve, because most of them are enforced in the engine where this registry
// cannot see them. The engine has its own registry and its own test, and that
// test asserts Sites(FeatureCompliance) is EMPTY from a test binary linking
// none of the enforcing packages, so it cannot fail. Between one check that
// correctly declines to look at the engine and one that cannot look at
// anything, nothing in this repository ever asked the whole question: does
// every feature a licence can grant do something, somewhere, in either half.
//
// It was measured on 2026-09-08 and the answer was no. Seven of the twelve are
// enforced, two are refused at issue and at evaluation, and THREE were neither.
// Two of those three had the fact written down in prose. air_gapped had it
// written down nowhere: every occurrence of the name in the repository is a
// copy of the catalogue, the licence vectors, two lines of documentation, or a
// test, and a licence naming it verifies, reports active, prints in af license
// status, and grants nothing.
//
// So the question this asks is a partition. Every feature must be in exactly
// one of three states and each state must be RECORDED, because the whole
// failure is that "enforced somewhere" and "nobody has looked" are the same
// silence:
//
//   refused    in notShipped, so licensegen will not sign it and Evaluate will
//              not permit it
//   unenforced a third state, for a feature built and deliberately gated
//              nowhere. Empty since 2026-09-11, when custom roles were the
//              last name in it, and deleted with its checks. See license.go.
//   enforced   at a site this test can find, in either half of the product
//
// WHY THE SCANNERS CARRY POSITIVE CONTROLS. A scanner that stops matching
// reports no sites, which turns every enforced feature into an unrecorded one
// and fails loudly, so that direction is safe. The dangerous direction is a
// pattern loose enough to match prose, which would quietly reclassify a
// genuinely ungated feature as enforced. Each scanner is therefore asserted to
// find one specific feature it must find, so "I could not look" is a distinct
// answer from "there is nothing there".

/** Every path under a directory, recursively. */
async function filesUnder(dir: string): Promise<string[]> {
  const entries = await readdir(dir, { withFileTypes: true, recursive: true })
  return entries
    .filter((e) => e.isFile())
    .map((e) => path.join(e.parentPath, e.name))
}

/**
 * Features declared at an enforcement site in the enterprise ENGINE.
 *
 * Read out of the source rather than out of the engine's own registry, because
 * that registry is Go and lives in a process this test cannot start. Only
 * `feature.Declare(license.FeatureX` counts, which is the call that records a
 * site, and test files are excluded: a declaration made by a test is a
 * statement about the test binary and not about the product.
 */
async function engineSites(constants: Map<string, string>): Promise<Set<string>> {
  const out = new Set<string>()
  for (const file of await filesUnder(path.join(repo, 'ee/engine'))) {
    if (!file.endsWith('.go') || file.endsWith('_test.go')) continue
    const source = await readFile(file, 'utf8')
    for (const m of source.matchAll(/feature\.Declare\(\s*license\.(Feature[A-Za-z]+)/g)) {
      const name = constants.get(m[1]!)
      assert.ok(name, `${file} declares license.${m[1]}, which is not a Feature constant`)
      out.add(name)
    }
  }
  return out
}

/**
 * Features with a non-null `enforcedAt` in the community control plane's
 * entitlement catalogue.
 *
 * The third authority, and the one neither registry can see. support_access is
 * enforced in MIT code at admin/customers.ts and is therefore absent from the
 * enterprise registry above, which would read as unenforced without this.
 */
function communitySites(source: string): Set<string> {
  const out = new Set<string>()
  for (const m of source.matchAll(/^ {2}([a-z_]+): \{\n([\s\S]*?)\n {2}\},/gm)) {
    const key = m[1]!
    if (!(FEATURES as readonly string[]).includes(key)) continue
    if (/enforcedAt: '[^']+'/.test(m[2]!)) out.add(key)
  }
  return out
}

describe('every feature a licence can grant is accounted for somewhere', () => {
  it('partitions the catalogue into refused and enforced', async () => {
    const constants = new Map<string, string>()
    for (const line of licenseGo.split('\n')) {
      const m = /^\s*(Feature[A-Za-z]+)\s+Feature\s*=\s*"([a-z_]+)"\s*$/.exec(line)
      if (m?.[1] && m[2]) constants.set(m[1], m[2])
    }
    assert.ok(constants.size > 0, 'no Feature constants were read, so nothing below can resolve')

    const refused = new Set(goFeatureMap(licenseGo, 'notShipped'))
    const engine = await engineSites(constants)
    const controlPlane = new Set<string>(declared())
    const community = communitySites(entitlementsTs)

    // The positive controls, one per scanner. Each names a feature that is
    // enforced beyond doubt at a site of that scanner's kind, so a scanner that
    // has stopped seeing its input fails here saying so, rather than passing
    // this test by reporting a feature as ungated.
    assert.ok(
      engine.has('multi_runtime'),
      'the engine scanner found no site for multi_runtime, which is declared in ' +
        'ee/engine/cmd/af/placement.go. The scanner is not reading the engine, so every ' +
        'engine enforced feature below would read as unenforced.',
    )
    assert.ok(
      controlPlane.has('sso'),
      'the control plane registry holds no site for sso. The packages imported at the top ' +
        'of this file are what populate it, so this means an import was dropped.',
    )
    assert.ok(
      community.has('support_access'),
      'the entitlement catalogue scanner found no enforcedAt for support_access, which ' +
        'names admin/customers.ts:supportAccessVerdict. The block pattern no longer ' +
        'matches entitlements.ts, so every community enforced feature would read as ungated.',
    )

    const unaccounted: string[] = []
    const both: string[] = []
    for (const feature of FEATURES) {
      const enforced = engine.has(feature) || controlPlane.has(feature) || community.has(feature)
      const recorded = refused.has(feature)
      if (!enforced && !recorded) unaccounted.push(feature)
      // Recorded as granting nothing AND enforced somewhere is the other way
      // this can be wrong, and it is the one that goes stale silently: somebody
      // builds the gate and leaves the entry saying there is none.
      if (enforced && recorded) both.push(feature)
    }

    assert.deepEqual(
      unaccounted, [],
      `${unaccounted.join(', ')} can be named in a licence and is enforced nowhere in either ` +
        `half of the product, and nothing records that. A licence naming one verifies, ` +
        `reports active, prints in af license status, and grants nothing, which is ` +
        `indistinguishable from a working feature from the outside. Either gate it at a real ` +
        `site, or add it to notShipped in ee/engine/license/license.go so it cannot be sold. ` +
        `A feature that is built and deliberately gated nowhere needs the unenforced map ` +
        `license.go describes brought back, with this partition taught its third state.`,
    )
    assert.deepEqual(
      both, [],
      `${both.join(', ')} is recorded in license.go as granting nothing and is also enforced ` +
        `at a real site. One of the two is now false. If the gate was built, delete the ` +
        `entry; the entry says what building it would mean.`,
    )
  })

  it('the refused set is not empty, and custom roles is not in it', () => {
    const refused = goFeatureMap(licenseGo, 'notShipped')
    // Empty would make the partition above pass by having nothing to compare,
    // which is the shape of check this repository keeps finding in its own
    // instruments.
    assert.ok(refused.length > 0, 'notShipped is empty, so the partition proves less than it says')

    // The third state is gone and this is why. license.go carried an unenforced
    // map for features that were built and gated nowhere, and rbac was the last
    // name in it. Custom roles now have a table, routes and an installed
    // resolver, and the site that asks the entitlement is declared, so the map
    // was deleted with every check that read it. Asserted, rather than left to
    // the partition, because a regression that re-added the map would pass the
    // partition by recording rbac twice.
    assert.equal(
      /var unenforced = map\[Feature\]string/.test(licenseGo), false,
      'license.go has an unenforced map again. Either a feature is built and gated nowhere, in ' +
        'which case this partition needs its third state back, or the map is a leftover.',
    )
    assert.ok(
      sites('rbac').includes('ee/web/rbac/src/enforce.ts:customRoleResolver'),
      `rbac declares ${JSON.stringify(sites('rbac'))} and not the resolver that asks the ` +
        'entitlement, so the registry no longer knows custom roles are gated',
    )
  })
})


/**
 * The Go catalogue's own claim about each feature, as feature name to state.
 *
 * Parsed rather than duplicated, for the reason every other reader in this file
 * is: the catalogue is a fifth copy of the answer and a copy with no gate is a
 * copy that drifts. Read through the Feature constants so that renaming a
 * constant cannot silently drop a row, and taken from the literal `State:` on
 * each entry rather than from a hand kept list.
 */
function goCatalogueStates(catalogueSource: string, licenseSource: string): Map<string, string> {
  const featureNames = new Map<string, string>()
  for (const line of licenseSource.split('\n')) {
    const m = /^\s*(Feature[A-Za-z]+)\s+Feature\s*=\s*"([a-z_]+)"\s*$/.exec(line)
    if (m?.[1] && m[2]) featureNames.set(m[1], m[2])
  }
  const stateValues = new Map<string, string>()
  for (const m of catalogueSource.matchAll(
    /^\s*(State[A-Za-z]+)\s+State\s*=\s*"([a-z_]+)"\s*$/gm)) {
    stateValues.set(m[1]!, m[2]!)
  }
  const body = /var catalogue = \[\]Entitlement\{([\s\S]*)\n\}/.exec(catalogueSource)
  assert.ok(body?.[1], 'no catalogue literal was found in catalogue.go')

  const out = new Map<string, string>()
  const starts = [...body[1].matchAll(/Feature:\s*license\.(Feature[A-Za-z]+)/g)]
  for (let i = 0; i < starts.length; i += 1) {
    const at = starts[i]!.index!
    const until = i + 1 < starts.length ? starts[i + 1]!.index! : body[1].length
    const entry = body[1].slice(at, until)
    const name = featureNames.get(starts[i]![1]!)
    assert.ok(name, `the catalogue names ${starts[i]![1]}, which is not a Feature constant`)
    const state = /State:\s*(State[A-Za-z]+)/.exec(entry)
    assert.ok(state?.[1], `the catalogue entry for ${name} names no State`)
    const value = stateValues.get(state[1]!)
    assert.ok(value, `${name} has state ${state[1]}, which is not a State constant`)
    out.set(name, value)
  }
  return out
}

/** The `ControlPlaneAt` string on one catalogue entry, or null. */
function goControlPlaneAt(catalogueSource: string, licenseSource: string, feature: string): string | null {
  const featureConstant = [...licenseSource.matchAll(
    /^\s*(Feature[A-Za-z]+)\s+Feature\s*=\s*"([a-z_]+)"\s*$/gm)]
    .find((m) => m[2] === feature)?.[1]
  assert.ok(featureConstant, `${feature} has no Feature constant`)
  const body = /var catalogue = \[\]Entitlement\{([\s\S]*)\n\}/.exec(catalogueSource)
  assert.ok(body?.[1], 'no catalogue literal was found in catalogue.go')
  const starts = [...body[1].matchAll(/Feature:\s*license\.(Feature[A-Za-z]+)/g)]
  for (let i = 0; i < starts.length; i += 1) {
    if (starts[i]![1] !== featureConstant) continue
    const at = starts[i]!.index!
    const until = i + 1 < starts.length ? starts[i + 1]!.index! : body[1].length
    const m = /ControlPlaneAt:\s*"([^"]*)"/.exec(body[1].slice(at, until))
    return m?.[1] ?? null
  }
  return null
}

const CONTROL_PLANE_GATED = 'control_plane_gated'

describe('the two languages agree about who refuses what', () => {
  // THE GAP THIS CLOSES, and it had already shipped a false sentence onto the
  // pricing page by the time it was written.
  //
  // Enforcement in this product lives in two languages. The engine gates three
  // features in Go. The enterprise control plane gates two in TypeScript, in
  // packages the Go catalogue cannot import and the Go registry cannot see. The
  // catalogue measured `feature.Enabled` call sites, found none for sso and
  // scim, and published "it is implemented and no binary loads it, so nobody
  // has it, paid or not" about two features that ee/web/server mounts and that
  // answer 402 by name to an unlicensed caller.
  //
  // Nothing caught it. The Go side asserts that a non gated entry has no
  // declared site, and it reads the GO registry, which a TypeScript declare()
  // never reaches. The checks above compare NAMES across the four copies and
  // never compare the Go catalogue's STATE claims to this registry. So both
  // halves were internally consistent and the product's own description of what
  // a customer gets for their money was wrong, with every gate green.
  //
  // This is the comparison neither language could make alone, and it is made
  // here because this is the only suite that has both: the Go source as text,
  // and the registry as a live object populated by importing the packages that
  // do the enforcing.
  it('every feature declared here is called control plane gated by the Go catalogue', () => {
    const states = goCatalogueStates(catalogueGo, licenseGo)
    assert.ok(states.size > 0, 'no catalogue entries were parsed, so this test proves nothing')
    for (const feature of declared()) {
      assert.ok(
        states.get(feature) === CONTROL_PLANE_GATED ||
          (states.get(feature) === 'gated' && goControlPlaneAt(catalogueGo, licenseGo, feature) !== null),
        `${feature} declares an enforcement site in this process and the Go catalogue calls ` +
          `it ${states.get(feature)}. A feature this control plane refuses by name is being ` +
          'published as one nobody is refused, which is what the catalogue exists to prevent.',
      )
    }
  })

  it('every feature the Go catalogue calls control plane gated is declared here', () => {
    // The other direction, and the one a missing import breaks. If a package
    // stops being imported at the top of this file its declare() never runs,
    // the registry goes quiet, and a catalogue entry claiming a refusal would
    // otherwise stand with nothing behind it.
    const states = goCatalogueStates(catalogueGo, licenseGo)
    const claimed = [...states.entries()]
      .filter(([name, state]) => state === CONTROL_PLANE_GATED ||
        (state === 'gated' && goControlPlaneAt(catalogueGo, licenseGo, name) !== null))
      .map(([feature]) => feature)
      .sort()
    assert.ok(
      claimed.length > 0,
      'the Go catalogue calls nothing control plane gated, so this direction proves nothing',
    )
    assert.deepEqual(
      claimed, declared(),
      'the Go catalogue and this registry disagree about which features the control plane ' +
        'refuses. Either an entry claims a refusal no package declares, or a package ' +
        'declares one the catalogue has not been told about.',
    )
  })

  it('the site the Go catalogue names is one this registry actually declared', () => {
    // Byte for byte against the registry rather than merely resolvable on
    // disk. A path that exists and is not the declared site is the same defect
    // one level down as a state that is right about the feature and wrong about
    // the file, which is the failure the engine already shipped once.
    let checked = 0
    for (const feature of declared()) {
      const named = goControlPlaneAt(catalogueGo, licenseGo, feature)
      assert.ok(named, `${feature} is refused here and the Go catalogue names no site for it`)
      assert.ok(
        sites(feature).includes(named),
        `the Go catalogue says ${feature} is refused at ${named} and this registry declared ` +
          `${JSON.stringify(sites(feature))}. The catalogue is naming a place nothing declared.`,
      )
      checked += 1
    }
    assert.ok(checked >= 2, `only ${checked} sites were compared, and there are at least two`)
  })
})
