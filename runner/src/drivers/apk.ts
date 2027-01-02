// The package name an apk gives itself.
//
// A manifest says which application is under test and, separately, which file to
// install. Nothing makes the two agree. An application's saved data is erased by
// name between workflows, so a file that is really something else would have the
// data of the application that was named erased instead. The file is asked what it
// is before anything is installed.
//
// Read here and not with aapt, because the SDK that only runs an emulator has no
// build tools in it. An apk is a zip, and its manifest is a table of strings and
// a list of elements, of which only the first one matters.

import { createHash } from 'node:crypto';
import { createReadStream } from 'node:fs';
import { open, type FileHandle } from 'node:fs/promises';
import { inflateRawSync } from 'node:zlib';

const MANIFEST = 'AndroidManifest.xml';
/** Far more than any real manifest, and a stop for a file made to unpack forever. */
const MANIFEST_BYTES = 8 * 1024 * 1024;

/** apkPackage reads the package name, or throws saying the file is not an apk. */
export async function apkPackage(path: string): Promise<string> {
  const file = await open(path, 'r').catch((err: unknown) => {
    throw new Error(`could not open ${path}: ${err instanceof Error ? err.message : String(err)}`);
  });
  try {
    const name = packageIn(await manifestOf(file));
    if (/^[A-Za-z][\w]*(\.[A-Za-z][\w]*)+$/.test(name)) return name;
    throw new Error('its package name is not one Android accepts');
  } catch (err) {
    throw new Error(`${path} could not be read as an apk, so nothing was installed: ` +
      (err instanceof Error ? err.message : String(err)));
  } finally {
    await file.close();
  }
}

/** fileSha256 is the hash of a file, read in pieces because an apk can be large. */
export async function fileSha256(path: string): Promise<string> {
  const hash = createHash('sha256');
  for await (const piece of createReadStream(path)) hash.update(piece as Buffer);
  return hash.digest('hex');
}

async function bytes(file: FileHandle, at: number, length: number): Promise<Buffer> {
  if (at < 0 || length < 0) throw new Error('it is damaged');
  const out = Buffer.alloc(length);
  const { bytesRead } = await file.read(out, 0, length, at);
  if (bytesRead !== length) throw new Error('it ends too early');
  return out;
}

async function manifestOf(file: FileHandle): Promise<Buffer> {
  const { size } = await file.stat();
  // The end record is last, before a comment of at most 65535 bytes.
  const tail = await bytes(file, Math.max(0, size - 65_557), Math.min(size, 65_557));
  const end = tail.lastIndexOf(Buffer.from([0x50, 0x4b, 0x05, 0x06]));
  if (end < 0) throw new Error('it is not a zip');
  if (end + 22 + tail.readUInt16LE(end + 20) > tail.length) throw new Error('it ends too early');
  const listed = await bytes(file, tail.readUInt32LE(end + 16), Math.min(tail.readUInt32LE(end + 12), 64 * 1024 * 1024));
  const found: number[] = [];
  for (let at = 0; at + 46 <= listed.length && listed.readUInt32LE(at) === 0x02014b50;) {
    const nameLength = listed.readUInt16LE(at + 28);
    if (listed.toString('utf8', at + 46, at + 46 + nameLength) === MANIFEST) found.push(at);
    at += 46 + nameLength + listed.readUInt16LE(at + 30) + listed.readUInt16LE(at + 32);
  }
  // Two of them is a file that can be one thing to this program and another to
  // Android, and no build makes one.
  if (found.length > 1) throw new Error(`it has ${found.length} files called ${MANIFEST}`);
  const at = found[0];
  if (at === undefined) throw new Error(`it has no ${MANIFEST}`);
  const method = listed.readUInt16LE(at + 10);
  if (method !== 0 && method !== 8) throw new Error(`its manifest is packed in a way Android does not use (${method})`);
  const packed = listed.readUInt32LE(at + 20);
  if (packed > MANIFEST_BYTES) throw new Error('its manifest is too large');
  const start = listed.readUInt32LE(at + 42);
  const local = await bytes(file, start, 30);
  const data = await bytes(file, start + 30 + local.readUInt16LE(26) + local.readUInt16LE(28), packed);
  return method === 0 ? data : inflateRawSync(data, { maxOutputLength: MANIFEST_BYTES });
}

const STRINGS = 0x0001;
const ELEMENT = 0x0102;
const NONE = 0xffffffff;

function packageIn(xml: Buffer): string {
  let strings: ((index: number) => string) | undefined;
  for (let at = xml.readUInt16LE(2); at + 8 <= xml.length;) {
    const type = xml.readUInt16LE(at);
    const size = xml.readUInt32LE(at + 4);
    if (size < 8) break;
    if (type === STRINGS) strings = stringsAt(xml, at);
    if (type === ELEMENT) {
      if (!strings) break;
      // Every element starts with a header of 16 bytes, then its own fields.
      if (strings(xml.readUInt32LE(at + 20)) !== 'manifest') break;
      const first = at + 16 + xml.readUInt16LE(at + 24);
      const each = xml.readUInt16LE(at + 26);
      for (let i = 0; i < xml.readUInt16LE(at + 28); i += 1) {
        const attribute = first + i * each;
        if (xml.readUInt32LE(attribute) === NONE && strings(xml.readUInt32LE(attribute + 4)) === 'package') {
          return strings(xml.readUInt32LE(attribute + 16));
        }
      }
      break;
    }
    at += size;
  }
  throw new Error('its manifest names no package');
}

function stringsAt(xml: Buffer, at: number): (index: number) => string {
  const count = xml.readUInt32LE(at + 8);
  const utf8 = (xml.readUInt32LE(at + 16) & 0x100) !== 0;
  const start = at + xml.readUInt32LE(at + 20);
  const offsets = at + xml.readUInt16LE(at + 2);
  return (index) => {
    if (index >= count) throw new Error('its manifest is damaged');
    let p = start + xml.readUInt32LE(offsets + index * 4);
    if (!utf8) {
      let length = xml.readUInt16LE(p); p += 2;
      if (length & 0x8000) { length = ((length & 0x7fff) << 16) | xml.readUInt16LE(p); p += 2; }
      return xml.toString('utf16le', p, p + length * 2);
    }
    // Two lengths, in characters and then in bytes, each one or two bytes long.
    p += xml.readUInt8(p) & 0x80 ? 2 : 1;
    let length = xml.readUInt8(p); p += 1;
    if (length & 0x80) { length = ((length & 0x7f) << 8) | xml.readUInt8(p); p += 1; }
    return xml.toString('utf8', p, p + length);
  };
}
