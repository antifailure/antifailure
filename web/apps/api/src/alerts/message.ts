// What a message says.
//
// It carries names and times: the repository, the branch, the workflows and the
// rules that changed. It carries nothing the run read off a page, because a run
// drives a copy of the customer's data and a chat room is not where that belongs.
// The link goes to the run, where a person who may see it can.

import type { Message } from '../auth/mail.ts'

export interface Change {
  kind: 'workflow' | 'rule' | 'run'
  /** The project a workflow is of, when the repository has more than one. */
  project: string | null
  /** The name in the manifest. Null for the run as a whole. */
  name: string | null
  /** For the run as a whole, what went wrong with it, as one sentence. */
  detail: string | null
  /** When it began to fail. */
  since: string
}

export interface AlertBody {
  type: 'checks.changed' | 'test'
  repository: string
  branch: string
  started_failing: Change[]
  still_failing: Change[]
  good_again: Change[]
  /** Where to look. Null on an installation that does not know its own address. */
  url: string | null
}

function nameOf(change: Change): string {
  if (change.kind === 'run') return 'the run itself'
  const name = change.name ?? change.kind
  return change.project ? `${name} of ${change.project}` : name
}

function names(changes: Change[]): string {
  const shown = changes.slice(0, 3).map(nameOf).join(', ')
  return changes.length > 3 ? `${shown} and ${changes.length - 3} more` : shown
}

export function headline(body: AlertBody): string {
  const where = `${body.repository}, ${body.branch}`
  if (body.type === 'test') return `${where}: this is a test message`
  if (body.started_failing.length > 0) return `${where}: ${names(body.started_failing)} failed`
  // Never that everything is. Something can be failing that this address was not
  // told about, because it failed before the address was added.
  return `${where}: ${names(body.good_again)} good again`
}

/** One line for each thing, for the two forms a person reads. */
export function lines(body: AlertBody): string[] {
  if (body.type === 'test') {
    return ['Somebody pressed Send a test in Antifailure. Results for this branch will arrive here.']
  }
  const at = (iso: string): string => `${iso.slice(0, 16).replace('T', ' ')} UTC`
  return [
    ...body.started_failing.map((c) =>
      c.detail ?? `Failed: ${nameOf(c)}, since ${at(c.since)}`),
    ...body.good_again.map((c) => `Good again: ${nameOf(c)}, it failed since ${at(c.since)}`),
    ...body.still_failing.map((c) => `Still failing: ${nameOf(c)}, since ${at(c.since)}`),
  ]
}

export function slackPayload(body: AlertBody): string {
  // The three characters Slack reads. Without this a workflow called <!channel>
  // would call everybody in the room.
  const plain = (s: string): string =>
    s.replace(/&/g, '&amp;').replace(/</g, '&lt;').replace(/>/g, '&gt;')
  const text = [plain(headline(body)), ...lines(body).map(plain)]
  if (body.url) text.push(`<${body.url}|Open in Antifailure>`)
  return JSON.stringify({ text: text.join('\n') })
}

export function webhookPayload(id: string, createdAt: Date, body: AlertBody): string {
  return JSON.stringify({ id, created_at: createdAt.toISOString(), ...body })
}

export function mailMessage(to: string, body: AlertBody): Message {
  const html = (s: string): string =>
    s.replace(/&/g, '&amp;').replace(/</g, '&lt;').replace(/>/g, '&gt;').replace(/"/g, '&quot;')
  const text = lines(body)
  return {
    to,
    subject: headline(body).replace(/[\r\n]+/g, ' ').slice(0, 200),
    text: [headline(body), '', ...text, ...(body.url ? ['', body.url] : [])].join('\n'),
    html: `<p>${html(headline(body))}</p><ul>${text.map((l) => `<li>${html(l)}</li>`).join('')}</ul>` +
      (body.url ? `<p><a href="${html(body.url)}">Open in Antifailure</a></p>` : ''),
  }
}
