// The home page's promises that no build error would notice.
import { describe, it } from 'node:test'
import assert from 'node:assert/strict'
import { existsSync, readFileSync, readdirSync } from 'node:fs'
import { read } from '../components/home/stack/sql-lint.js'
import { rewrite } from '../components/home/stack/sql-rewrite.js'
import { emptyWebsiteDocument, HOME_LEAD_SECTION } from '@antifailure/website'
import { cmsStyles } from '../lib/cms/styles'

const here = (path: string) => new URL(`../${path}`, import.meta.url)
const source = (path: string) => readFileSync(here(path), 'utf8')
const STACK = 'components/home/stack/'

type Read = {
  statements: { top: number; unread?: string; findings: { id?: string }[] }[]
  findings: number
  unread: number
}
const check = (sql: string) => read(sql) as unknown as Read

describe('the SQL box on the home page', () => {
  it('names the lock of the recorded change and finds the rewrite', () => {
    const { statements, unread } = check('ALTER TABLE orders ALTER COLUMN total_cents TYPE bigint;')
    assert.equal(unread, 0)
    assert.equal(statements.length, 1)
    assert.equal(statements[0]!.top, 8, 'ACCESS EXCLUSIVE, the eighth of the Postgres lock modes')
    assert.ok(statements[0]!.findings.some((f) => f.id === 'LINT-004'))
  })

  it('says that it cannot read a statement instead of calling it fine', () => {
    const { unread } = check("DO $$\nBEGIN\n  EXECUTE 'ALTER TABLE orders ADD COLUMN note text';\nEND $$;")
    assert.equal(unread, 1)
  })

  it('offers only SQL that passes its own rules', () => {
    for (const sql of [
      'ALTER TABLE orders ALTER COLUMN total_cents TYPE bigint;',
      'CREATE INDEX orders_status_idx ON orders (status);',
      "SET lock_timeout = '3s';\nALTER TABLE orders ADD CONSTRAINT f FOREIGN KEY (customer_id) REFERENCES customers (id);",
    ]) {
      const bad = check(sql).statements.find((s) => s.findings.length)
      assert.ok(bad, sql)
      const steps = rewrite(bad) as unknown as { sql: string; alone?: boolean }[] | null
      assert.ok(steps?.length, `there is safer SQL for: ${sql}`)
      const again = check(steps.map((s) => (s.alone ? s.sql : `BEGIN;\n${s.sql}\nCOMMIT;`)).join('\n'))
      assert.equal(again.findings, 0, sql)
    }
  })

  it('names every table that waits, and does not call a change harmless that it cannot judge', () => {
    const all = (sql: string) => JSON.stringify(read(sql).statements)
    assert.match(all('ALTER TABLE orders DROP COLUMN customer_id;'), /foreign key, the table it points at is locked/)
    assert.match(all('DROP TABLE line_items;'), /the tables they point at are locked/)
    for (const sql of ['REINDEX INDEX orders_status_idx;', 'REINDEX TABLE orders;'])
      assert.equal(check(sql).statements[0]!.top, 8, `${sql} keeps readers out through the index`)
    assert.equal(check('REINDEX TABLE CONCURRENTLY orders;').statements[0]!.top, 4)
    assert.match(all("ALTER TABLE orders ADD COLUMN d email_domain DEFAULT 'x';"), /If it is a domain/)
    assert.doesNotMatch(all("ALTER TABLE orders ADD COLUMN d text DEFAULT 'x';"), /domain/)
    assert.match(all("ALTER TABLE ev ATTACH PARTITION p2 FOR VALUES FROM (1) TO (2);"), /A default partition/)
    assert.match(all("ALTER TYPE status ADD VALUE 'x';"), /use it in the next migration/)
  })

  it('counts lines right, and reads the longest input it takes without holding up the page', () => {
    const lines = (read('SELECT 1;\n\n-- a\nSELECT 2;\nSELECT 3;').statements as { line: number }[]).map((s) => s.line)
    assert.deepEqual(lines, [1, 4, 5])
    const long = 'ALTER TABLE t ADD c int;\nUPDATE t SET a=1;\n'.repeat(1100)
    const start = performance.now()
    read(long)
    assert.ok(performance.now() - start < 2000, 'about 50,000 characters in under two seconds')
  })

  it('quotes only finding ids that Antifailure publishes', () => {
    const published = new Set(
      (JSON.parse(source('public/lint-findings.v1.json')) as { findings: { id: string }[] }).findings.map((f) => f.id),
    )
    const quoted = new Set(source(`${STACK}sql-lint.js`).match(/LINT-\d{3}/g))
    assert.ok(quoted.size > 10)
    for (const id of quoted) assert.ok(published.has(id), `${id} is not in lint-findings.v1.json`)
  })

  it('stays out of session recordings and makes no request, because the page says "Nothing is sent"', () => {
    const box = source(`${STACK}sections.tsx`).match(/<div[^>]*\sdata-box[^>]*>/)?.[0]
    assert.ok(box, 'the box is on the page')
    assert.match(box, /className="[^"]*\bph-no-capture\b/)
    for (const file of ['sql-box.js', 'sql-lint.js', 'sql-rewrite.js', 'boxes.js'])
      assert.doesNotMatch(source(STACK + file), /\bfetch\(|XMLHttpRequest|sendBeacon|WebSocket|localStorage|posthog\s*[.(]/, file)
  })
})

describe('the home page', () => {
  it('moves nothing forever while nobody is there', () => {
    for (const file of readdirSync(here(STACK)).filter((f) => f.endsWith('.css')))
      assert.doesNotMatch(source(STACK + file), /\binfinite\b/, file)
    // motion.js draws on a canvas, which motioncheck cannot see: every frame has to pass the rest timer
    const motion = source(`${STACK}motion.js`)
    assert.match(motion, /if \(quiet > REST\) return sleep\(\);/)
    assert.match(motion, /prefers-reduced-motion: reduce/)
  })

  it('keeps moving on a phone that is slow while the page loads', () => {
    // a slow start switches the motion off only where a mouse is; a phone draws less sharply instead
    const motion = source(`${STACK}motion.js`)
    const slow = motion.slice(motion.indexOf('gaps.sort((a, b) => a - b)[3] > 110'))
    assert.match(slow.slice(0, 400), /if \(mouse\) \{\s*if \(!paused\) pause\(true\);\s*\} else per = 1;/)
    assert.match(motion, /const mouse = matchMedia\("\(hover: hover\) and \(pointer: fine\)"\)\.matches;/)
  })

  it('has its own section ids, so no saved edit of the page before it lands in it', () => {
    const ids = [...source('components/cms/HomePage.tsx').matchAll(/\{ id: "([^"]+)"/g)].map((m) => m[1]!)
    assert.equal(ids.length, 8)
    assert.equal(new Set(ids).size, ids.length)
    const before = ['hero', 'operate-with-agents', 'scale-your-app', 'ui-testing', 'architecture', 'autoscaling', 'built-by', 'agent-platform', 'cta']
    assert.deepEqual(ids.filter((id) => before.includes(id)), [])
    const sections = source(`${STACK}sections.tsx`)
    for (const id of ids) assert.ok(sections.includes(`id="${id}"`), `#${id} is an anchor on the page`)
  })

  it('keeps its search title and description on a section the editor can open', () => {
    const ids = [...source('components/cms/HomePage.tsx').matchAll(/\{ id: "([^"]+)"/g)].map((m) => m[1]!)
    assert.ok(ids.includes(HOME_LEAD_SECTION), `${HOME_LEAD_SECTION} is not a home page section`)
    assert.match(source('components/cms/SitewideContentBridge.tsx'), /isHome \? HOME_LEAD_SECTION : sectionId/)
  })

  it('puts a section design on the section, not on the wrapper without a box', () => {
    const document = emptyWebsiteDocument()
    document.styles.fits = { desktop: { paddingTop: 200, x: 40 } }
    document.styles.copy = { desktop: { layout: 'stack' } }
    const css = cmsStyles(document, () => '')
    assert.match(css, /\[data-cms-contents\]\[data-cms-section="fits"\]>\.hm>section\{padding-top:200px!important;position:relative;left:40px/)
    assert.match(css, /\[data-cms-section="fits"\]:not\(\[data-cms-contents\]\)/)
    const stacked = css.match(/\[data-cms-contents\]\[data-cms-section="copy"\]>\.hm>section\{([^}]*)\}/)?.[1]
    assert.match(stacked ?? '', /grid-template-columns/)
    assert.doesNotMatch(stacked ?? '', /display/, 'the phone and the wide version would both show')
  })

  it('keeps the SQL box out of the rules that broke its menu and its text', () => {
    const css = source(`${STACK}stack.css`)
    // the menu, the code and the command use this radius, so a pill here turns them into blobs
    for (const [, value] of css.matchAll(/--bx-radius(?:-small)?:\s*([^;]+);/g)) assert.equal(value, '0px')
    assert.match(css, /\.hm :where\(h1, h2, h3, p[^)]*\):where\(:not\(\.bx \*\)\)/)
  })

  it('shows files that exist', () => {
    const files = [...source(`${STACK}sections.tsx`).matchAll(/"(\/(?:home|customers)\/[^"]+)"/g)].map((m) => m[1]!)
    assert.ok(files.length >= 3)
    for (const file of files) assert.ok(existsSync(here(`public${file}`)), file)
  })
})
