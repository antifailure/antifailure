// The redirect that carries an AuthnRequest to an identity provider.
//
// Not MIT. Covered by the Antifailure Enterprise License; see ee/LICENSE.md.
//
// The request is a pure function of its input, so this suite needs no server
// and no database. What it holds is the address the browser is sent to: a
// provider's single sign-on address is the provider's, query string included,
// and a redirect that rebuilds it loses whatever the provider put there.

import { describe, it } from 'node:test'
import assert from 'node:assert/strict'
import { createVerify, generateKeyPairSync } from 'node:crypto'
import { inflateRawSync } from 'node:zlib'
import { buildAuthnRequest } from '../src/saml/request.ts'

// Made at run time, so there is no key material in the repository.
const { publicKey, privateKey } = generateKeyPairSync('rsa', {
  modulusLength: 2048,
  publicKeyEncoding: { type: 'spki', format: 'pem' },
  privateKeyEncoding: { type: 'pkcs8', format: 'pem' },
})

const base = {
  issuer: 'https://antifailure.test/sso/saml/handle/metadata',
  acsUrl: 'https://antifailure.test/sso/saml/handle/acs',
  relayState: 'relay-state-value',
  issueInstant: new Date('2026-01-01T00:00:00.000Z'),
}

/** The value of one parameter exactly as it was sent, undecoded, which is the
 *  form the redirect binding signs. */
function raw(url: string, name: string): string {
  const query = url.slice(url.indexOf('?') + 1)
  const found = query.split('&').find((part) => part.startsWith(`${name}=`))
  assert.ok(found, `the redirect carries no ${name}`)
  return found.slice(name.length + 1)
}

function verifies(url: string): boolean {
  const signed =
    `SAMLRequest=${raw(url, 'SAMLRequest')}&RelayState=${raw(url, 'RelayState')}` +
    `&SigAlg=${raw(url, 'SigAlg')}`
  return createVerify('RSA-SHA256')
    .update(signed)
    .verify(publicKey, decodeURIComponent(raw(url, 'Signature')), 'base64')
}

describe('the AuthnRequest redirect', () => {
  // Google Workspace's shape: the provider tells its tenants apart by a
  // parameter on the address it publishes.
  const withQuery = 'https://accounts.idp.test/o/saml2/idp?idpid=C01abcdef'

  it('keeps the query string the provider published on a signed request', () => {
    const request = buildAuthnRequest({ ...base, destination: withQuery, signing: { privateKey } })
    const url = new URL(request.redirectUrl)

    assert.equal(url.origin + url.pathname, 'https://accounts.idp.test/o/saml2/idp')
    assert.equal(
      url.searchParams.get('idpid'), 'C01abcdef',
      'a signed request dropped the parameter the provider uses to find its tenant, so the ' +
        'provider answers with an error page and nobody can sign in',
    )
    assert.ok(verifies(request.redirectUrl), 'the signature does not verify over the parameters as sent')

    const xml = inflateRawSync(Buffer.from(url.searchParams.get('SAMLRequest')!, 'base64')).toString('utf8')
    assert.match(xml, new RegExp(`ID="${request.id}"`))
  })

  it('keeps it on an unsigned request too', () => {
    const request = buildAuthnRequest({ ...base, destination: withQuery })
    const url = new URL(request.redirectUrl)
    assert.equal(url.searchParams.get('idpid'), 'C01abcdef')
    assert.ok(url.searchParams.get('SAMLRequest'))
    assert.equal(url.searchParams.get('RelayState'), 'relay-state-value')
  })

  it('sends each binding parameter once when the published address already carries one', () => {
    const destination =
      'https://accounts.idp.test/o/saml2/idp?idpid=C01abcdef&RelayState=default&SigAlg=none&SAMLRequest=old&Signature=old'
    const request = buildAuthnRequest({ ...base, destination, signing: { privateKey } })
    const url = new URL(request.redirectUrl)
    for (const name of ['SAMLRequest', 'RelayState', 'SigAlg', 'Signature']) {
      assert.equal(url.searchParams.getAll(name).length, 1, `the signed redirect carries ${name} more than once`)
    }
    assert.equal(url.searchParams.get('RelayState'), 'relay-state-value')
    assert.equal(url.searchParams.get('idpid'), 'C01abcdef')
    assert.ok(verifies(request.redirectUrl))

    // The same as the unsigned request, which has always replaced them.
    const unsigned = new URL(buildAuthnRequest({ ...base, destination }).redirectUrl)
    assert.equal(unsigned.searchParams.getAll('RelayState').length, 1)
    assert.equal(unsigned.searchParams.get('RelayState'), 'relay-state-value')
  })

  it('signs a request to an address with no query string of its own', () => {
    const request = buildAuthnRequest({
      ...base,
      destination: 'https://idp.test/sso',
      signing: { privateKey },
    })
    assert.ok(request.redirectUrl.startsWith('https://idp.test/sso?SAMLRequest='))
    assert.ok(verifies(request.redirectUrl))
  })
})
