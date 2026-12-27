// A watcher that stops reading costs the run frames, never memory.
//
// A socket's write never refuses: whatever the reader has not taken is kept
// in the runner's memory. A frame is a whole window as a JPEG, sampled every
// 800 ms per agent, so a watcher that stalled made the runner hold every
// frame of the rest of the run. These tests stand in for that watcher with a
// server that accepts the connection and does not read until told to.

import { test } from 'node:test';
import assert from 'node:assert/strict';
import { createServer, type Socket } from 'node:net';
import { liveAddress } from './live_collector.ts';
import {
  socketSink, decode, FRAME_BACKLOG_BYTES, EVENT_BACKLOG_BYTES, type LiveEvent,
} from '../src/live.ts';

/** A watcher that accepts and does not read until `resume` is called, and
 *  then reads everything that was kept for it. */
async function stalledWatcher() {
  const path = liveAddress('af-live-stall');
  let buffer = '';
  let peer: Socket | undefined;
  let connected!: () => void;
  const ready = new Promise<void>((resolve) => { connected = resolve; });
  const server = createServer((socket) => {
    peer = socket;
    socket.pause();
    socket.setEncoding('utf8');
    socket.on('data', (chunk) => { buffer += chunk; });
    connected();
  });
  await new Promise<void>((resolve) => server.listen(path, resolve));
  return {
    path,
    ready,
    resume: () => peer?.resume(),
    events: () => buffer.split('\n').map(decode).filter((e): e is LiveEvent => !!e),
    close: () => new Promise<void>((resolve) => { peer?.destroy(); server.close(() => resolve()); }),
  };
}

async function until(predicate: () => boolean, budgetMs = 5_000): Promise<void> {
  const deadline = Date.now() + budgetMs;
  while (!predicate() && Date.now() < deadline) await new Promise((r) => setTimeout(r, 20));
}

const FRAME = 'A'.repeat(150_000); // about what one window JPEG is in base64

test('frames sent to a watcher that stopped reading are dropped past the bound', async () => {
  const watcher = await stalledWatcher();
  const sink = socketSink(watcher.path);
  try {
    await watcher.ready;
    sink.hello('stalled');
    sink.agent({ id: 'a', surface: 'web' }, 'live');
    const sent = 400; // 60 MB of frames: all of it was held before
    for (let i = 0; i < sent; i++) sink.frame('a', { mime: 'image/jpeg', w: 1, h: 1, b64: FRAME });
    sink.agent({ id: 'a', surface: 'web' }, 'ended', 'pass');
    sink.done({ passed: 1, failed: 0, flaky: 0, blocked: 0, unverified: 0 });

    watcher.resume();
    await until(() => watcher.events().some((e) => e.t === 'done'));
    const events = watcher.events();
    const frames = events.filter((e) => e.t === 'frame').length;
    // What was held is the bound plus what the kernel took before the
    // reader stopped, never the whole run.
    assert.ok(frames > 0, 'no frame was sent at all');
    assert.ok(frames * FRAME.length < FRAME_BACKLOG_BYTES * 3, `${frames} frames were held for a watcher that was not reading`);
    assert.ok(frames < sent);
    // Every lifecycle event is kept, so a watcher that catches up knows the
    // state of every agent and the result.
    assert.deepEqual(events.filter((e) => e.t !== 'frame').map((e) => e.t), ['hello', 'agent', 'agent', 'done']);
  } finally {
    await sink.close();
    await watcher.close();
  }
});

test('steps are kept far longer than frames, and dropped only past their own bound', async () => {
  const watcher = await stalledWatcher();
  const sink = socketSink(watcher.path);
  try {
    await watcher.ready;
    const line = 'x'.repeat(100_000);
    const sent = Math.ceil((EVENT_BACKLOG_BYTES * 2) / line.length);
    for (let i = 0; i < sent; i++) sink.step('a', { text: line });
    sink.done({ passed: 0, failed: 0, flaky: 0, blocked: 1, unverified: 0 });
    watcher.resume();
    await until(() => watcher.events().some((e) => e.t === 'done'), 10_000);
    const steps = watcher.events().filter((e) => e.t === 'step').length;
    assert.ok(steps * line.length >= EVENT_BACKLOG_BYTES, `only ${steps} steps were kept, fewer than the bound allows`);
    assert.ok(steps < sent, 'every step was held for a watcher that was not reading');
  } finally {
    await sink.close();
    await watcher.close();
  }
});

test('frames sent before the connection is up are bounded the same way', async () => {
  const watcher = await stalledWatcher();
  // Sent in the same tick the sink is created, so none can have been written.
  const sink = socketSink(watcher.path);
  try {
    sink.hello('early');
    for (let i = 0; i < 200; i++) sink.frame('a', { mime: 'image/jpeg', w: 1, h: 1, b64: FRAME });
    sink.done({ passed: 1, failed: 0, flaky: 0, blocked: 0, unverified: 0 });
    await watcher.ready;
    watcher.resume();
    await until(() => watcher.events().some((e) => e.t === 'done'));
    const frames = watcher.events().filter((e) => e.t === 'frame').length;
    assert.ok(frames * FRAME.length <= FRAME_BACKLOG_BYTES + FRAME.length * 2, `${frames} frames were queued before the connection`);
    assert.equal(watcher.events()[0]!.t, 'hello');
  } finally {
    await sink.close();
    await watcher.close();
  }
});

test('a watcher that keeps up loses nothing', async () => {
  const watcher = await stalledWatcher();
  const sink = socketSink(watcher.path);
  try {
    await watcher.ready;
    watcher.resume();
    for (let i = 0; i < 20; i++) {
      sink.frame('a', { mime: 'image/jpeg', w: 1, h: 1, b64: FRAME });
      // Paced the way the frame pump paces itself, so the reader keeps up.
      await new Promise((r) => setTimeout(r, 5));
    }
    sink.done({ passed: 1, failed: 0, flaky: 0, blocked: 0, unverified: 0 });
    await until(() => watcher.events().some((e) => e.t === 'done'));
    assert.equal(watcher.events().filter((e) => e.t === 'frame').length, 20);
  } finally {
    await sink.close();
    await watcher.close();
  }
});
