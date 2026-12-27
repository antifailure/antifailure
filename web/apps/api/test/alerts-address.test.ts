// Attacks on the address a message is sent to.
//
// Every case here is a way to make this server ask its own network a question.
// The ones about a name use the real sender with a name server of the test's, and
// a receiver that counts what reached it, because "it threw" is not the property:
// the property is that nothing was sent.

import { after, before, beforeEach, describe, it } from 'node:test'
import assert from 'node:assert/strict'
import { AddressRefused, isPublicAddress, readWebhookAddress } from '../src/alerts/address.ts'
import { createSender, SendFailed, signatureOf } from '../src/alerts/send.ts'
import { canonicalTimeZone, formats, nextFireAt } from '../src/alerts/schedule.ts'
import { slackPayload, mailMessage, type AlertBody } from '../src/alerts/message.ts'
import { RECEIVER_HOST, startReceiver, type Receiver } from './alertreceiver.ts'

describe('which addresses are public', () => {
  for (const address of [
    '0.0.0.0', '10.0.0.1', '10.255.255.255', '100.64.0.1', '100.127.255.255', '127.0.0.1', '127.8.8.8',
    '169.254.169.254', '169.254.170.2', '172.16.0.1', '172.31.255.255', '192.0.0.192', '192.0.2.1',
    '192.88.99.1', '192.168.1.1', '198.18.0.1', '198.19.255.255', '198.51.100.1', '203.0.113.1',
    '224.0.0.1', '240.0.0.1', '255.255.255.255', '168.63.129.16',
    '::', '::1', '::ffff:127.0.0.1', '::ffff:169.254.169.254', '::ffff:8.8.8.8', '::127.0.0.1',
    '64:ff9b::a9fe:a9fe', '100::1', '2001::1', '2001:db8::1', '2002:7f00:1::', '3fff::1',
    'fc00::1', 'fd00:ec2::254', 'fe80::1', 'fe80::1%eth0', '2606:4700::1111%eth0', 'fec0::1', 'ff02::1',
    'receiver.test', '',
  ]) {
    it(`refuses ${address || 'nothing'}`, () => assert.equal(isPublicAddress(address), false))
  }
  for (const address of [
    '1.1.1.1', '8.8.8.8', '9.255.255.255', '11.0.0.1', '100.63.255.255', '100.128.0.1', '172.15.255.255',
    '172.32.0.1', '192.167.255.255', '192.169.0.1', '198.17.255.255', '198.20.0.1', '223.255.255.255',
    '168.63.129.17', '2606:4700:4700::1111', '2a00:1450:4001::1',
  ]) {
    it(`allows ${address}`, () => assert.equal(isPublicAddress(address), true))
  }
})

describe('what a person may type', () => {
  for (const [why, address] of [
    ['not an address', 'receiver'],
    ['no encryption', 'http://receiver.example/x'],
    ['another protocol', 'file:///etc/passwd'],
    ['a user name', 'https://user@receiver.example/x'],
    ['a password', 'https://:secret@receiver.example/x'],
    ['this machine', 'https://localhost/x'],
    ['this machine with a dot', 'https://localhost./x'],
    ['a name under localhost', 'https://a.localhost/x'],
    ['loopback', 'https://127.0.0.1/x'],
    ['loopback as one number', 'https://2130706433/x'],
    ['loopback in hexadecimal', 'https://0x7f.0.0.1/x'],
    ['loopback in octal', 'https://0177.0.0.1/x'],
    ['loopback with parts left out', 'https://127.1/x'],
    ['loopback in full width digits', 'https://１２７.0.0.1/x'],
    ['the metadata service', 'https://169.254.169.254/latest/meta-data/'],
    ['the metadata service as one number', 'https://2852039166/'],
    ['IPv6 loopback', 'https://[::1]/x'],
    ['an IPv4 address inside IPv6', 'https://[::ffff:169.254.169.254]/x'],
    ['a private network', 'https://10.0.0.8:8443/x'],
  ] as const) {
    it(`refuses ${why}`, () => assert.throws(() => readWebhookAddress('webhook', address), AddressRefused))
  }
  for (const address of [
    'https://evil.example/services/T/B/x', 'https://hooks.slack.com.evil.example/services/T/B/x',
    'https://hooks.slack.com:8443/services/T/B/x', 'https://hooks.slack.com/api/chat.postMessage',
    'https://evil.example/#hooks.slack.com/services/',
  ]) {
    it(`refuses ${address} for Slack`, () => assert.throws(() => readWebhookAddress('slack', address), AddressRefused))
  }
  it('takes a Slack address and a plain one', () => {
    assert.equal(readWebhookAddress('slack', ' https://hooks.slack.com/services/T0/B0/abc ').hostname, 'hooks.slack.com')
    assert.equal(readWebhookAddress('webhook', 'https://receiver.example:8443/x?y=1').port, '8443')
  })
})

