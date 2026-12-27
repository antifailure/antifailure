import assert from "node:assert/strict";
import { test } from "node:test";
import { clock, momentOf, noteOf, startOf } from "./watch-moment.ts";

const FILE = "0b9f6a52-1111-4222-8333-444455556666";
const of = (query: string) => momentOf(new URLSearchParams(query));

test("a link names a file and a second, and only a second that is one", () => {
  assert.deepEqual(of(`run=r&file=${FILE}&at=12.5`), { file: FILE, at: 12.5 });
  assert.deepEqual(of(`file=${FILE}&at=0`), { file: FILE, at: 0 });
  for (const at of ["", "&at=", "&at=-3", "&at=1e9", "&at=NaN", "&at=12abc", "&at=999999"]) {
    assert.deepEqual(of(`file=${FILE}${at}`), { file: FILE, at: null }, at);
  }
  for (const query of ["", "at=12", "file=&at=1", "file=../../auth/session&at=1", `file=${FILE}/x`]) assert.equal(of(query), null, query);
});

test("the video starts before the second, and never outside itself", () => {
  assert.equal(startOf(12.5, 30), 9.5);
  assert.equal(startOf(1, 30), 0);
  assert.equal(startOf(null, 30), 0);
  assert.equal(startOf(90, 30), 29);
  assert.equal(startOf(12, Infinity), 9);
  assert.equal(startOf(12, 0.5), 0);
});

test("a second is written the way a player writes it", () => {
  assert.deepEqual([0, 9.9, 60, 725].map(clock), ["0:00", "0:09", "1:00", "12:05"]);
});

test("the player says the video starts before the step only when it does", () => {
  assert.equal(noteOf("pay", null), "pay");
  for (const at of [0, 1.4, 2.9]) {
    assert.equal(startOf(at, 30), 0);
    assert.equal(noteOf("pay", at), `pay. The last step happened at 0:0${Math.floor(at)}.`);
  }
  for (const at of [3, 12.5]) {
    assert.equal(startOf(at, 30), at - 3);
    assert.match(noteOf("pay", at), /The video starts 3 seconds before it\.$/);
  }
});
