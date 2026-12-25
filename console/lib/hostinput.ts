/**
 * What somebody typed into a Host field on the network page, read the way
 * they meant it.
 *
 * Both Host fields used to pass the text straight through. The policy engine
 * only lowercases a host and trims a trailing dot, so a URL pasted from the
 * application's code was looked up as a host named
 * "https://api.stripe.com/v1/charges". No rule matches a host of that name,
 * and Explain answered "block, add an egress rule" about a request the policy
 * already allowed. Propose was worse: api.stripe.com/v1 compiles as an exact
 * host that no request can ever have, so it went into the approval queue and,
 * once approved, sat in the effective policy enforcing nothing.
 *
 * Nothing here decides anything about policy. It splits text into the parts
 * the engine already takes, and refuses text that is not a host at all. The
 * engine, its defaults and the approval gate are not touched.
 */

/** A request as the explain query takes it. */
export interface RequestInput {
  host: string;
  port?: number;
  path?: string;
  tls?: boolean;
  /** Whether anything other than a bare host was typed, so the page can say
   *  how it read the text. */
  read: boolean;
}

export type Read<T> = { ok: true; value: T } | { ok: false; error: string };

export const HOST_ONLY = "Enter the host only, like api.stripe.com.";

/** Schemes whose TLS is known from the scheme itself. */
const SCHEMES: Record<string, boolean> = {
  http: false,
  https: true,
  ws: false,
  wss: true,
};

interface Parts {
  scheme?: string;
  /** host[:port] as typed, brackets kept. */
  authority: string;
  host: string;
  port?: number;
  /** Everything from the first slash, without a query or fragment. */
  path?: string;
  /** Everything after the authority, exactly as typed. */
  tail: string;
}

function split(typed: string): Read<Parts> {
  const text = typed.trim();
  if (text === "") return { ok: false, error: HOST_ONLY };
  if (/\s/.test(text)) {
    return { ok: false, error: `${HOST_ONLY} A host has no spaces in it.` };
  }

  let rest = text;
  let scheme: string | undefined;
  const m = /^([a-z][a-z0-9+.-]*):\/\//i.exec(text);
  if (m) {
    scheme = m[1]!.toLowerCase();
    if (!(scheme in SCHEMES)) {
      return { ok: false, error: `${HOST_ONLY} The proxy sees HTTP and HTTPS, and ${scheme}:// is neither.` };
    }
    rest = text.slice(m[0].length);
  }

  const end = rest.search(/[/?#]/);
  const authority = end < 0 ? rest : rest.slice(0, end);
  const tail = end < 0 ? "" : rest.slice(end);
  const path = tail === "" ? undefined : (/^[^?#]*/.exec(tail)![0] || "/");

  // A login in front of the host is never echoed, because the part before the
  // @ is usually a password.
  if (authority.includes("@")) {
    return {
      ok: false,
      error: `${HOST_ONLY} What was entered carries a login, and a rule names a host rather than a login.`,
    };
  }
  if (authority === "") return { ok: false, error: HOST_ONLY };

  // host:port, the way the engine splits it: one colon outside brackets is a
  // port, and a bare IPv6 address has several and no port.
  let host = authority;
  let port: number | undefined;
  const bracketed = /^\[([^\]]+)\](?::([0-9]+))?$/.exec(authority);
  if (bracketed) {
    host = bracketed[1]!;
    if (bracketed[2] !== undefined) port = Number(bracketed[2]);
  } else if (authority.startsWith("[")) {
    // An opening bracket without "]" or "]:digits" after the address is no
    // host a request has, and the engine would keep it as an exact host.
    return { ok: false, error: `${HOST_ONLY} An address in brackets takes only a port, as a number from 1 to 65535.` };
  } else if (authority.split(":").length === 2) {
    const [h, p] = authority.split(":") as [string, string];
    if (!/^[0-9]+$/.test(p) || Number(p) < 1 || Number(p) > 65535) {
      return { ok: false, error: `${HOST_ONLY} The port after it is not a number from 1 to 65535.` };
    }
    host = h;
    port = Number(p);
  }
  if (port !== undefined && (port < 1 || port > 65535)) {
    return { ok: false, error: `${HOST_ONLY} The port after it is not a number from 1 to 65535.` };
  }
  if (host === "") return { ok: false, error: HOST_ONLY };

  return { ok: true, value: { scheme, authority, host, port, path, tail } };
}

/**
 * Reads the Host field of Explain.
 *
 * A pasted URL fills in the port, the path and whether the request is over
 * TLS, which is what the engine needs to answer about the request the
 * application actually makes. A path typed here wins over the Path field,
 * because it was typed later and on purpose, and the page says so.
 */
export function readRequest(typed: string): Read<RequestInput> {
  const r = split(typed);
  if (!r.ok) return r;
  const { scheme, host, port, path } = r.value;
  const value: RequestInput = {
    host,
    read: scheme !== undefined || port !== undefined || path !== undefined,
  };
  if (port !== undefined) value.port = port;
  if (path !== undefined) value.path = path;
  if (scheme !== undefined) value.tls = SCHEMES[scheme];
  return { ok: true, value };
}

/**
 * Reads the Host field of Propose.
 *
 * A rule names a host and, if it wants, a port. A path after the host is
 * refused rather than dropped: dropping it would propose a rule for the whole
 * host when somebody meant one path, which is wider than what they asked for.
 * A scheme is only stripped, since https:// in front of a host adds nothing a
 * rule can say. The port is kept exactly as typed and never inferred from the
 * scheme.
 */
export function readRuleHost(typed: string): Read<string> {
  const r = split(typed);
  if (!r.ok) return r;
  const { authority, host, port, path, tail } = r.value;
  if (tail !== "" && tail !== "/") {
    // Only the path is repeated back. A query or a fragment is where a pasted
    // URL carries a token or an API key, so it is named and never quoted.
    const what =
      path !== undefined && path !== "/" ? path : tail.includes("?") ? "a query" : "a fragment";
    return {
      ok: false,
      error: `${HOST_ONLY} A rule names a host, so ${what} after it cannot go here.`,
    };
  }
  // A bracketed address with no port is written bare, which is the form the
  // engine reads as an address. In brackets it would be an exact host that no
  // request has.
  return { ok: true, value: port === undefined ? host : authority };
}
