// Whether a POST only asks for something.
//
// GraphQL sends a question and a change to one address with one method, so neither says
// which of the two a request was. The document in the body does.

/** The longest body that is read. */
const MAX_BODY = 1024 * 1024;

/** isGraphQLRead says that a request body holds GraphQL queries and nothing else.
 *
 * It answers no whenever it is not certain: a body that is no JSON, a stored query that is
 * only named by its hash, a document with a mutation beside the query, or one that
 * cannot be read to its end. A change taken for a question would be sent twice. */
export function isGraphQLRead(method: string, url: string, contentType: string | undefined, body: string | null): boolean {
  if (method !== 'POST' || body === null || body.length > MAX_BODY) return false;
  if (!/^application\/(?:graphql\+)?json\s*(?:;|$)/i.test(contentType ?? '')) return false;
  let sent: unknown;
  try {
    if (new URL(url).searchParams.has('query')) return false;
    sent = JSON.parse(body);
  } catch {
    return false;
  }
  const all: unknown[] = Array.isArray(sent) ? sent : [sent];
  return all.length > 0 && all.every((one) => typeof one === 'object' && one !== null
    && 'query' in one && typeof one.query === 'string' && onlyQueries(one.query));
}

/** onlyQueries reads a document definition by definition, without the strings and the
 *  comments, which may hold any word and any bracket. */
function onlyQueries(document: string): boolean {
  const text = document
    .replace(/"""(?:\\"""|[^"]|"(?!""))*"""|"(?:\\.|[^"\\\n])*"|#[^\n]*/g, (m) => (m.startsWith('#') ? ' ' : '0'));
  if (text.includes('"')) return false;
  let queries = 0;
  let head = '';
  const open: string[] = [];
  for (const c of text) {
    if (c === '{' && open.length === 0) {
      if (/^\s*(?:query\b.*)?$/s.test(head)) queries++;
      else if (!/^\s*fragment\s+\w+\s+on\s+\w+\b/.test(head)) return false;
    }
    if (open.length === 0) head += c;
    if ('{(['.includes(c)) open.push(c);
    else if ('})]'.includes(c)) {
      if (open.pop() !== { '}': '{', ')': '(', ']': '[' }[c]) return false;
      if (c === '}' && open.length === 0) head = '';
    }
  }
  return open.length === 0 && head.trim() === '' && queries > 0;
}
