import assert from "node:assert/strict";
import { test } from "node:test";
import { normaliseDeviceCode, requestForCode } from "./device.ts";

const request = { userCode: "ABCD-1234", clientLabel: "af on laptop" };

test("a request is offered for the code it was looked up by", () => {
  assert.equal(requestForCode(request, "ABCD1234"), request);
  assert.equal(requestForCode(request, "abcd-1234"), request, "case and the dash are how people type it");
});

test("a request is not offered once the field holds another code", () => {
  // The link looked up ABCD-1234, the reader corrected the field to the code
  // their terminal printed and pressed Approve without looking it up again.
  assert.equal(requestForCode(request, "WXYZ5678"), null, "Approve would grant the request for the code no longer on screen");
});

test("a request is not offered while the field holds part of a code", () => {
  assert.equal(requestForCode(request, "ABCD123"), null);
  assert.equal(requestForCode(request, ""), null);
});

test("nothing looked up is nothing offered", () => {
  assert.equal(requestForCode(null, "ABCD1234"), null);
});

test("the field keeps eight letters and digits and drops the rest", () => {
  assert.equal(normaliseDeviceCode(" abcd-1234 "), "ABCD1234");
  assert.equal(normaliseDeviceCode("ABCD12345678"), "ABCD1234");
});
