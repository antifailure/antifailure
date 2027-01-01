import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { it } from 'node:test'

const copy = (path: string) => readFileSync(new URL(`../${path}`, import.meta.url), 'utf8')

it('warns that rules and sample checks can miss personal details', () => {
  for (const path of ['components/pages/product/product-page.jsx', 'components/pages/product/faq-items.js']) {
    assert.match(copy(path), /rules[^.]*sample[^.]*can miss personal details/i)
  }
  assert.doesNotMatch(copy('components/pages/solutions/data.js'), /the personal details are not/i)
})

it('distinguishes saving a message from blocking a request', () => {
  for (const path of ['components/pages/solutions/data.js', 'components/pages/product/faq-items.js']) {
    const page = copy(path)
    assert.match(page, /choose which messages to save/i)
    assert.match(page, /blocking a request alone (does not|doesn’t) save its contents/i)
  }
})

it('describes a passing check without promising that a release is safe', () => {
  const product = copy('components/pages/product/product-page.jsx')
  assert.doesNotMatch(product, /safe to ship|ship it\./i)
  assert.match(product, /mode="Passed"[^>]*checks passed/i)
  assert.match(product, /mode="Not sure"[^>]*could not finish/i)
})

it('explains that blocking outside calls depends on permissions', () => {
  for (const path of ['components/pages/product/product-page.jsx', 'components/pages/solutions/data.js']) {
    const page = copy(path)
    assert.doesNotMatch(page, /nothing gets out/i)
    assert.match(page, /blocked unless you allow/i)
  }
})
