import { readFileSync } from "node:fs";
import { describe, test } from "node:test";
import assert from "node:assert/strict";

import { SEND_FAILED, UNREACHABLE, sendFailure } from "./signin-errors.ts";
import { ApiError, readError } from "./wire.ts";

describe("from the control plane's refusal to the sentence on the form", () => {
  // The JSON branch of tooMany() in web/apps/api/src/server.ts, byte for byte.
  const limited = (headers: Record<string, string>, body: string) =>
    new Response(body, { status: 429, headers: { "content-type": "application/json", ...headers } });

  test("the rate limiter's 429 says the wait it carried", async () => {
    const error = await readError(
      limited({ "retry-after": "7" }, JSON.stringify({ error: "Too many attempts. Try again shortly.", retryAfterSeconds: 7 })),
    );
    assert.equal(error.retryAfterSeconds, 7);
    assert.deepEqual(sendFailure(error), {
      message: "Too many sign-in requests from this network. Wait about 7 seconds and send again.",
      waitSeconds: 7,
    });
  });

  test("a 429 from a proxy with only the header still says the wait", async () => {
    const error = await readError(limited({ "retry-after": "12", "content-type": "text/html" }, "<html>slow down</html>"));
    assert.equal(sendFailure(error).waitSeconds, 12);
  });

  test("a retry-after on anything but a 429 is not read as a rate limit", async () => {
    const error = await readError(new Response("{}", { status: 503, headers: { "retry-after": "30" } }));
    assert.equal(error.retryAfterSeconds, null);
    assert.deepEqual(sendFailure(error), { message: SEND_FAILED, waitSeconds: 0 });
  });
});

describe("what the email sign-in form says when no link was sent", () => {
  test("a rate limit says how long to wait and holds Send for that long", () => {
    const failure = sendFailure(new ApiError("Too many attempts. Try again shortly.", 429, "UNKNOWN", null, 7));
    assert.deepEqual(failure, {
      message: "Too many sign-in requests from this network. Wait about 7 seconds and send again.",
      waitSeconds: 7,
    });
  });

  test("one second is one second", () => {
    assert.match(sendFailure(new ApiError("x", 429, "UNKNOWN", null, 1)).message, /about 1 second and/);
  });

  test("a rate limit with no wait still says to wait, and does not invent a hold", () => {
    const failure = sendFailure(new ApiError("Too many attempts.", 429, "UNKNOWN"));
    assert.equal(failure.message, "Too many sign-in requests from this network. Wait a minute and send again.");
    assert.equal(failure.waitSeconds, 0);
  });

  test("a nonsense wait does not disable the button for the rest of the day", () => {
    assert.equal(sendFailure(new ApiError("x", 429, "UNKNOWN", null, 86_400)).waitSeconds, 3600);
  });

  test("a control plane that could not be reached says so", () => {
    assert.deepEqual(sendFailure(new ApiError("The control plane could not be reached.", 0, "NETWORK")), {
      message: UNREACHABLE,
      waitSeconds: 0,
    });
    // What fetch itself rejects with when the request never left.
    assert.equal(sendFailure(new TypeError("Failed to fetch")).message, UNREACHABLE);
  });

  test("anything else keeps the sentence it always had", () => {
    assert.deepEqual(sendFailure(new ApiError("Could not send a link just now. Try again.", 503, "UNKNOWN")), {
      message: SEND_FAILED,
      waitSeconds: 0,
    });
    assert.equal(sendFailure(new SyntaxError("Unexpected token")).message, SEND_FAILED);
    assert.equal(sendFailure(undefined).message, SEND_FAILED);
  });

  test("no sentence names or echoes the address", () => {
    for (const error of [
      new ApiError("someone@example.com", 429, "UNKNOWN", null, 3),
      new ApiError("someone@example.com", 0, "NETWORK"),
      new ApiError("someone@example.com", 503, "UNKNOWN"),
    ]) {
      assert.doesNotMatch(sendFailure(error).message, /@|account/);
    }
  });
});

describe("the email sign-in form", () => {
  const source = readFileSync(new URL("../components/Shell.tsx", import.meta.url), "utf8");

  test("chooses its failure sentence here and holds Send while told to wait", () => {
    assert.ok(source.includes("sendFailure(e)"));
    assert.ok(source.includes('disabled={email.trim() === "" || wait > 0}'));
  });

  test("the Check your mail screen offers a way back to the field", () => {
    assert.ok(source.includes("Use a different address"));
    assert.ok(source.includes("ref={field}"));
    assert.ok(source.includes("field.current?.focus()"));
  });
});