describe('what is sent, and what is not', () => {
  let receiver: Receiver
  before(async () => { receiver = await startReceiver() })
  after(async () => { await receiver.close() })
  beforeEach(() => { receiver.received.length = 0; receiver.answer = 200 })
  const url = (): URL => new URL(`https://${RECEIVER_HOST}:${receiver.port}/x`)

  /** The rule the server uses, with a name server that answers what the case says. */
  const real = (...answers: string[][]) => receiver.localSender({
    allowed: isPublicAddress, timeoutMs: 1500,
    resolve: async () => (answers.length > 1 ? answers.shift()! : answers[0]!),
  })

  it('CONTROL: the receiver is reachable, so an empty list below means refused', async () => {
    await receiver.localSender()({ url: url(), body: '{}' })
    assert.equal(receiver.received.length, 1)
  })

  it('a name that points at this machine', async () => {
    await assert.rejects(real(['127.0.0.1'])({ url: url(), body: '{}' }), /has no public address, or could not be found/)
    assert.equal(receiver.received.length, 0)
  })

  it('a name with one public and one private address', async () => {
    await assert.rejects(real(['8.8.8.8', '127.0.0.1'])({ url: url(), body: '{}' }), /has no public address, or could not be found/)
    await assert.rejects(real(['127.0.0.1', '8.8.8.8'])({ url: url(), body: '{}' }), /has no public address, or could not be found/)
    assert.equal(receiver.received.length, 0)
  })

  it('a name that is public when it is checked and private a moment later', async () => {
    let lookups = 0
    const send = receiver.localSender({
      // 127.0.0.9 stands for the public address, and nothing listens there. The
      // connection has to fail there and must not go to the second answer.
      allowed: (a) => a === '127.0.0.9', timeoutMs: 700,
      resolve: async () => (lookups++ === 0 ? ['127.0.0.9'] : ['127.0.0.1']),
    })
    await assert.rejects(send({ url: url(), body: '{}' }), SendFailed)
    assert.equal(lookups, 1, 'the name was looked up more than once')
    assert.equal(receiver.received.length, 0)
  })

  it('the connection is opened to the address that was checked, whatever the name says', async () => {
    // The name does not exist outside this test. Only the pinned lookup can have
    // led to the receiver.
    await receiver.localSender({ allowed: (a) => a === '127.0.0.1' })({ url: url(), body: '{"a":1}' })
    assert.equal(receiver.received[0]!.body, '{"a":1}')
  })

  it('an address written as a number is checked too, though nothing looks it up', async () => {
    const send = createSender({ resolve: async () => { throw new Error('looked up') } })
    for (const host of ['127.0.0.1', '[::1]', '169.254.169.254', '2130706433']) {
      await assert.rejects(send({ url: new URL(`https://${host}:${receiver.port}/x`), body: '{}' }), /has no public address, or could not be found/)
    }
    assert.equal(receiver.received.length, 0)
  })

  it('a redirect to this machine is not followed', async () => {
    const inside = await startReceiver()
    try {
      receiver.answer = `https://${RECEIVER_HOST}:${inside.port}/secret`
      await assert.rejects(receiver.localSender()({ url: url(), body: '{}' }), /redirect \(302\)/)
      assert.equal(receiver.received.length, 1)
      assert.equal(inside.received.length, 0)
    } finally {
      await inside.close()
    }
  })

  it('no answer in time is a failure, and so is a name that does not exist', async () => {
    receiver.answer = 'hang'
    await assert.rejects(receiver.localSender({ timeoutMs: 300 })({ url: url(), body: '{}' }), /did not answer/)
    await assert.rejects(
      receiver.localSender({ resolve: async () => { throw new Error('ENOTFOUND') } })({ url: url(), body: '{}' }),
      /has no public address, or could not be found/)
  })

  it('a refusal says the status and nothing the receiver wrote', async () => {
    receiver.answer = 500
    await assert.rejects(receiver.localSender()({ url: url(), body: '{}' }), (err: Error) => {
      assert.match(err.message, /answered 500/)
      assert.doesNotMatch(err.message, /private/)
      assert.doesNotMatch(err.message, /\/x/)
      return true
    })
  })

  it('a certificate nobody vouches for is refused', async () => {
    const send = receiver.localSender({ ca: undefined })
    await assert.rejects(send({ url: url(), body: '{}' }), SendFailed)
    assert.equal(receiver.received.length, 0)
  })
})

