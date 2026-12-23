import { test } from 'node:test';
import assert from 'node:assert/strict';
import { crc32, inflateSync } from 'node:zlib';
import { sampleFile, type Sample } from '../src/samples.ts';

function sample(accept: string, content?: string): Sample {
  const made = sampleFile(accept, content);
  assert.ok(made, `a sample exists for ${JSON.stringify(accept)}`);
  return made;
}

interface PngChunk {
  readonly type: string;
  readonly data: Buffer;
  readonly sum: number;
}

function pngChunks(buffer: Buffer): PngChunk[] {
  assert.deepEqual(
    [...buffer.subarray(0, 8)],
    [0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a],
    'png signature',
  );
  const chunks: PngChunk[] = [];
  let at = 8;
  while (at < buffer.length) {
    const length = buffer.readUInt32BE(at);
    const type = buffer.toString('ascii', at + 4, at + 8);
    const data = buffer.subarray(at + 8, at + 8 + length);
    const sum = buffer.readUInt32BE(at + 8 + length);
    chunks.push({ type, data, sum });
    at += 12 + length;
  }
  return chunks;
}

interface ZipEntry {
  readonly name: string;
  readonly data: Buffer;
  readonly crc: number;
}

function zipEntries(buffer: Buffer): ZipEntry[] {
  let end = -1;
  for (let at = buffer.length - 22; at >= 0; at -= 1) {
    if (buffer.readUInt32LE(at) === 0x06054b50) {
      end = at;
      break;
    }
  }
  assert.ok(end >= 0, 'the zip has an end of central directory');
  const count = buffer.readUInt16LE(end + 10);
  let at = buffer.readUInt32LE(end + 16);
  const entries: ZipEntry[] = [];
  for (let i = 0; i < count; i++) {
    assert.equal(buffer.readUInt32LE(at), 0x02014b50, 'central directory entry');
    const crc = buffer.readUInt32LE(at + 16);
    const size = buffer.readUInt32LE(at + 20);
    const nameLength = buffer.readUInt16LE(at + 28);
    const extraLength = buffer.readUInt16LE(at + 30);
    const commentLength = buffer.readUInt16LE(at + 32);
    const local = buffer.readUInt32LE(at + 42);
    const name = buffer.toString('utf8', at + 46, at + 46 + nameLength);
    assert.equal(buffer.readUInt32LE(local), 0x04034b50, `local header for ${name}`);
    const localNameLength = buffer.readUInt16LE(local + 26);
    const localExtraLength = buffer.readUInt16LE(local + 28);
    const start = local + 30 + localNameLength + localExtraLength;
    entries.push({ name, data: buffer.subarray(start, start + size), crc });
    at += 46 + nameLength + extraLength + commentLength;
  }
  return entries;
}

// An empty accept means the field takes anything, and a text file is the
// answer that assumes least about what the application wants.
test('an empty accept gives a plain text file', () => {
  const made = sample('');
  assert.equal(made.mimeType, 'text/plain');
  assert.match(made.name, /\.txt$/);
  assert.equal(made.generic, true);
  assert.ok(made.buffer.toString('utf8').length > 0);
});

// The first supported entry wins, so an application that lists a type nothing
// here can make still gets a file for the next type it allows.
test('the first supported entry of an accept attribute wins', () => {
  assert.match(sample('.csv').name, /\.csv$/);
  assert.equal(sample('.csv').mimeType, 'text/csv');
  assert.match(sample('image/*').name, /\.png$/);
  assert.match(sample('text/*').name, /\.txt$/);
  assert.match(sample('*/*').name, /\.txt$/);
  assert.match(sample('application/*').name, /\.pdf$/);
  assert.match(sample('video/mp4,.zip').name, /\.zip$/);
  assert.match(sample('audio/mpeg, image/gif').name, /\.gif$/);
  // Case and spaces do not matter.
  assert.match(sample(' IMAGE/PNG ').name, /\.png$/);
  assert.match(sample('Image/JPEG').name, /\.jpg$/);
  assert.match(sample('.CSV').name, /\.csv$/);
});

test('an accept attribute with nothing supported gives nothing', () => {
  assert.equal(sampleFile('video/mp4'), undefined);
  assert.equal(sampleFile('.mp4, audio/mpeg'), undefined);
  assert.equal(sampleFile('font/woff2'), undefined);
});

