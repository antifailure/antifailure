// The home page's promises that no build error would notice.
import { describe, it } from 'node:test'
import assert from 'node:assert/strict'
import { existsSync, readFileSync, readdirSync } from 'node:fs'
import { read } from '../components/home/stack/sql-lint.js'
import { rewrite } from '../components/home/stack/sql-rewrite.js'
import { emptyWebsiteDocument, HOME_LEAD_SECTION } from '@antifailure/website'
import { cmsStyles } from '../lib/cms/styles'
import { TOOLS, comparisonOf } from '../lib/compare'
import { HEADER_MENUS } from '../lib/nav'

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
    const box = source(`${STACK}SqlBox.tsx`).match(/<div[^>]*\sdata-box[^>]*>/)?.[0]
    assert.ok(box, 'the box is on the page')
    assert.match(box, /className="[^"]*\bph-no-capture\b/)
    for (const file of ['sql-box.js', 'sql-lint.js', 'sql-rewrite.js', 'SqlBox.tsx'])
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

  it('has its own section ids, so no saved edit of the page before it lands in it', () => {
    const ids = [...source('components/cms/HomePage.tsx').matchAll(/\{ id: "([^"]+)"/g)].map((m) => m[1]!)
    assert.equal(ids.length, 9)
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
    document.styles.how = { desktop: { layout: 'stack' } }
    const css = cmsStyles(document, () => '')
    assert.match(css, /\[data-cms-contents\]\[data-cms-section="fits"\]>\.hm>section\{padding-top:200px!important;position:relative;left:40px/)
    assert.match(css, /\[data-cms-section="fits"\]:not\(\[data-cms-contents\]\)/)
    const stacked = css.match(/\[data-cms-contents\]\[data-cms-section="how"\]>\.hm>section\{([^}]*)\}/)?.[1]
    assert.match(stacked ?? '', /grid-template-columns/)
    assert.doesNotMatch(stacked ?? '', /display/, 'the phone and the wide version would both show')
  })

  it('keeps the SQL box and the diagrams out of the rules that put their text on the border', () => {
    const css = source(`${STACK}stack.css`)
    // the menu, the code and the command use this radius, so a pill here turns them into blobs
    for (const [, value] of css.matchAll(/--bx-radius(?:-small)?:\s*([^;]+);/g)) assert.equal(value, '0px')
    assert.match(css, /\.hm :where\(h1, h2, h3, p[^)]*\):where\(:not\(\.bx \*, \.plate \*\)\)/)
  })

  it('shows its drawings as images, so nobody waits for them to be drawn', () => {
    // [data-pic] is what makes StackMotion download three.js
    for (const file of ['sections.tsx', 'Shot.tsx']) assert.doesNotMatch(source(STACK + file), /data-pic=/)
    const names = [...source(`${STACK}Shot.tsx`).matchAll(/^  (\w+): \d+,$/gm)].map((m) => m[1]!)
    assert.equal(names.length, 68)
    for (const name of names)
      for (const width of [720, 1400]) assert.ok(existsSync(here(`public/home/drawings/${name}-${width}.webp`)), `${name}-${width}`)
  })

  it('answers three questions in the example chat, with tools that exist and code that is explained', () => {
    const chat = source(`${STACK}AgentChat.tsx`)
    const talks = chat.slice(chat.indexOf('const TALKS'), chat.indexOf('/** One thing the agent did'))
    assert.equal([...talks.matchAll(/^    ask: "/gm)].length, 3)
    const tools = [...chat.matchAll(/(?:copy: "|, ")([a-z]+(?:_[a-z]+)+)"/g)].map((m) => m[1]!)
    assert.deepEqual(tools, ['check_change', 'check_change', 'check_change', 'check_change', 'start_environment', 'run_load_test'])
    // an agent that is only asked a question reports and stops
    assert.match(chat, /const FIX = "If\\u00a0not,\\u00a0fix\\u00a0it\."/)
    assert.match(chat, /\{ask\} \{FIX\}/)
    const server = ['check', 'lifecycle', 'load'].map((part) => source(`../engine/internal/mcp/tools_${part}.go`)).join('')
    for (const tool of tools) assert.match(server, new RegExp(`Name:\\s+"${tool}"`))
    assert.equal([...talks.matchAll(/(?:was|now): \{ code: "[^"]+", means: "[^"]+" \}/g)].length, 6)
  })

  it('leads from the logo of each customer to its website', () => {
    const sections = source(`${STACK}sections.tsx`)
    for (const [site, logo] of [['https://www.agentrail.co', 'agentrail-logo.svg'], ['https://heedeo.com', 'heedeo-logo.png']]) {
      assert.match(sections, new RegExp(`<a href="${site}"[^>]*>\\s*<img src="/customers/${logo}"`))
      assert.ok(existsSync(here(`public/customers/${logo}`)))
    }
  })

  it('asks for a demo first, on every page that asks for something', () => {
    // the filled button is the one to press; "go line" is the quiet one beside it
    const filled = (path: string) =>
      [...source(path).matchAll(/<Go to=\{([^}]+)\}[^>]*>\s*([^<]+?)\s*<\/Go>/g)].map((m) => `${m[1]} ${m[2]}`)
    const demo = 'LINKS.requestDemo Book a demo'
    assert.deepEqual(filled(`${STACK}sections.tsx`), [demo, demo, demo, demo], 'the first screen, the end of the film, Team and the end of the home page')
    for (const page of ['product/product-page.jsx', 'solutions/vertical.jsx', 'solutions/solutions-page.jsx'])
      assert.deepEqual(filled(`components/pages/${page}`), [demo], page)
  })

  it('keeps the quickstart on Free and sends both paid plans to the demo', () => {
    const sections = source(`${STACK}sections.tsx`)
    const cost = sections.slice(sections.indexOf('export function Cost()'), sections.indexOf('export function NextStep()'))
    const plans = [...cost.matchAll(/<h3>([^<]+)<\/h3>([\s\S]*?)<Go (?:line )?to=\{LINKS\.(\w+)\}>\s*([^<]+?)\s*<\/Go>/g)]
    assert.deepEqual(plans.map(([, name, , link, label]) => [name, link, label]), [
      ['Free', 'quickstart', 'Start free'],
      ['Team', 'requestDemo', 'Book a demo'],
      ['Enterprise', 'requestDemo', 'Book a demo'],
    ])
    const team = plans[1]![2]!
    const enterprise = plans[2]![2]!
    assert.match(team, /We host the dashboard/)
    assert.match(team, /Up to 50 members/)
    assert.match(team, /Choose who must approve a change before it merges/)
    assert.doesNotMatch(team, /recordings/)
    assert.doesNotMatch(team, /Proof for your auditors/)
    assert.match(enterprise, /Proof for your auditors/)
    assert.doesNotMatch(enterprise, /\$|We host the dashboard/)
    assert.doesNotMatch(cost, /signup/)
  })

  it('calls the demo by one name', () => {
    const files = ['app', 'components', 'lib'].flatMap((dir) =>
      readdirSync(here(dir), { recursive: true }).map((file) => `${dir}/${file}`).filter((file) => /\.(tsx?|jsx?)$/.test(file)),
    )
    assert.ok(files.length > 100)
    assert.deepEqual(files.filter((file) => source(file).includes('Request a demo')), [])
  })

  it('leads from the header to a comparison that is written', () => {
    // the docs are a build of their own, so a link into them is not checked by either build
    const pages = 'content/compare'
    const written = readdirSync(here(pages)).filter((f) => f.endsWith('.md')).map((f) => f.replace('.md', ''))
    const sections = HEADER_MENUS.find(({ id }) => id === 'compare')?.sections ?? []
    const items = sections.flatMap((section) => section.items)
    assert.deepEqual(items.at(-1), { id: 'all', title: 'All comparisons', href: '/compare', description: '' })
    const tools = items.slice(0, -1)
    // every written comparison is in the menu, once
    assert.deepEqual(tools.map(({ href }) => href).sort(), written.map((name) => `/compare/${name}`).sort())
    for (const { id, title, icon, description } of tools) {
      const name = title.match(/^Why not (.+)\?$/)?.[1] ?? title
      const page = source(`${pages}/${id}.md`)
      assert.match(page, new RegExp(`^title: Antifailure vs ${name}$`, 'm'))
      assert.ok(existsSync(here(`public/home/tools/${icon}`)), `${name} has no logo at ${icon}`)
      // who asks "why not" gets a reason at once, and a page that says why to choose Antifailure over that tool
      if (name === title) continue
      assert.match(description, /^[A-Z][^.]+\. (?:We|Many of our) [^.]+$/, title)
      assert.match(page, new RegExp(`^## Choose Antifailure if$`, 'm'))
    }
    assert.equal(tools.filter(({ description }) => description).length, 8)
    assert.deepEqual(TOOLS.map(({ slug }) => slug).sort(), written.sort())
    for (const { slug, name, icon } of TOOLS) {
      const page = comparisonOf(slug)
      assert.equal(tools.find(({ id }) => id === slug)!.icon, icon)
      // a page that only praises us helps nobody choose: the other tool comes first and gets as many reasons
      const [them, us] = [`Choose ${name} if`, 'Choose Antifailure if'].map((title) => page.parts.findIndex((part) => part.title === title))
      const reasons = [them!, us!].map((i) => (page.parts[i]!.blocks[0] as { list: string[] }).list.length)
      assert.ok(them! < us!, slug)
      assert.deepEqual(reasons, [3, 3], slug)
      // what we say about it can be checked on its own pages
      assert.ok([...JSON.stringify(page.parts.at(-1)).matchAll(/\]\(https:/g)].length >= 3, `${slug} names too few sources`)
      const route = source('lib/routes.ts').split(`path: "/compare/${slug}",`)[1]?.split('path: ')[0] ?? ''
      assert.ok(route.includes(`"${page.title}"`) && route.includes(`"${page.description}"`), `lib/routes.ts says something else about ${slug}`)
    }
    // the first addresses were under /docs, and people may have kept them
    const moved = JSON.parse(source('public/staticwebapp.config.json')).routes.filter((r: { route: string }) => r.route.startsWith('/docs/compare'))
    const pagesNow = ['/compare', ...written.map((name) => `/compare/${name}`)]
    assert.deepEqual(moved.map((r: { route: string; redirect: string }) => `${r.route} ${r.redirect}`).sort(), pagesNow.flatMap((to) => [`/docs${to} ${to}`, `/docs${to}.md ${to}.md`]).sort())
    // the name and the drawing come first, and the text stands under them
    const order = ['<h1>{title}</h1>', '<Versus ', '<p>{lead}</p>'].map((part) => source('components/pages/compare/comparison.jsx').indexOf(part))
    assert.ok(order[0]! > 0 && order[0]! < order[1]! && order[1]! < order[2]!, `title, drawing, text: ${order}`)
    // each has its two drawings, and they stand still so that the page is quick
    for (const name of [...written, 'index'])
      for (const side of ['them', 'us']) assert.doesNotMatch(source(`content/compare/drawings/${name}-${side}.svg`), /<style|<animate|animation|<script/, `${name}-${side}`)
  })

  it('shows files that exist', () => {
    const files = [...(source('components/home/bridge/Explain.tsx') + source(`${STACK}sections.tsx`)).matchAll(/"(\/home\/[^"]+)"/g)].map((m) => m[1]!)
    for (const [, tool] of (source(`${STACK}sections.tsx`) + source(`${STACK}Tools.tsx`) + source(`${STACK}Whole.tsx`)).matchAll(/\["[^"]+", "([\w.]+)"\]/g)) files.push(`/home/tools/${tool!.includes('.') ? tool : `${tool}.svg`}`)
    assert.ok(files.length >= 44)
    for (const file of files) assert.ok(existsSync(here(`public${file}`)), file)
  })
})
