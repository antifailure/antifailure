import assert from "node:assert/strict";
import { describe, it } from "node:test";

import { HOST_ONLY, readRequest, readRuleHost } from "./hostinput.ts";

function request(typed: string) {
  const r = readRequest(typed);
  assert.ok(r.ok, `${typed} was refused: ${r.ok ? "" : r.error}`);
  return r.value;
}

function refusal<T>(r: { ok: true; value: T } | { ok: false; error: string }, typed: string): string {
  assert.ok(!r.ok, `${typed} was accepted as ${JSON.stringify(r.ok ? r.value : null)}`);
  return r.error;
}

describe("a URL pasted into Explain is asked about as the request it names", () => {
  it("leaves a bare host as it was", () => {
    assert.deepEqual(request("api.stripe.com"), { host: "api.stripe.com", read: false });
    assert.deepEqual(request("  api.stripe.com  "), { host: "api.stripe.com", read: false });
    assert.deepEqual(request("*.stripe.com"), { host: "*.stripe.com", read: false });
  });

  it("reads the host, the path and TLS out of an https URL", () => {
    assert.deepEqual(request("https://api.stripe.com/v1/charges"), {
      host: "api.stripe.com",
      path: "/v1/charges",
      tls: true,
      read: true,
    });
  });

  it("reads plain http as not over TLS", () => {
    assert.deepEqual(request("http://example.test/health"), {
      host: "example.test",
      path: "/health",
      tls: false,
      read: true,
    });
    assert.equal(request("HTTPS://API.STRIPE.COM").tls, true);
  });

  it("drops the query and the fragment, which no rule matches on", () => {
    assert.equal(request("https://api.stripe.com/v1/charges?limit=3#top").path, "/v1/charges");
    assert.equal(request("https://api.stripe.com?limit=3").path, "/");
  });

  it("splits host:port, and keeps an explicit port next to a scheme", () => {
    assert.deepEqual(request("api.stripe.com:443"), { host: "api.stripe.com", port: 443, read: true });
    assert.deepEqual(request("https://api.stripe.com:8443/v1"), {
      host: "api.stripe.com",
      port: 8443,
      path: "/v1",
      tls: true,
      read: true,
    });
  });

  it("reads a path typed after a bare host", () => {
    assert.deepEqual(request("api.stripe.com/v1/charges"), {
      host: "api.stripe.com",
      path: "/v1/charges",
      read: true,
    });
    assert.equal(request("https://api.stripe.com/").path, "/");
  });

  it("takes an IPv6 address out of its brackets and leaves a bare one whole", () => {
    assert.deepEqual(request("http://[2001:db8::1]:8080/x"), {
      host: "2001:db8::1",
      port: 8080,
      path: "/x",
      tls: false,
      read: true,
    });
    assert.deepEqual(request("2001:db8::1"), { host: "2001:db8::1", read: false });
  });

  it("refuses spaces, a login, a bad port and a scheme the proxy does not see", () => {
    assert.match(refusal(readRequest("api stripe.com"), "a space"), /no spaces/);
    const login = refusal(readRequest("https://user:hunter2@api.example.test/"), "a login");
    assert.doesNotMatch(login, /hunter2/, "the refusal repeated the password");
    assert.match(refusal(readRequest("api.stripe.com:https"), "a named port"), /port/);
    assert.match(refusal(readRequest("api.stripe.com:70000"), "a large port"), /port/);
    assert.match(refusal(readRequest("ftp://files.example.test"), "ftp"), /ftp/);
    assert.equal(refusal(readRequest("   "), "nothing"), HOST_ONLY);
    assert.equal(refusal(readRequest("https:///v1"), "no host"), HOST_ONLY);
  });
});

/**
 * Every combination of the parts somebody pastes, rather than a sample.
 *
 * Exhaustive over a small grid instead of random, because the console has no
 * property testing library and a test with a real random source is not
 * repeatable. The grid covers each way the parts can be present or absent.
 */
