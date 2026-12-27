// The password of the gate, taken out of a recording.
//
// A browser says the password of its proxy with each plain request, and a trace keeps
// the headers of every request. A trace is uploaded, attached and passed on, so the
// password must not be in it. Playwright has no way to leave a header out, so the
// archive is written again without it.

import { readFile, rename, rm, writeFile } from 'node:fs/promises';
import { crc32, deflateRawSync, inflateRawSync } from 'node:zlib';

const LOCAL = 0x04034b50; const ENTRY = 0x02014b50; const END = 0x06054b50;

/** withoutText replaces each text in an archive with as many crosses. An archive it
 *  cannot read is an error, and then the caller must not keep it. */
export function withoutText(zip: Buffer, texts: readonly string[]): Buffer {
  const end = zip.lastIndexOf(Buffer.from([0x50, 0x4b, 5, 6]));
  if (end < 0 || zip.readUInt32LE(end) !== END) throw new Error('not an archive');
  const count = zip.readUInt16LE(end + 10); let at = zip.readUInt32LE(end + 16);
  if (count === 0xffff || at === 0xffffffff) throw new Error('an archive of a kind this does not read');
  const words = texts.map((t) => Buffer.from(t));
  const files: Buffer[] = []; const list: Buffer[] = []; let offset = 0;
  for (let i = 0; i < count; i++) {
    if (zip.readUInt32LE(at) !== ENTRY) throw new Error('a broken archive');
    const head = Buffer.from(zip.subarray(at, at + 46));
    const nameLength = head.readUInt16LE(28);
    const name = zip.subarray(at + 46, at + 46 + nameLength);
    at += 46 + nameLength + head.readUInt16LE(30) + head.readUInt16LE(32);
    const from = head.readUInt32LE(42); const size = head.readUInt32LE(20); const method = head.readUInt16LE(10);
    if (zip.readUInt32LE(from) !== LOCAL || (method !== 0 && method !== 8)) throw new Error('an archive of a kind this does not read');
    const start = from + 30 + zip.readUInt16LE(from + 26) + zip.readUInt16LE(from + 28);
    let packed: Buffer = zip.subarray(start, start + size);
    const data = method === 8 ? inflateRawSync(packed) : Buffer.from(packed);
    let changed = false;
    for (const word of words) {
      for (let hit = data.indexOf(word); hit >= 0; hit = data.indexOf(word, hit + word.length)) { data.fill('x', hit, hit + word.length); changed = true; }
    }
    if (changed) packed = method === 8 ? deflateRawSync(data) : data;
    // The sizes are known here, so they stand in front and not behind the data.
    head.writeUInt16LE(head.readUInt16LE(8) & ~8, 8);
    head.writeUInt32LE(changed ? crc32(data) : head.readUInt32LE(16), 16);
    head.writeUInt32LE(packed.length, 20); head.writeUInt32LE(data.length, 24);
    head.writeUInt16LE(0, 30); head.writeUInt16LE(0, 32); head.writeUInt32LE(offset, 42);
    const front = Buffer.alloc(30);
    front.writeUInt32LE(LOCAL, 0);
    head.copy(front, 4, 6, 32); // The version up to the length of the extra field.
    files.push(front, name, packed); list.push(head, name);
    offset += 30 + nameLength + packed.length;
  }
  const entries = Buffer.concat(list);
  const tail = Buffer.alloc(22);
  tail.writeUInt32LE(END, 0); tail.writeUInt16LE(count, 8); tail.writeUInt16LE(count, 10);
  tail.writeUInt32LE(entries.length, 12); tail.writeUInt32LE(offset, 16);
  return Buffer.concat([...files, entries, tail]);
}

/** cleanTrace takes texts out of a trace on disk. It answers whether the trace may be
 *  kept: one that could not be read is removed. */
export async function cleanTrace(path: string, texts: readonly string[]): Promise<boolean> {
  if (texts.length === 0) return true;
  try {
    await writeFile(`${path}.clean`, withoutText(await readFile(path), texts));
    await rename(`${path}.clean`, path);
    return true;
  } catch {
    await rm(`${path}.clean`, { force: true });
    await rm(path, { force: true });
    return false;
  }
}
