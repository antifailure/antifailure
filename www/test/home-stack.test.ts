// The home page's promises that no build error would notice.
import { describe, it } from 'node:test'
import assert from 'node:assert/strict'
import { existsSync, readFileSync, readdirSync } from 'node:fs'
import { read } from '../components/home/stack/sql-lint.js'
import { rewrite } from '../components/home/stack/sql-rewrite.js'
import { emptyWebsiteDocument, HOME_LEAD_SECTION } from '@antifailure/website'
import { cmsStyles } from '../lib/cms/styles'
import { FOOTER_MENUS, HEADER_MENUS } from '../lib/nav'
import { QUOTE } from '../components/pages/case-studies/agentrail-facts'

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
    assert.equal(names.length, 74)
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

  it('names the same customers on their own page, and quotes only what one of them approved', () => {
    const page = source('components/pages/customers/customers-page.jsx')
    const home = source(`${STACK}sections.tsx`)
    const trusted = home.slice(home.indexOf('<p>Trusted by</p>')).split('</div>')[0]!
    const names = [...trusted.matchAll(/<img src="([^"]+)" width=\{(\d+)\} height=\{(\d+)\} alt="([^"]+)"/g)]
    assert.equal(names.length, 2)
    for (const [, logo, width, height, name] of names)
      assert.ok(page.includes(`name: '${name}',\n    logo: '${logo}',\n    size: [${width}, ${height}],`), `${name} is missing from the customers page`)
    assert.equal([...page.matchAll(/^    name: '/gm)].length, names.length)
    const marks = [...page.matchAll(/^    mark: '([^']+)'/gm)].map((m) => m[1]!)
    assert.equal(marks.length, names.length)
    for (const file of [...marks, ...[...page.matchAll(/<img src="([^"]+)"/g)].map((m) => m[1]!)]) assert.ok(existsSync(here(`public${file}`)), file)
    // every quote is cut from the approved one, so none can be written here by hand
    assert.match(page, /const \[CAUGHT, \.\.\.MORE\] = QUOTE\.split\(/)
    assert.deepEqual([...page.matchAll(/“([^”]*)”/g)].map((m) => m[1]), ['{words}'])
    assert.equal(QUOTE.split(/(?<=\.) /).length, 3)
    assert.match(page, /\{SOURCE_NOTE\}/)
  })

  it('asks for a demo first, on every page that asks for something', () => {
    // the filled button is the one to press; "go line" is the quiet one beside it
    const filled = (path: string) =>
      [...source(path).matchAll(/<Go to=\{([^}]+)\}[^>]*>\s*([^<]+?)\s*<\/Go>/g)].map((m) => `${m[1]} ${m[2]}`)
    const demo = 'LINKS.requestDemo Book a demo'
    assert.deepEqual(filled(`${STACK}sections.tsx`), [demo, demo, demo, demo], 'the first screen, the end of the film, Team and the end of the home page')
    for (const page of ['product/product-page.jsx', 'solutions/vertical.jsx', 'solutions/solutions-page.jsx', 'customers/customers-page.jsx'])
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

  it('leads from the header and the footer to a comparison that is written', () => {
    // the docs are a build of their own, so a link into them is not checked by either build
    const pages = '../docs/src/content/docs/compare'
    const written = readdirSync(here(pages)).map((f) => f.replace('.md', '')).filter((f) => f !== 'index')
    const sections = HEADER_MENUS.find(({ id }) => id === 'compare')?.sections ?? []
    const items = sections.flatMap((section) => section.items)
    assert.deepEqual(items.at(-1), { id: 'all', title: 'All comparisons', href: '/docs/compare', description: '' })
    const tools = items.slice(0, -1)
    // every written comparison is in the menu, once
    assert.deepEqual(tools.map(({ href }) => href).sort(), written.map((name) => `/docs/compare/${name}`).sort())
    for (const { id, title, icon, description } of tools) {
      const name = title.match(/^Why not (.+)\?$/)?.[1] ?? title
      const page = source(`${pages}/${id}.md`)
      assert.match(page, new RegExp(`^title: Antifailure vs ${name}$`, 'm'))
      assert.ok(existsSync(here(`public/home/tools/${icon}`)), `${name} has no logo at ${icon}`)
      // who asks "why not" gets a reason at once, and a page that says why to choose Antifailure over that tool
      if (name === title) continue
      assert.match(description, /^[A-Z][^.]+\. (?:We|Many of our) [^.]+$/, title)
      assert.match(page, new RegExp(`^## Why choose Antifailure over ${name}$`, 'm'))
    }
    assert.equal(tools.filter(({ description }) => description).length, 8)
    // the picture on the home page shows only tools that the menu leads to
    const shown = [...source(`${STACK}Tools.tsx`).matchAll(/^  \["([^"]+)", "[\w.]+"\],$/gm)].map((m) => m[1]!)
    assert.equal(shown.length, 18)
    for (const name of shown) assert.ok(written.includes(name.toLowerCase().replaceAll(' ', '-')), `${name} has no page`)
    const column = FOOTER_MENUS.find(({ id }) => id === 'compare')?.items ?? []
    assert.deepEqual(column.at(-1), { id: 'customers', text: 'Customers', href: '/customers' })
    const footer = column.slice(0, -1)
    assert.equal(footer.length, 8)
    for (const { text, href } of footer) {
      const page = `${pages}${href.replace('/docs/compare', '') || '/index'}.md`
      assert.ok(existsSync(here(page)), `${text} leads to ${href}, which has no page`)
      if (text !== 'All comparisons') assert.match(source(page), new RegExp(`^title: Antifailure ${text}$`, 'm'))
    }
    const all = source(`${pages}/index.md`)
    for (const name of written) assert.ok(all.includes(`(/docs/compare/${name})`), `${name} is missing from the list of all comparisons`)
  })

  it('never holds a visitor who scrolls', () => {
    // no part stands still while the page moves, and no picture is played by the scroll: it starts by itself and is quick
    for (const file of [...readdirSync(here(STACK)).filter((f) => f.endsWith('.css')).map((f) => STACK + f), 'components/stack/kit.css']) {
      const css = source(file).replace(/\/\*[^]*?\*\//g, '')
      for (const [rule] of css.matchAll(/[^{}]+\{[^{}]*position: sticky[^{}]*\}/g))
        assert.match(rule, /\b(?:th|td|table|thead|tr)\b|left: 0/, `${file} holds the page: ${rule.trim()}`)
      assert.doesNotMatch(css, /scroll-snap|animation-timeline/, file)
    }
    const scene = source(`${STACK}Merge.tsx`)
    const bugs = source(`${STACK}Why.tsx`)
    for (const script of [scene, bugs]) assert.doesNotMatch(script, /addEventListener|scrollY|scrollTo|preventDefault/)
    assert.ok(Number(bugs.match(/const LASTS = (\d+);/)![1]) <= 1500, 'a bug is past its tool in a second and a half')
    const [lasts, rest] = ['LASTS', 'REST'].map((name) => Number(scene.match(new RegExp(`const ${name} = (\\d+);`))![1]))
    assert.ok(lasts! + rest! <= 2500, 'all eighteen are in within two and a half seconds')
  })

  it('leads from every part to the next with the question that the next one answers', () => {
    const sections = source(`${STACK}sections.tsx`)
    const ids = [...source('components/cms/HomePage.tsx').matchAll(/\{ id: "([^"]+)"/g)].map((m) => m[1]!)
    assert.deepEqual(ids, ['top', 'why', 'tools', 'parts', 'agents', 'fits', 'check', 'cost', 'next'])
    for (const id of ids.slice(1)) assert.match(sections, new RegExp(`id="${id}"[^]{0,60}?(?:ask="[^"]+\\?"|<Asked>[^<]+\\?</Asked>)`), `#${id} answers no question`)
    // the two that a visitor must not miss are as wide as the page
    assert.deepEqual([...sections.matchAll(/ask="([^"]+)"\n        loud\n/g)].map((m) => m[1]), ['Don’t other tools do this?', 'Do I need all these tools?'])
  })

  it('asks why not one of the others, answers it, and leads to the page that compares the two', () => {
    const asked = [...source(`${STACK}Why.tsx`).matchAll(/^    name: "([^"]+)",(?:\n    file: "[^"]+",)?\n    why: "(Because [^"]+)",\n    bug: "(This bug [^"]+)",\n    more: "[^"]+",\n    href: "([^"]+)",/gm)]
    assert.deepEqual(asked.map((m) => m[1]), ['CodeRabbit', 'Cypress', 'k6', 'Neon', 'Antifailure'])
    for (const [, name, , , href] of asked.slice(0, -1)) {
      const page = source(`../docs/src/content/docs${href!.replace('/docs', '')}.md`)
      assert.match(page, new RegExp(`^title: Antifailure vs ${name}$`, 'm'))
      assert.match(page, new RegExp(`^## Why choose Antifailure over ${name}$`, 'm'))
    }
    assert.ok(existsSync(here(`app${asked.at(-1)![4]}`)), 'the last one leads to a page of the site')
    // a line goes through every name but the last, which is ours
    assert.match(source(`${STACK}Why.tsx`), /className=\{i === US \? undefined : "out"\}/)
  })

  it('shows the same recorded run above the SQL box as in its answer', () => {
    const run = source(`${STACK}Twice.tsx`)
    const box = source(`${STACK}sql-box.js`) + source(`${STACK}run.js`)
    const [held, limit] = ['HELD', 'LIMIT'].map((name) => run.match(new RegExp(`const ${name} = ([\\d.]+);`))![1]!)
    assert.ok(box.includes(`at least ${held}`) || box.includes(`${held}`), `${held} seconds is not in the box`)
    assert.match(box, new RegExp(`limit is ${limit} seconds`, 'i'))
    // a lock is measured from outside, so the figure is the least it can have been
    assert.match(run, /at least \{HELD\} seconds/)
    assert.match(run, /recorded run on our demo app/)
  })

  it('never puts the bug in the same spot twice', () => {
    const spots = source(`${STACK}Why.tsx`).split(/^    shot: /m).slice(1).map((card) => [...card.matchAll(/bug: "(\w+)", at: \[([\d.]+), ([\d.]+)/g)].map((m) => m.slice(1).join(' ')))
    assert.deepEqual(spots.map((s) => s.length), [1, 1, 1, 2, 1])
    assert.equal(new Set(spots.flat()).size, 6)
  })

  it('shows files that exist', () => {
    const files = [...(source('components/home/bridge/Explain.tsx') + source(`${STACK}sections.tsx`)).matchAll(/"(\/home\/[^"]+)"/g)].map((m) => m[1]!)
    for (const [, tool] of (source(`${STACK}sections.tsx`) + source(`${STACK}Tools.tsx`)).matchAll(/\["[^"]+", "([\w.]+)"\]/g)) files.push(`/home/tools/${tool!.includes('.') ? tool : `${tool}.svg`}`)
    for (const [, tool] of source(`${STACK}Why.tsx`).matchAll(/^    file: "([^"]+)",$/gm)) files.push(`/home/tools/${tool}`)
    assert.ok(files.length >= 34)
    for (const file of files) assert.ok(existsSync(here(`public${file}`)), file)
  })
})
