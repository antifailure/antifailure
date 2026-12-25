// The preview address check in ingest.ts, on its own, without a database.
//
// The console renders a stored preview address as a link on its own https
// pages, so the browser reads it against the page's address. Text that names
// http or https but does not follow the scheme with "//" and a host is read
// against that page and points at the console's own site, while the parser
// with no base reads it as some other host. The check has to keep only text
// that every reader takes as the same absolute address with a host.

import { describe, it } from 'node:test'
import assert from 'node:assert/strict'
import { webAddress } from '../src/ingest.ts'

const MAX = 2048

describe('webAddress', () => {
  it('keeps an absolute http or https address with a host, as it was sent', () => {
    for (const kept of [
      'https://preview.example.test',
      'http://preview.example.test/app?tab=1',
      'HTTPS://preview.example.test/app',
      'http://127.0.0.1:3000/app',
    ]) {
      assert.equal(webAddress(kept, MAX), kept, `${JSON.stringify(kept)} was refused`)
    }
    assert.equal(webAddress('  https://preview.example.test/app ', MAX), 'https://preview.example.test/app')
  })

  it('refuses an http or https scheme not followed by two slashes and a host', () => {
    for (const refused of [
      'https:/preview/app',
      'http:/preview/app',
      'https:preview.example.test/app',
      'HTTP:preview.example.test',
      'https:\\\\preview.example.test/app',
      'https://',
      'http:///',
    ]) {
      assert.equal(webAddress(refused, MAX), null, `${JSON.stringify(refused)} was kept`)
    }
  })

  it('still refuses other schemes, relative text and text over the length', () => {
    for (const refused of ['ftp://preview.example.test', '//preview.example.test/app', 'preview.example.test', '']) {
      assert.equal(webAddress(refused, MAX), null, `${JSON.stringify(refused)} was kept`)
    }
    assert.equal(webAddress(`https://preview.example.test/${'a'.repeat(MAX)}`, MAX), null)
    assert.equal(webAddress(42, MAX), null)
  })
})
