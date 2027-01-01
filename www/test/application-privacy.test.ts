import { test } from 'node:test'
import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'

const source = (path: string) => readFileSync(new URL(`../${path}`, import.meta.url), 'utf8')

test('applicants see the same deletion period before applying and in the privacy policy', () => {
  const careers = source('app/careers/page.tsx')
  const form = source('components/pages/careers/application-form.tsx')
  const policy = source('components/pages/legal/legal-pages.tsx')
  for (const text of [careers, form, policy]) {
    assert.match(text, /next cleanup after 180 days/i)
  }
  assert.match(form, /href="\/privacy"/)
  for (const text of [careers, policy]) {
    assert.match(text, /<ApplicationRemoval \/>/)
  }
  assert.match(policy, /backups remain until those backups expire/i)
  assert.match(policy, /who took each action and when, not your answers/)
  const removal = source('components/pages/careers/application-removal.tsx')
  assert.match(removal, /mailto:\$\{CONTACT_EMAIL\}/)
  assert.match(removal, /If you lost it, write from the email address you applied with/)
})

test('an uncertain application reply explains when it is safe to retry', () => {
  const form = source('components/pages/careers/application-form.tsx')
  assert.match(form, /retry on this page without reloading or changing your answers/)
  assert.match(form, /went through\. \$\{RETRY\}/)
  assert.doesNotMatch(form, /won’t count it twice|will review your work/)
})