describe('the signature', () => {
  it('is the one the guide shows', () => {
    assert.equal(
      signatureOf('whsec_example', '{"id":"1"}', new Date('2026-12-22T02:30:00Z')),
      't=1797906600,v1=' +
        // printf '1797906600.{"id":"1"}' | openssl dgst -sha256 -hmac whsec_example
        'a4df303e347ed86e54fe840d7c40e2bf3f1da9071209a9436e78967a39f615ea')
  })
})

describe('when a timer is due', () => {
  const next = (at: number, zone: string, after: string): string =>
    nextFireAt(at, zone, new Date(after)).toISOString()
  for (const [why, at, zone, after, want] of [
    ['later today', 150, 'UTC', '2026-06-01T01:00:00Z', '2026-06-01T02:30:00.000Z'],
    ['tomorrow, when it is that time now', 150, 'UTC', '2026-06-01T02:30:00Z', '2026-06-02T02:30:00.000Z'],
    ['summer in Berlin', 150, 'Europe/Berlin', '2026-06-01T12:00:00Z', '2026-06-02T00:30:00.000Z'],
    ['winter in Berlin', 150, 'Europe/Berlin', '2026-12-01T12:00:00Z', '2026-12-02T01:30:00.000Z'],
    ['a day the clock skips 02:30', 150, 'Europe/Berlin', '2026-03-28T12:00:00Z', '2026-03-29T01:30:00.000Z'],
    ['the day after that', 150, 'Europe/Berlin', '2026-03-29T01:30:00Z', '2026-03-30T00:30:00.000Z'],
    ['a day 02:30 comes twice, the first', 150, 'Europe/Berlin', '2026-10-24T12:00:00Z', '2026-10-25T00:30:00.000Z'],
    ['and not the second', 150, 'Europe/Berlin', '2026-10-25T00:30:00Z', '2026-10-26T01:30:00.000Z'],
    ['a skipped hour in New York', 150, 'America/New_York', '2026-03-08T00:00:00Z', '2026-03-08T07:30:00.000Z'],
    ['midnight ahead of UTC', 0, 'Pacific/Auckland', '2026-06-01T13:00:00Z', '2026-06-02T12:00:00.000Z'],
    ['half an hour zones', 0, 'Asia/Kolkata', '2026-06-01T18:29:00Z', '2026-06-01T18:30:00.000Z'],
  ] as const) {
    it(why, () => assert.equal(next(at, zone, after), want))
  }
  it('knows a time zone from something else', () => {
    assert.equal(canonicalTimeZone('EUROPE/berlin'), 'Europe/Berlin')
    assert.equal(canonicalTimeZone('UTC'), 'UTC')
    for (const bad of ['', 'Mars/Base', '+02:00', 'Europe/Berlin; DROP', 'E'.repeat(65)]) {
      assert.equal(canonicalTimeZone(bad), null, bad)
    }
  })
  it('a thousand spellings of one time zone are kept once', () => {
    const letters = [...'Pacific/Chatham']
    const spellings = new Set(Array.from({ length: 1000 }, (_, n) =>
      letters.map((c, i) => ((n >> ((i < 7 ? i : i - 1) % 10)) & 1 ? c.toUpperCase() : c.toLowerCase())).join('')))
    assert.ok(spellings.size > 900)
    const before = formats.size
    for (const zone of spellings) {
      assert.equal(canonicalTimeZone(zone), 'Pacific/Chatham')
      nextFireAt(0, zone, new Date('2026-06-01T00:00:00Z'))
    }
    assert.equal(formats.size, before + 1)
  })
})

describe('the text of a message', () => {
  const body: AlertBody = {
    type: 'checks.changed', repository: 'acme/app', branch: 'main',
    started_failing: [{ kind: 'workflow', project: null, name: '<!channel> & co', detail: null, since: '2026-06-01T02:41:00.000Z' }],
    still_failing: [], good_again: [], url: 'https://app.test/runs',
  }
  it('a workflow name cannot call a Slack channel', () => {
    const text = (JSON.parse(slackPayload(body)) as { text: string }).text
    assert.doesNotMatch(text, /<!channel>/)
    assert.match(text, /&lt;!channel&gt; &amp; co/)
    assert.match(text, /<https:\/\/app\.test\/runs\|Open in Antifailure>/)
  })
  it('a workflow name cannot add a header or a tag to a mail', () => {
    const mail = mailMessage('a@example.test', {
      ...body, started_failing: [{ ...body.started_failing[0]!, name: 'x\r\nBcc: b@example.test <img src=x>' }],
    })
    assert.doesNotMatch(mail.subject, /[\r\n]/)
    assert.doesNotMatch(mail.html, /<img/)
  })
})
