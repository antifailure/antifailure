// What the four fetching hooks hand a page in each render.
//
// A page draws whatever a hook returns, including in the render between a
// filter changing and the effect that asks again. A hook that only says
// "loading" from inside that effect returns the old filter's answer in that
// render, under the new filter. So these record every render, with the real
// React and the real hooks.

import { describe, test } from 'node:test'
import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { createRequire } from 'node:module'
import ts from 'typescript'
import * as latest from './latest.ts'
import * as wire from './wire.ts'
import * as freshness from './session-freshness.ts'
import * as organizations from './organizations.ts'

const require = createRequire(import.meta.url)

// The least a root needs to render a component that draws nothing.
Object.assign(globalThis, { window: { HTMLIFrameElement: class {}, setTimeout, clearTimeout }, IS_REACT_ACT_ENVIRONMENT: true })
const React = require('react') as typeof import('react')
const { createRoot } = require('react-dom/client') as typeof import('react-dom/client')

/** node runs no TSX and knows no "@/", so a hook's file is compiled here. */
function load(path: string, extra: Record<string, unknown> = {}): any {
  const stubs: Record<string, unknown> = {
    '@/components/ui': {},
    '@/lib/api': { ApiError: wire.ApiError },
    '@/lib/latest': latest,
    '@/lib/load': { LIST_CAP: 200 },
    '@/lib/organizations': organizations,
    '@/lib/session-freshness': freshness,
    '@/lib/wire': wire,
    ...extra,
  }
  const out = ts.transpileModule(readFileSync(new URL(path, import.meta.url), 'utf8'), {
    compilerOptions: { module: ts.ModuleKind.CommonJS, target: ts.ScriptTarget.ES2022, jsx: ts.JsxEmit.ReactJSX, esModuleInterop: true },
  }).outputText
  const module = { exports: {} }
  new Function('require', 'module', 'exports', out)(
    (id: string) => stubs[id] ?? require(id),
    module,
    module.exports,
  )
  return module.exports
}

const { useWindow } = load('../components/load/paging.tsx')
const { useLive } = load('../components/load/polling.tsx')
const { useApi, usePages } = load('./api.ts')

/** Each hook, asked about one filter, with what it shows reduced to a list. */
const hooks: Record<string, (fetch: () => Promise<string[]>, filter: string) => [any, string[]]> = {
  useWindow: (fetch, filter) => {
    const s = useWindow(async () => ({ items: await fetch(), more: false, limit: 50 }), [filter])
    return [s, s.items]
  },
  useApi: (fetch, filter) => {
    const s = useApi(fetch, [filter])
    return [s, s.data ?? []]
  },
  usePages: (fetch, filter) => {
    const s = usePages(async () => ({ rows: await fetch(), next: null }), [filter])
    return [s, s.data]
  },
  useLive: (fetch, filter) => {
    const s = useLive(fetch, [filter])
    return [s, s.data ?? []]
  },
}

/** A root for a component that draws nothing, which needs no DOM. */
function bareRoot() {
  const nothing = { addEventListener() {}, removeEventListener() {} }
  return createRoot({ ...nothing, nodeType: 1, nodeName: 'DIV', tagName: 'DIV', ownerDocument: { ...nothing, nodeType: 9 } } as any)
}

async function mount(use: (typeof hooks)[string]) {
  const renders: { filter: string; status: string; rows: string[] }[] = []
  const asked: ((rows: string[]) => void)[] = []
  const fetch = () => new Promise<string[]>((resolve) => asked.push(resolve))
  let reload = () => {}
  function Probe({ filter }: { filter: string }) {
    const [state, rows] = use(fetch, filter)
    reload = state.reload
    renders.push({ filter, status: state.status, rows })
    return null
  }
  const root = bareRoot()
  const show = (filter: string) => React.act(async () => root.render(React.createElement(Probe, { filter })))
  const answer = (rows: string[]) => React.act(async () => asked.at(-1)!(rows))
  await show('web')
  await answer(['a web row'])
  return { renders, show, answer, reload: () => React.act(async () => reload()) }
}

for (const [name, use] of Object.entries(hooks)) {
  describe(name, () => {
    test('shows nothing of the old filter under the new one, from the first render', async () => {
      const page = await mount(use)
      page.renders.length = 0
      await page.show('database')
      assert.ok(page.renders.length > 0)
      for (const r of page.renders) assert.deepEqual(r, { filter: 'database', status: 'loading', rows: [] })
      await page.answer(['a database row'])
      assert.deepEqual(page.renders.at(-1), { filter: 'database', status: 'ready', rows: ['a database row'] })
    })

    test('keeps the rows while a reload is in flight', async () => {
      const page = await mount(use)
      page.renders.length = 0
      await page.reload()
      assert.ok(page.renders.length > 0)
      for (const r of page.renders) assert.deepEqual(r, { filter: 'web', status: 'ready', rows: ['a web row'] })
      await page.answer(['another web row'])
      assert.deepEqual(page.renders.at(-1)!.rows, ['another web row'])
    })
  })
}

// The file library of the website editor holds its own list, so it is asked
// the same thing: what it draws after a search changes. It is called as a
// function and the elements it returns are read, so nothing has to draw them.
describe('AssetLibrary', () => {
  test('shows no file of the old search under the new one', async (t) => {
    const file = { id: '00000000-0000-4000-8000-000000000001', name: 'logo.png', kind: 'image', mimeType: 'image/png', sizeBytes: 1, createdAt: '2026-01-01T00:00:00Z', isPublic: false, archived: false }
    const { AssetLibrary } = load('../components/admin/website/AssetLibrary.tsx', {
      './AssetLibrary.module.css': {},
      '@/components/admin/primitives': { Drawer: 'drawer' },
      '@/components/ui': { Confirm: 'confirm' },
      '@/lib/admin': {},
      '@/lib/api': { query: async (path: string) => path.endsWith('assets') ? { items: [file], nextCursor: null } : { urls: {} } },
    })
    /** Every element of the tree, as far as it is written out. */
    const elements = (node: any): any[] =>
      Array.isArray(node) ? node.flatMap(elements) : node?.props ? [node, ...elements(node.props.children)] : []
    let drawn: any[] = []
    const renders: { files: number; loading: boolean }[] = []
    function Probe() {
      const tree = elements(AssetLibrary({ open: true, onClose() {} }))
      React.useLayoutEffect(() => {
        drawn = tree
        renders.push({
          files: tree.filter((e) => e.type === 'article').length,
          loading: tree.some((e) => e.props['aria-label'] === 'Loading files'),
        })
      })
      return null
    }
    const root = bareRoot()
    // Also after a failed assertion: the library sets a timer that would keep node running.
    t.after(() => React.act(async () => root.unmount()))
    await React.act(async () => root.render(React.createElement(Probe)))
    await React.act(async () => new Promise((resolve) => setTimeout(resolve, 10)))
    assert.deepEqual(renders.at(-1), { files: 1, loading: false })
    renders.length = 0
    const search = drawn.find((e) => e.props.type === 'search')
    await React.act(async () => search.props.onChange({ target: { value: 'video' } }))
    assert.ok(renders.length > 0)
    for (const r of renders) assert.deepEqual(r, { files: 0, loading: true })
  })
})
