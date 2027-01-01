import { test } from 'node:test'
import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'

const source = (path: string) => readFileSync(new URL(`../${path}`, import.meta.url), 'utf8')

test('applicants see the same deletion period before applying and in the privacy policy', () => {
  const careers = source('app/careers/page.tsx')
  const form = source('components/pages/careers/application-form.tsx')
  const policy = source('components/pages/legal/legal-pages.tsx')
  for (const text of [careers, form, policy]) {
    assert.match(text, /automatically delete [^.]*after 180 days/i)
  }
  assert.match(form, /href="\/privacy"/)
  for (const text of [careers, policy]) {
    assert.match(text, /delete [^.]*sooner[^.]*application reference/i)
  }
  assert.match(policy, /backups remain until those backups expire/i)
})