test('every supported kind has its own extension and type', () => {
  const cases: readonly (readonly [string, string, string])[] = [
    ['.png', '.png', 'image/png'],
    ['.jpg', '.jpg', 'image/jpeg'],
    ['.gif', '.gif', 'image/gif'],
    ['.webp', '.webp', 'image/webp'],
    ['.svg', '.svg', 'image/svg+xml'],
    ['.pdf', '.pdf', 'application/pdf'],
    ['.csv', '.csv', 'text/csv'],
    ['.txt', '.txt', 'text/plain'],
    ['.json', '.json', 'application/json'],
    ['.xml', '.xml', 'application/xml'],
    ['.docx', '.docx', 'application/vnd.openxmlformats-officedocument.wordprocessingml.document'],
    ['.xlsx', '.xlsx', 'application/vnd.openxmlformats-officedocument.spreadsheetml.sheet'],
    ['.zip', '.zip', 'application/zip'],
  ];
  for (const [accept, extension, mimeType] of cases) {
    const made = sample(accept);
    assert.match(made.name, new RegExp(`${extension.replace('.', '\\.')}$`), accept);
    assert.equal(made.mimeType, mimeType, accept);
    assert.match(made.name, /^antifailure-sample\./, accept);
    assert.ok(made.buffer.length > 0, accept);
  }
});

// A picture must be a picture: every chunk carries its own checksum, and the
// header has to describe the pixels that follow.
test('the png is a real 64 by 64 image with correct chunk checksums', () => {
  const buffer = sample('.png').buffer;
  const chunks = pngChunks(buffer);
  assert.deepEqual(chunks.map((c) => c.type), ['IHDR', 'IDAT', 'IEND']);
  for (const chunk of chunks) {
    const body = Buffer.concat([Buffer.from(chunk.type, 'ascii'), chunk.data]);
    assert.equal(chunk.sum, crc32(body) >>> 0, `${chunk.type} checksum`);
  }
  const header = chunks[0]?.data ?? Buffer.alloc(0);
  assert.equal(header.readUInt32BE(0), 64, 'width');
  assert.equal(header.readUInt32BE(4), 64, 'height');
  assert.equal(header[8], 8, 'bits per channel');
  assert.equal(header[9], 2, 'truecolour');
  assert.equal(header[10], 0, 'compression');
  assert.equal(header[11], 0, 'filter');
  assert.equal(header[12], 0, 'interlace');
  const pixels = inflateSync(chunks[1]?.data ?? Buffer.alloc(0));
  assert.equal(pixels.length, 64 * (1 + 64 * 3), 'one uncompressed scanline per row');
  assert.equal((chunks[2]?.data ?? Buffer.alloc(1)).length, 0, 'IEND is empty');
});

// The embedded pictures are checked for the markers their format starts and
// ends with, so a truncated constant is caught here rather than by a page.
test('the jpg, gif and webp samples are well formed', () => {
  const jpg = sample('.jpg').buffer;
  assert.equal(jpg[0], 0xff);
  assert.equal(jpg[1], 0xd8, 'jpeg start of image');
  assert.equal(jpg[jpg.length - 2], 0xff);
  assert.equal(jpg[jpg.length - 1], 0xd9, 'jpeg end of image');
  assert.ok(jpg.includes(Buffer.from([0xff, 0xc0])), 'jpeg frame header');

  const gif = sample('.gif').buffer;
  assert.equal(gif.toString('ascii', 0, 6), 'GIF87a');
  assert.equal(gif.readUInt16LE(6), 16, 'gif width');
  assert.equal(gif.readUInt16LE(8), 16, 'gif height');
  assert.equal(gif[gif.length - 1], 0x3b, 'gif trailer');

  const webp = sample('.webp').buffer;
  assert.equal(webp.toString('ascii', 0, 4), 'RIFF');
  assert.equal(webp.toString('ascii', 8, 12), 'WEBP');
  assert.equal(webp.readUInt32LE(4) + 8, webp.length, 'riff size covers the file');
});

test('the svg is a drawing and not a script', () => {
  const svg = sample('.svg').buffer.toString('utf8');
  assert.match(svg, /^<svg /);
  assert.match(svg, /width="64"/);
  assert.match(svg, /height="64"/);
  assert.doesNotMatch(svg, /<script/i);
});

