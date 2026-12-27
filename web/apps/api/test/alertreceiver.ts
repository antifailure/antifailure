// A receiver on this machine, for the messages the alerts send.
//
// The real sender refuses this machine, which alerts-address.test.ts proves. So a
// suite that wants to see a message arrive hands `localSender` to the worker: the
// same code, with a name server that answers 127.0.0.1, a rule that allows it, and
// a certificate made for the test. boot.ts passes none of the three.

import { execFileSync } from 'node:child_process'
import { mkdtempSync, readFileSync, rmSync } from 'node:fs'
import { createServer, type Server } from 'node:https'
import type { IncomingHttpHeaders } from 'node:http'
import type { AddressInfo } from 'node:net'
import { tmpdir } from 'node:os'
import path from 'node:path'
import { createSender, type Sender, type SenderOptions } from '../src/alerts/send.ts'

export interface Received {
  path: string
  headers: IncomingHttpHeaders
  body: string
}

export interface Receiver {
  port: number
  received: Received[]
  /** What it answers. A number is a status, a string is where it redirects to. */
  answer: number | string | 'hang'
  /** How long it takes to answer. */
  delayMs: number
  localSender(options?: SenderOptions): Sender
  close(): Promise<void>
}

export const RECEIVER_HOST = 'receiver.test'

export async function startReceiver(): Promise<Receiver> {
  const dir = mkdtempSync(path.join(tmpdir(), 'af-receiver-'))
  const file = (name: string): string => path.join(dir, name)
  execFileSync('openssl', [
    'req', '-x509', '-newkey', 'rsa:2048', '-nodes', '-days', '2', '-subj', `/CN=${RECEIVER_HOST}`,
    '-addext', `subjectAltName=DNS:${RECEIVER_HOST},DNS:hooks.slack.com`,
    '-keyout', file('key.pem'), '-out', file('cert.pem'),
  ], { stdio: 'pipe' })
  const key = readFileSync(file('key.pem'))
  const cert = readFileSync(file('cert.pem'), 'utf8')
  rmSync(dir, { recursive: true })

  const received: Received[] = []
  const server: Server = createServer({ key, cert }, (req, res) => {
    let body = ''
    req.on('data', (chunk) => { body += String(chunk) })
    req.on('end', () => {
      received.push({ path: req.url ?? '', headers: req.headers, body })
      if (receiver.answer === 'hang') return
      const answer = receiver.answer
      setTimeout(() => {
        if (typeof answer === 'string') res.writeHead(302, { location: answer }).end()
        else res.writeHead(answer).end('the receiver says something private')
      }, receiver.delayMs)
    })
  })
  await new Promise<void>((done) => server.listen(0, '127.0.0.1', done))
  const receiver: Receiver = {
    port: (server.address() as AddressInfo).port,
    received,
    answer: 200,
    delayMs: 0,
    localSender: (options = {}) => {
      const send = createSender({
        resolve: async () => ['127.0.0.1'], allowed: () => true, ca: cert, ...options,
      })
      // A Slack address has no port, so the port of this receiver is put in here.
      return ({ url, ...rest }) => {
        const to = new URL(url)
        if (to.port === '') to.port = String(receiver.port)
        return send({ url: to, ...rest })
      }
    },
    close: () => new Promise((done) => { server.close(() => done()); server.closeAllConnections() }),
  }
  return receiver
}
