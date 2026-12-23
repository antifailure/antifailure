// Reading a picture of the screen: whether anything changed, and whether words
// can be told from what is behind them. Only what both simulators and Chromium
// write is read, and anything else is refused rather than guessed at.

import { inflateSync } from 'node:zlib';
import type { Image, Rect } from './types.ts';

const CHANNELS: Readonly<Record<number, number>> = { 0: 1, 2: 3, 3: 1, 4: 2, 6: 4 };

export function decodePng(file: Uint8Array): Image {
  const b = Buffer.from(file.buffer, file.byteOffset, file.byteLength);
  if (b.length < 33 || b.readUInt32BE(0) !== 0x89504e47) throw new Error('not a PNG picture');
  const width = b.readUInt32BE(16); const height = b.readUInt32BE(20);
  const depth = b[24]!; const kind = b[25]!; const channels = CHANNELS[kind];
  if ((depth !== 8 && depth !== 16) || (depth === 16 && kind === 3) || channels === undefined || b[28] !== 0) throw new Error(`a PNG of depth ${depth} and kind ${kind} is not read here`);
  let palette: Buffer = Buffer.alloc(0); const data: Buffer[] = [];
  for (let at = 8; at + 8 <= b.length;) {
    const size = b.readUInt32BE(at); const name = b.toString('latin1', at + 4, at + 8);
    if (name === 'PLTE') palette = b.subarray(at + 8, at + 8 + size);
    if (name === 'IDAT') data.push(b.subarray(at + 8, at + 8 + size));
    if (name === 'IEND') break;
    at += 12 + size;
  }
  const raw = inflateSync(Buffer.concat(data));
  const wide = depth / 8; const step = channels * wide; const row = width * step;
  const rgba = new Uint8Array(width * height * 4);
  let above = new Uint8Array(row);
  for (let y = 0; y < height; y++) {
    const filter = raw[y * (row + 1)]!;
    const line = Uint8Array.from(raw.subarray(y * (row + 1) + 1, (y + 1) * (row + 1)));
    for (let i = 0; i < row; i++) {
      const left = i >= step ? line[i - step]! : 0; const up = above[i]!; const corner = i >= step ? above[i - step]! : 0;
      line[i] = line[i]! + (filter === 1 ? left : filter === 2 ? up : filter === 3 ? (left + up) >> 1 : filter === 4 ? paeth(left, up, corner) : 0);
    }
    for (let x = 0; x < width; x++) {
      const from = x * step; const to = (y * width + x) * 4;
      const v = (c: number) => line[from + c * wide]!;
      if (kind === 3) { const p = v(0) * 3; rgba.set([palette[p]!, palette[p + 1]!, palette[p + 2]!, 255], to); }
      else if (channels < 3) rgba.set([v(0), v(0), v(0), 255], to);
      else rgba.set([v(0), v(1), v(2), 255], to);
    }
    above = line;
  }
  return { width, height, rgba };
}

function paeth(a: number, b: number, c: number): number {
  const p = a + b - c; const [x, y, z] = [Math.abs(p - a), Math.abs(p - b), Math.abs(p - c)];
  return x <= y && x <= z ? a : y <= z ? b : c;
}

function luminance(r: number, g: number, b: number): number {
  const f = (v: number) => { const c = v / 255; return c <= 0.04045 ? c / 12.92 : ((c + 0.055) / 1.055) ** 2.4; };
  return 0.2126 * f(r) + 0.7152 * f(g) + 0.0722 * f(b);
}

/** contrast is how well words in a place stand out: the commonest colour there
 *  against the colour farthest from it that is more than a stray pixel. It is
 *  the most the words can have, so a low answer is certain and a high one only
 *  says that something there can be seen. */
export function contrast(image: Image, at: Rect, window: Rect): number | undefined {
  const scale = image.width / window.width;
  // A picture that is not of this window, as one taken before a turn is.
  if (Math.abs(image.height / scale - window.height) > 0.05 * window.height) return undefined;
  const [x0, y0] = [Math.max(0, Math.floor(at.x * scale)), Math.max(0, Math.floor(at.y * scale))];
  const [x1, y1] = [Math.min(image.width, Math.ceil((at.x + at.width) * scale)), Math.min(image.height, Math.ceil((at.y + at.height) * scale))];
  const total = (x1 - x0) * (y1 - y0);
  if (x1 - x0 < 4 || y1 - y0 < 4) return undefined;
  const counts = new Map<number, number>();
  for (let y = y0; y < y1; y++) for (let x = x0; x < x1; x++) {
    const i = (y * image.width + x) * 4;
    const k = ((image.rgba[i]! >> 2) << 12) | ((image.rgba[i + 1]! >> 2) << 6) | (image.rgba[i + 2]! >> 2);
    counts.set(k, (counts.get(k) ?? 0) + 1);
  }
  const lum = (k: number) => luminance(((k >> 12) & 63) * 255 / 63, ((k >> 6) & 63) * 255 / 63, (k & 63) * 255 / 63);
  const all = [...counts].map(([k, n]) => ({ l: lum(k), n }));
  const back = all.reduce((a, b) => (b.n > a.n ? b : a)).l;
  const ratio = (l: number) => (Math.max(l, back) + 0.05) / (Math.min(l, back) + 0.05);
  // From the farthest colour inwards, until enough of the place has been met.
  let met = 0;
  for (const c of all.map((c) => ({ r: ratio(c.l), n: c.n })).sort((a, b) => b.r - a.r)) { met += c.n; if (met >= total * 0.005) return c.r; }
  return 1;
}

/** changed is the share of the picture that is no longer what it was. top is
 *  how much of the window is the device's own, its clock and battery. */
export function changed(a: Image, b: Image, window: Rect, top: number): number {
  if (a.width !== b.width || a.height !== b.height) return 1;
  let n = 0; const from = Math.round(top * a.width / window.width) * a.width * 4;
  for (let i = from; i < a.rgba.length; i += 4) if (Math.abs(a.rgba[i]! - b.rgba[i]!) + Math.abs(a.rgba[i + 1]! - b.rgba[i + 1]!) + Math.abs(a.rgba[i + 2]! - b.rgba[i + 2]!) > 24) n++;
  return n / Math.max(1, (a.rgba.length - from) / 4);
}