// A pdf reader follows the cross reference table, so every offset in it has to
// land on the object it names.
test('the pdf opens on one page and its xref offsets point at the objects', () => {
  const text = sample('.pdf').buffer.toString('latin1');
  assert.ok(text.startsWith('%PDF-1.4\n'));
  const start = /startxref\n(\d+)\n%%EOF\n$/.exec(text);
  assert.ok(start, 'startxref before the end of file');
  const offset = Number(start[1]);
  assert.equal(text.slice(offset, offset + 4), 'xref');
  const section = text.slice(offset);
  const header = /^xref\n0 (\d+)\n/.exec(section);
  assert.ok(header, 'xref subsection header');
  const count = Number(header[1]);
  const entries = section.slice(header[0].length).split('\n').slice(0, count);
  assert.equal(entries.length, count);
  assert.equal(entries[0], '0000000000 65535 f ');
  for (let i = 1; i < count; i++) {
    const line = entries[i] ?? '';
    const seen = /^(\d{10}) (\d{5}) n $/.exec(line);
    assert.ok(seen, `xref entry ${i}`);
    assert.equal(
      text.slice(Number(seen[1]), Number(seen[1]) + `${i} 0 obj`.length),
      `${i} 0 obj`,
      `xref entry ${i} points at object ${i}`,
    );
  }
  assert.equal(text.match(/\/Type \/Page[^s]/g)?.length, 1, 'one page');
  assert.match(text, /\/Count 1\b/);
});

// An import needs the parts a reader expects, and each part's checksum has to
// match the bytes the central directory points at.
test('the docx is a zip with the parts a reader opens', () => {
  const buffer = sample('.docx').buffer;
  const entries = zipEntries(buffer);
  for (const entry of entries) {
    assert.equal(crc32(entry.data) >>> 0, entry.crc, `${entry.name} checksum`);
  }
  const names = entries.map((e) => e.name);
  assert.deepEqual(names, ['[Content_Types].xml', '_rels/.rels', 'word/document.xml']);
  for (const entry of entries) {
    assert.doesNotMatch(entry.data.toString('utf8'), /<script|vbaProject/i, entry.name);
  }
  const document = entries.find((e) => e.name === 'word/document.xml')?.data.toString('utf8');
  assert.match(document ?? '', /<w:document /);
});

test('the xlsx is a zip with a workbook and one sheet', () => {
  const buffer = sample('.xlsx').buffer;
  const entries = zipEntries(buffer);
  for (const entry of entries) {
    assert.equal(crc32(entry.data) >>> 0, entry.crc, `${entry.name} checksum`);
  }
  const names = entries.map((e) => e.name);
  assert.ok(names.includes('xl/workbook.xml'));
  assert.ok(names.includes('xl/worksheets/sheet1.xml'));
  const sheet = entries.find((e) => e.name === 'xl/worksheets/sheet1.xml')?.data.toString('utf8');
  assert.match(sheet ?? '', /<sheetData>/);
});

test('the zip is a zip a reader can walk', () => {
  const entries = zipEntries(sample('.zip').buffer);
  assert.equal(entries.length, 1);
  assert.equal(entries[0]?.name, 'readme.txt');
  assert.ok((entries[0]?.data.length ?? 0) > 0);
});

// Content is what the caller wrote, for the kinds that carry text.
test('content becomes the bytes of a csv, txt, json or xml file', () => {
  const written = 'given,by,the,caller\n1,2,3,4\n';
  for (const accept of ['.csv', '.txt', '.json', '.xml']) {
    assert.equal(sample(accept, written).buffer.toString('utf8'), written, accept);
  }
});

test('content is ignored for the kinds whose shape is fixed', () => {
  const written = 'ignored';
  for (const accept of ['.png', '.pdf', '.docx', '.xlsx', '.zip', '.jpg', '.gif', '.webp', '.svg']) {
    const withContent = sample(accept, written);
    const without = sample(accept);
    assert.deepEqual(withContent.buffer, without.buffer, accept);
    assert.equal(withContent.mimeType, without.mimeType, accept);
  }
});

// generic says whether the application can care what is inside the file.
test('a file whose bytes the caller chose is generic', () => {
  assert.equal(sample('.png').generic, true);
  assert.equal(sample('.pdf').generic, true);
  assert.equal(sample('.txt').generic, true);
  assert.equal(sample('.docx').generic, true);
  assert.equal(sample('.zip').generic, true);
  assert.equal(sample('.csv', 'a\n1\n').generic, true);
  assert.equal(sample('.json', '{}').generic, true);
  assert.equal(sample('.xml', '<a/>').generic, true);
  // Without content, an import usually needs its own columns.
  assert.equal(sample('.csv').generic, false);
  assert.equal(sample('.json').generic, false);
  assert.equal(sample('.xml').generic, false);
  assert.equal(sample('.xlsx').generic, false);
});
