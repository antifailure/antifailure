// Which network addresses a message may be sent to.
//
// The address of a webhook is typed by a customer and called by this server, so
// without a rule it is a way to make this server ask its own network a
// question: the cloud's metadata service, a database, this process's own port.
//
// The rule is about the address a connection is opened to and not about the name.
// A name can be public today and private a second later, so a check of the name
// followed by a connection to the name is two lookups and the second one is the
// attacker's. send.ts resolves once, asks this file about every answer, and hands
// the connection the address that was checked.

import { BlockList, isIP } from 'node:net'

const refused = new BlockList()
for (const [net, bits] of [
  ['0.0.0.0', 8],
  ['10.0.0.0', 8],
  ['100.64.0.0', 10],
  ['127.0.0.0', 8],
  ['169.254.0.0', 16],
  ['172.16.0.0', 12],
  ['192.0.0.0', 24],
  ['192.0.2.0', 24],
  ['192.88.99.0', 24],
  ['192.168.0.0', 16],
  ['198.18.0.0', 15],
  ['198.51.100.0', 24],
  ['203.0.113.0', 24],
  // Multicast, reserved and broadcast.
  ['224.0.0.0', 3],
  // Azure's own agent and DNS. A public number that only answers inside Azure,
  // which is where the hosted service runs.
  ['168.63.129.16', 32],
] as const) refused.addSubnet(net, bits, 'ipv4')

// Of IPv6 only the global range is allowed, so everything that is not listed is
// refused: loopback, link local, unique local, and an IPv4 address in any of the
// forms that wrap one. These are the parts of the global range that are special.
const global6 = new BlockList()
global6.addSubnet('2000::', 3, 'ipv6')
for (const [net, bits] of [
  // Protocol assignments, which include Teredo.
  ['2001::', 23],
  ['2001:db8::', 32],
  // 6to4, which carries an IPv4 address of anybody's choice.
  ['2002::', 16],
  ['3fff::', 20],
] as const) refused.addSubnet(net, bits, 'ipv6')

/** Whether a message may be sent to this address. False for anything that is not
 *  an address at all. */
export function isPublicAddress(address: string): boolean {
  switch (isIP(address)) {
    case 4:
      return !refused.check(address, 'ipv4')
    case 6:
      // A zone names an interface of this machine.
      if (address.includes('%')) return false
      return global6.check(address, 'ipv6') && !refused.check(address, 'ipv6')
    default:
      return false
  }
}

/** An address this product will not send to, in words for the person who typed
 *  it. */
export class AddressRefused extends Error {}

const SLACK_HOSTS = new Set(['hooks.slack.com', 'hooks.slack-gov.com'])

/**
 * Reads the address of a webhook, or refuses it.
 *
 * What can be known without a lookup is refused here, so that a person hears it
 * when they press Save. The rest is refused by send.ts at every send.
 */
export function readWebhookAddress(kind: 'slack' | 'webhook', raw: string): URL {
  let url: URL
  try {
    // The parser turns every spelling of an IPv4 address, such as 0x7f.1 or
    // 2130706433, into the ordinary one, so the check below sees one form.
    url = new URL(raw.trim())
  } catch {
    throw new AddressRefused('This is not a web address. It has to start with https://.')
  }
  if (url.protocol !== 'https:') {
    throw new AddressRefused('The address has to start with https://.')
  }
  if (url.username !== '' || url.password !== '') {
    throw new AddressRefused('The address has a user name or a password in it. Remove them.')
  }
  const host = hostOf(url)
  if (kind === 'slack' && (!SLACK_HOSTS.has(host) || url.port !== '' || !url.pathname.startsWith('/services/'))) {
    throw new AddressRefused(
      'This is not the address of a Slack incoming webhook. It starts with https://hooks.slack.com/services/.')
  }
  if (host === 'localhost' || host.endsWith('.localhost') || (isIP(host) !== 0 && !isPublicAddress(host))) {
    throw new AddressRefused('This address is inside a private network, and messages are sent only to public ones.')
  }
  return url
}

/** The host without the brackets an IPv6 address has in a URL, and without the
 *  dot that ends a full name. */
export function hostOf(url: URL): string {
  return url.hostname.replace(/^\[(.*)\]$/, '$1').replace(/\.$/, '')
}
