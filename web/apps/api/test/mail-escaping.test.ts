import assert from 'node:assert/strict'
import { it } from 'node:test'
import { escapeHtml } from '../src/auth/mail.ts'

it('escapes repeated delimiters once and leaves ordinary mail text intact', () => {
  assert.equal(escapeHtml('A & B <"x"> & <"y">'), 'A &amp; B &lt;&quot;x&quot;&gt; &amp; &lt;&quot;y&quot;&gt;')
  assert.equal(escapeHtml("Renée's team"), "Renée's team")
})
