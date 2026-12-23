// What an application said when it could not serve a request, in words that are
// known to be safe.
//
// An error quotes whatever it was given: the row a database refused, the name in
// a form, the address of a customer. Taking such values out needs a pattern for
// every way there is to quote one, and the next database words it differently.
// So nothing is taken out here. Nothing the application wrote is let in: what is
// kept is a word from a list in this file, or a host the manifest names.
// The whole text is in the logs, and the finding says so.

import { createHmac } from 'node:crypto';

/** CODES are what systems and frameworks call an error. */
const CODES = [
  'ECONNREFUSED', 'ECONNRESET', 'ECONNABORTED', 'ETIMEDOUT', 'ESOCKETTIMEDOUT', 'ENOTFOUND', 'EAI_AGAIN', 'EPIPE', 'EHOSTUNREACH', 'ENETUNREACH', 'EADDRINUSE', 'EACCES', 'EPERM', 'ENOENT', 'ENOSPC', 'EMFILE',
  'UND_ERR_CONNECT_TIMEOUT', 'UND_ERR_HEADERS_TIMEOUT', 'UND_ERR_SOCKET', 'CERT_HAS_EXPIRED', 'DEPTH_ZERO_SELF_SIGNED_CERT',
  'INTERNAL_SERVER_ERROR', 'BAD_GATEWAY', 'SERVICE_UNAVAILABLE', 'GATEWAY_TIMEOUT', 'TIMEOUT', 'TOO_MANY_REQUESTS', 'UNAUTHORIZED', 'FORBIDDEN', 'NOT_FOUND', 'CONFLICT', 'BAD_REQUEST', 'PRECONDITION_FAILED', 'NOT_IMPLEMENTED',
  'TypeError', 'ReferenceError', 'RangeError', 'SyntaxError', 'AggregateError', 'AbortError', 'TimeoutError', 'FetchError', 'DatabaseError', 'ZodError', 'ValidationError', 'PrismaClientKnownRequestError', 'PrismaClientInitializationError', 'IntegrityError', 'OperationalError', 'KeyError', 'ValueError', 'AttributeError', 'NullPointerException',
] as const;

/** SQLSTATES are the codes a database gives, as a query meets them. */
const SQLSTATES = ['08001', '08003', '08006', '22001', '22003', '22007', '22012', '22P02', '23502', '23503', '23505', '23514', '23P01', '25006', '40001', '40P01', '42501', '42601', '42703', '42883', '42P01', '53100', '53200', '53300', '55P03', '57014', '57P01', '57P03', 'XX000'] as const;

/** SERVICES are others an application leans on, by the name it would use. */
const SERVICES = ['GitHub', 'GitLab', 'Stripe', 'PayPal', 'Slack', 'Discord', 'OpenAI', 'Anthropic', 'Resend', 'SendGrid', 'Mailgun', 'Postmark', 'Twilio', 'Auth0', 'Okta', 'Clerk', 'Supabase', 'Firebase', 'Cloudflare', 'Shopify', 'HubSpot', 'Salesforce', 'Algolia', 'Sentry', 'Segment', 'PostHog', 'Redis', 'Postgres', 'MySQL', 'MongoDB'] as const;

/** PHRASES say what kind of trouble it was, each in one fixed wording. */
const PHRASES: readonly (readonly [RegExp, string])[] = [
  [/\b(?:did(?: not|n.t) (?:answer|respond)|no (?:answer|response))\b/i, 'did not answer'],
  [/\btim(?:ed|e|ing)[ -]?out\b/i, 'timed out'],
  [/\b(?:connection|connect)\b.{0,20}\brefused\b/i, 'connection refused'],
  [/\b(?:could not|couldn.t|cannot|can.t|unable to) (?:be )?(?:reach|connect)|\bunreachable\b/i, 'could not be reached'],
  [/\b(?:temporarily )?unavailable\b/i, 'unavailable'],
  [/\brate limit|\btoo many requests\b/i, 'rate limited'],
  [/\bnot-null constraint\b/i, 'a required value was missing'],
  [/\bcheck constraint\b/i, 'a check in the database refused it'],
  [/\bunique constraint\b|\bduplicate key\b/i, 'a duplicate'],
  [/\bforeign key constraint\b/i, 'something it refers to is missing'],
  [/\b(?:relation|column|table|function)\b.{0,80}\bdoes not exist\b/i, 'the database has no such thing'],
  [/\bpermission denied\b/i, 'permission denied'],
  [/\binvalid input syntax\b/i, 'a value of the wrong type'],
];

/** whole is a word standing by itself, and not a piece of a longer one. */
const whole = (word: string, text: string, flags = '') => new RegExp(`(?<![\\w.@-])${word.replace(/[.*+?^${}()|[\]\\]/g, '\\$&')}(?![\\w@-]|\\.\\w)`, flags).test(text);

/** plain is a text on one line. Read as it was sent, a new line inside JSON is a
 *  backslash and a letter, and the letter would stick to the word after it. */
const plain = (body: string) => body.slice(0, 20_000).replace(/\\[nrt]|\s/g, ' ').replace(/ {2,}/g, ' ');

/** safeWords is everything in an answer that is on a list, and nothing else. It
 *  is undefined when there is none, and for a page of HTML, which is no message. */
export function safeWords(body: string, hosts: readonly string[] = []): string | undefined {
  if (/^\s*</.test(body)) return undefined;
  const text = plain(body);
  const words = [
    ...hosts.filter((h) => whole(h, text, 'i')),
    ...SERVICES.filter((s) => whole(s, text)),
    ...CODES.filter((c) => whole(c, text)),
    // Five figures by themselves, or after the word code, could be a postcode.
    ...SQLSTATES.filter((c) => new RegExp(`(?:SQLSTATE|"code")["\\s:=([]{0,5}${c}\\b`, 'i').test(text)).map((c) => `SQLSTATE ${c}`),
    ...PHRASES.filter(([like]) => like.test(text)).map(([, phrase]) => phrase),
  ];
  return words.length > 0 ? [...new Set(words)].join(', ').slice(0, 200) : undefined;
}

const HOST = /(?<![\w.@-])(?:[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z][a-z0-9-]{1,62}(?![\w@-]|\.\w)/gi;

/** hostHashes lets the engine ask whether an error names a host it knows without
 *  the error's words ever leaving here. Each piece that looks like a host name is
 *  hashed with a key made for this run alone, so nobody else can ask. An email
 *  address is taken out whole beforehand, because its pieces look like hosts. */
export function hostHashes(body: string, key: string | undefined): readonly string[] {
  if (!key || /^\s*</.test(body)) return [];
  const text = plain(body).replace(/[^\s@<>"'(),;:=]+@[^\s@<>"'(),;:=/]+/g, ' ');
  return [...new Set((text.match(HOST) ?? []).map((h) => h.toLowerCase()))].slice(0, 10).map((h) => createHmac('sha256', key).update(h).digest('hex'));
}