describe("every combination of scheme, host, port and path reads back as its parts", () => {
  const schemes = [undefined, "http", "https", "HTTPS", "wss"];
  const hosts = ["api.stripe.com", "*.stripe.com", "10.0.0.1", "[2001:db8::1]", "Example.TEST."];
  const ports = [undefined, 1, 443, 65535];
  const paths = [undefined, "/", "/v1", "/v1/charges?limit=3", "/a#frag"];

  for (const scheme of schemes) {
    for (const host of hosts) {
      for (const port of ports) {
        for (const path of paths) {
          const authority = port === undefined ? host : `${host}:${port}`;
          const typed = `${scheme ? `${scheme}://` : ""}${authority}${path ?? ""}`;
          it(typed, () => {
            const bare = host.replace(/^\[(.*)\]$/, "$1");
            const r = request(typed);
            assert.equal(r.host, bare);
            assert.equal(r.port, port);
            assert.equal(r.path, path === undefined ? undefined : path.replace(/[?#].*$/, "") || "/");
            assert.equal(r.tls, scheme === undefined ? undefined : /s$/i.test(scheme));

            const rule = readRuleHost(typed);
            if (path === undefined || path === "/") {
              // Never wider than what was typed: the host and port come back
              // exactly, only the scheme and a lone slash are gone.
              assert.deepEqual(rule, { ok: true, value: port === undefined ? bare : authority });
            } else {
              assert.equal(rule.ok, false, `${typed} became the rule ${rule.ok ? rule.value : ""}`);
            }
          });
        }
      }
    }
  }
});

describe("Propose refuses a host no request can ever have", () => {
  it("passes a host, a wildcard, an address and host:port through as typed", () => {
    for (const host of ["api.stripe.com", "*.stripe.com", "*", "10.0.0.1", "api.stripe.com:443", "2001:db8::1", "[2001:db8::1]:443"]) {
      assert.deepEqual(readRuleHost(host), { ok: true, value: host });
    }
  });

  it("strips a pasted scheme and nothing else, and never adds a port", () => {
    assert.deepEqual(readRuleHost("https://api.stripe.com"), { ok: true, value: "api.stripe.com" });
    assert.deepEqual(readRuleHost("https://api.stripe.com/"), { ok: true, value: "api.stripe.com" });
    assert.deepEqual(readRuleHost("http://api.stripe.com:8080"), { ok: true, value: "api.stripe.com:8080" });
    assert.deepEqual(readRuleHost("https://*.stripe.com"), { ok: true, value: "*.stripe.com" });
  });

  it("writes a bracketed address with no port bare, the form the engine reads as an address", () => {
    assert.deepEqual(readRuleHost("[2001:db8::1]"), { ok: true, value: "2001:db8::1" });
  });

  it("refuses a bracketed address with an empty, named or trailing port, which no request has", () => {
    for (const typed of ["[2001:db8::1]:", "[2001:db8::1]:https", "[2001:db8::1]x", "[2001:db8::1"]) {
      assert.match(refusal(readRuleHost(typed), typed), /port|like api\.stripe\.com/);
      refusal(readRequest(typed), typed);
    }
  });

  it("refuses a path rather than dropping it, which would cover the whole host", () => {
    const err = refusal(readRuleHost("api.stripe.com/v1"), "a path");
    assert.match(err, /like api\.stripe\.com/);
    assert.match(err, /\/v1/);
    refusal(readRuleHost("https://api.stripe.com/v1/charges"), "a URL with a path");
    refusal(readRuleHost("api.stripe.com?x=1"), "a query");
  });

  it("names a query or a fragment in its refusal and never quotes one, since a token rides there", () => {
    // Built from parts so a secret scanner does not read the fixture as a key.
    const key = ["sk", "live", "51abc"].join("_");
    const withPath = refusal(readRuleHost(`https://api.stripe.com/v1/charges?key=${key}#tok_9`), "a path and a query");
    assert.match(withPath, /\/v1\/charges after it/);
    assert.ok(!withPath.includes(key), "the refusal repeated the key");
    assert.doesNotMatch(withPath, /tok_9|\?/);
    const query = refusal(readRuleHost(`api.stripe.com/?key=${key}`), "a query");
    assert.match(query, /a query after it/);
    assert.ok(!query.includes(key), "the refusal repeated the key");
    const fragment = refusal(readRuleHost("api.stripe.com#access_token=tok_9"), "a fragment");
    assert.match(fragment, /a fragment after it/);
    assert.doesNotMatch(fragment, /tok_9/);
  });

  it("refuses spaces and a login", () => {
    refusal(readRuleHost("api. stripe.com"), "a space");
    refusal(readRuleHost("user@api.example.test"), "a login");
  });
});
