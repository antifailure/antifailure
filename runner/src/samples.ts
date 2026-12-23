// A file to attach, made here rather than downloaded.
//
// An upload field blocks the rest of a form, and an empty file is refused by
// every application that looks inside one. These samples are really valid
// files, small enough to build in memory, so a run needs no network and no
// fixture on disk.

import { crc32, deflateSync } from 'node:zlib';

/** One file, ready to attach. */
export interface Sample {
  readonly name: string;
  readonly mimeType: string;
  readonly buffer: Buffer;
  /** generic is true when the application cannot care what is inside. It is
   *  false for an import that needs its own columns. */
  readonly generic: boolean;
}

/** The kinds this module can build. */
type KindName =
  | 'png' | 'jpg' | 'gif' | 'webp' | 'svg' | 'pdf'
  | 'csv' | 'txt' | 'json' | 'xml' | 'docx' | 'xlsx' | 'zip';

interface Kind {
  readonly extension: string;
  readonly mimeType: string;
  /** generic before any content is written into the file. */
  readonly generic: boolean;
  readonly build: (content: string | undefined) => Buffer;
}

const PNG_SIGNATURE = Buffer.from([0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a]);

function pngChunk(type: string, data: Buffer): Buffer {
  const length = Buffer.alloc(4);
  length.writeUInt32BE(data.length);
  const name = Buffer.from(type, 'ascii');
  const sum = Buffer.alloc(4);
  sum.writeUInt32BE(crc32(Buffer.concat([name, data])) >>> 0);
  return Buffer.concat([length, name, data, sum]);
}

/** A 64 by 64 solid image, which every viewer opens and no file size guard
 *  rejects. */
function buildPng(): Buffer {
  const side = 64;
  const header = Buffer.alloc(13);
  header.writeUInt32BE(side, 0);
  header.writeUInt32BE(side, 4);
  header[8] = 8; // bits per channel
  header[9] = 2; // truecolour, so no palette to get wrong
  const stride = 1 + side * 3;
  const raw = Buffer.alloc(side * stride);
  for (let y = 0; y < side; y++) {
    const row = y * stride;
    raw[row] = 0; // filter none
    for (let x = 0; x < side; x++) {
      const at = row + 1 + x * 3;
      raw[at] = 0x33;
      raw[at + 1] = 0x66;
      raw[at + 2] = 0x99;
    }
  }
  return Buffer.concat([
    PNG_SIGNATURE,
    pngChunk('IHDR', header),
    pngChunk('IDAT', deflateSync(raw, { level: 9 })),
    pngChunk('IEND', Buffer.alloc(0)),
  ]);
}

/** The image constants below were each written by an ordinary image encoder,
 *  and the tests decode them to check the bytes still match. */
const JPG_BASE64 =
  '/9j/4AAQSkZJRgABAQAAAQABAAD/2wBDABsSFBcUERsXFhceHBsgKEIrKCUlKFE6PTBCYFVlZF9VXVtqeJmBanGQ' +
  'c1tdhbWGkJ6jq62rZ4C8ybqmx5moq6T/2wBDARweHigjKE4rK06kbl1upKSkpKSkpKSkpKSkpKSkpKSkpKSkpKSk' +
  'pKSkpKSkpKSkpKSkpKSkpKSkpKSkpKSkpKT/wAARCAAQABADASIAAhEBAxEB/8QAFQABAQAAAAAAAAAAAAAAAAAA' +
  'AAT/xAAUEAEAAAAAAAAAAAAAAAAAAAAA/8QAFAEBAAAAAAAAAAAAAAAAAAAABP/EABQRAQAAAAAAAAAAAAAAAAAA' +
  'AAD/2gAMAwEAAhEDEQA/AJQChn//2Q==';

const GIF_BASE64 =
  'R0lGODdhEAAQAIEAADNmmQAAAAAAAAAAACwAAAAAEAAQAEAIHQABCBxIsKDBgwgTKlzIsKHDhxAjSpxIsaLFgQEBADs=';

const WEBP_BASE64 =
  'UklGRjAAAABXRUJQVlA4ICQAAABwAQCdASoQABAABUB8JaACdAFAAAD+4cNztWx+Fbqqnr5TAAA=';

function buildSvg(): Buffer {
  return Buffer.from(
    '<svg xmlns="http://www.w3.org/2000/svg" width="64" height="64" viewBox="0 0 64 64">' +
      '<rect width="64" height="64" fill="#336699"/></svg>\n',
    'utf8',
  );
}

/** A one page document with a real cross reference table, because a reader
 *  that follows the table is the strictest check a PDF gets. */
function buildPdf(): Buffer {
  const stream = 'BT /F1 18 Tf 40 100 Td (Antifailure sample document.) Tj ET';
  const bodies = [
    '<< /Type /Catalog /Pages 2 0 R >>',
    '<< /Type /Pages /Kids [3 0 R] /Count 1 >>',
    '<< /Type /Page /Parent 2 0 R /MediaBox [0 0 400 200] /Resources ' +
      '<< /Font << /F1 5 0 R >> >> /Contents 4 0 R >>',
    `<< /Length ${stream.length} >>\nstream\n${stream}\nendstream`,
    '<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>',
  ];
  let out = '%PDF-1.4\n';
  const offsets: number[] = [];
  bodies.forEach((body, index) => {
    offsets.push(out.length);
    out += `${index + 1} 0 obj\n${body}\nendobj\n`;
  });
  const startxref = out.length;
  out += `xref\n0 ${bodies.length + 1}\n0000000000 65535 f \n`;
  for (const offset of offsets) out += `${String(offset).padStart(10, '0')} 00000 n \n`;
  out += `trailer\n<< /Size ${bodies.length + 1} /Root 1 0 R >>\n`;
  out += `startxref\n${startxref}\n%%EOF\n`;
  return Buffer.from(out, 'latin1');
}

interface ZipEntry {
  readonly name: string;
  readonly data: Buffer;
}

/** A zip with stored entries only, which is all a reader needs and keeps the
 *  writer short enough to read. */
function buildZip(entries: readonly ZipEntry[]): Buffer {
  const parts: Buffer[] = [];
  const directory: Buffer[] = [];
  let offset = 0;
  for (const entry of entries) {
    const name = Buffer.from(entry.name, 'utf8');
    const data = entry.data;
    const sum = crc32(data) >>> 0;
    const local = Buffer.alloc(30);
    local.writeUInt32LE(0x04034b50, 0);
    local.writeUInt16LE(20, 4); // version needed
    local.writeUInt16LE(0, 6); // flags
    local.writeUInt16LE(0, 8); // stored
    local.writeUInt16LE(0, 10); // time
    local.writeUInt16LE(0x0021, 12); // 1980 01 01, the earliest a zip can say
    local.writeUInt32LE(sum, 14);
    local.writeUInt32LE(data.length, 18);
    local.writeUInt32LE(data.length, 22);
    local.writeUInt16LE(name.length, 26);
    local.writeUInt16LE(0, 28);
    const record = Buffer.concat([local, name, data]);
    parts.push(record);

    const head = Buffer.alloc(46);
    head.writeUInt32LE(0x02014b50, 0);
    head.writeUInt16LE(20, 4); // version made by
    head.writeUInt16LE(20, 6); // version needed
    head.writeUInt16LE(0, 8);
    head.writeUInt16LE(0, 10);
    head.writeUInt16LE(0, 12);
    head.writeUInt16LE(0x0021, 14);
    head.writeUInt32LE(sum, 16);
    head.writeUInt32LE(data.length, 20);
    head.writeUInt32LE(data.length, 24);
    head.writeUInt16LE(name.length, 28);
    head.writeUInt16LE(0, 30);
    head.writeUInt16LE(0, 32);
    head.writeUInt16LE(0, 34);
    head.writeUInt16LE(0, 36);
    head.writeUInt32LE(0, 38);
    head.writeUInt32LE(offset, 42);
    directory.push(Buffer.concat([head, name]));
    offset += record.length;
  }
  const central = Buffer.concat(directory);
  const end = Buffer.alloc(22);
  end.writeUInt32LE(0x06054b50, 0);
  end.writeUInt16LE(entries.length, 8);
  end.writeUInt16LE(entries.length, 10);
  end.writeUInt32LE(central.length, 12);
  end.writeUInt32LE(offset, 16);
  return Buffer.concat([...parts, central, end]);
}

const RELS_CONTENT_TYPE =
  'application/vnd.openxmlformats-package.relationships+xml';

function docxParts(): ZipEntry[] {
  const types =
    '<?xml version="1.0" encoding="UTF-8" standalone="yes"?>\n' +
    '<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types">' +
    `<Default Extension="rels" ContentType="${RELS_CONTENT_TYPE}"/>` +
    '<Default Extension="xml" ContentType="application/xml"/>' +
    '<Override PartName="/word/document.xml" ContentType="application/vnd.' +
    'openxmlformats-officedocument.wordprocessingml.document.main+xml"/>' +
    '</Types>\n';
  const rels =
    '<?xml version="1.0" encoding="UTF-8" standalone="yes"?>\n' +
    '<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">' +
    '<Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/' +
    '2006/relationships/officeDocument" Target="word/document.xml"/>' +
    '</Relationships>\n';
  const document =
    '<?xml version="1.0" encoding="UTF-8" standalone="yes"?>\n' +
    '<w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main">' +
    '<w:body><w:p><w:r><w:t>Antifailure sample document.</w:t></w:r></w:p></w:body>' +
    '</w:document>\n';
  return [
    { name: '[Content_Types].xml', data: Buffer.from(types, 'utf8') },
    { name: '_rels/.rels', data: Buffer.from(rels, 'utf8') },
    { name: 'word/document.xml', data: Buffer.from(document, 'utf8') },
  ];
}

function xlsxParts(): ZipEntry[] {
  const types =
    '<?xml version="1.0" encoding="UTF-8" standalone="yes"?>\n' +
    '<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types">' +
    `<Default Extension="rels" ContentType="${RELS_CONTENT_TYPE}"/>` +
    '<Default Extension="xml" ContentType="application/xml"/>' +
    '<Override PartName="/xl/workbook.xml" ContentType="application/vnd.' +
    'openxmlformats-officedocument.spreadsheetml.sheet.main+xml"/>' +
    '<Override PartName="/xl/worksheets/sheet1.xml" ContentType="application/vnd.' +
    'openxmlformats-officedocument.spreadsheetml.worksheet+xml"/>' +
    '</Types>\n';
  const rels =
    '<?xml version="1.0" encoding="UTF-8" standalone="yes"?>\n' +
    '<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">' +
    '<Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/' +
    '2006/relationships/officeDocument" Target="xl/workbook.xml"/>' +
    '</Relationships>\n';
  const workbook =
    '<?xml version="1.0" encoding="UTF-8" standalone="yes"?>\n' +
    '<workbook xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main" ' +
    'xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships">' +
    '<sheets><sheet name="Sample" sheetId="1" r:id="rId1"/></sheets></workbook>\n';
  const workbookRels =
    '<?xml version="1.0" encoding="UTF-8" standalone="yes"?>\n' +
    '<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">' +
    '<Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/' +
    '2006/relationships/worksheet" Target="worksheets/sheet1.xml"/>' +
    '</Relationships>\n';
  const sheet =
    '<?xml version="1.0" encoding="UTF-8" standalone="yes"?>\n' +
    '<worksheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main">' +
    '<sheetData><row r="1"><c r="A1" t="inlineStr"><is><t>Antifailure sample</t></is></c></row>' +
    '</sheetData></worksheet>\n';
  return [
    { name: '[Content_Types].xml', data: Buffer.from(types, 'utf8') },
    { name: '_rels/.rels', data: Buffer.from(rels, 'utf8') },
    { name: 'xl/workbook.xml', data: Buffer.from(workbook, 'utf8') },
    { name: 'xl/_rels/workbook.xml.rels', data: Buffer.from(workbookRels, 'utf8') },
    { name: 'xl/worksheets/sheet1.xml', data: Buffer.from(sheet, 'utf8') },
  ];
}

const DEFAULT_CSV = 'name,email\nAntifailure sample,af.sample@example.test\n';
const DEFAULT_TXT = 'Antifailure sample file.\n';
const DEFAULT_JSON = '{"sample":"antifailure"}\n';
const DEFAULT_XML = '<?xml version="1.0" encoding="UTF-8"?>\n<sample>antifailure</sample>\n';

const KINDS: Readonly<Record<KindName, Kind>> = {
  png: { extension: 'png', mimeType: 'image/png', generic: true, build: buildPng },
  jpg: {
    extension: 'jpg',
    mimeType: 'image/jpeg',
    generic: true,
    build: () => Buffer.from(JPG_BASE64, 'base64'),
  },
  gif: {
    extension: 'gif',
    mimeType: 'image/gif',
    generic: true,
    build: () => Buffer.from(GIF_BASE64, 'base64'),
  },
  webp: {
    extension: 'webp',
    mimeType: 'image/webp',
    generic: true,
    build: () => Buffer.from(WEBP_BASE64, 'base64'),
  },
  svg: { extension: 'svg', mimeType: 'image/svg+xml', generic: true, build: buildSvg },
  pdf: { extension: 'pdf', mimeType: 'application/pdf', generic: true, build: buildPdf },
  csv: {
    extension: 'csv',
    mimeType: 'text/csv',
    generic: false,
    build: (content) => Buffer.from(content ?? DEFAULT_CSV, 'utf8'),
  },
  txt: {
    extension: 'txt',
    mimeType: 'text/plain',
    generic: true,
    build: (content) => Buffer.from(content ?? DEFAULT_TXT, 'utf8'),
  },
  json: {
    extension: 'json',
    mimeType: 'application/json',
    generic: false,
    build: (content) => Buffer.from(content ?? DEFAULT_JSON, 'utf8'),
  },
  xml: {
    extension: 'xml',
    mimeType: 'application/xml',
    generic: false,
    build: (content) => Buffer.from(content ?? DEFAULT_XML, 'utf8'),
  },
  docx: {
    extension: 'docx',
    mimeType: 'application/vnd.openxmlformats-officedocument.wordprocessingml.document',
    generic: true,
    build: () => buildZip(docxParts()),
  },
  xlsx: {
    extension: 'xlsx',
    mimeType: 'application/vnd.openxmlformats-officedocument.spreadsheetml.sheet',
    generic: false,
    build: () => buildZip(xlsxParts()),
  },
  zip: {
    extension: 'zip',
    mimeType: 'application/zip',
    generic: true,
    build: () => buildZip([{ name: 'readme.txt', data: Buffer.from(DEFAULT_TXT, 'utf8') }]),
  },
};

/** What each accept token asks for. A type that is missing here is not
 *  supported, and the next token gets its turn. */
const ACCEPT_TOKENS: Readonly<Record<string, KindName>> = {
  '*/*': 'txt',
  'image/*': 'png',
  'text/*': 'txt',
  'application/*': 'pdf',
  'image/png': 'png',
  '.png': 'png',
  'image/jpeg': 'jpg',
  'image/jpg': 'jpg',
  '.jpg': 'jpg',
  '.jpeg': 'jpg',
  'image/gif': 'gif',
  '.gif': 'gif',
  'image/webp': 'webp',
  '.webp': 'webp',
  'image/svg+xml': 'svg',
  '.svg': 'svg',
  'application/pdf': 'pdf',
  '.pdf': 'pdf',
  'text/csv': 'csv',
  '.csv': 'csv',
  'text/plain': 'txt',
  '.txt': 'txt',
  'application/json': 'json',
  '.json': 'json',
  'application/xml': 'xml',
  'text/xml': 'xml',
  '.xml': 'xml',
  'application/vnd.openxmlformats-officedocument.wordprocessingml.document': 'docx',
  '.docx': 'docx',
  'application/vnd.openxmlformats-officedocument.spreadsheetml.sheet': 'xlsx',
  '.xlsx': 'xlsx',
  'application/zip': 'zip',
  '.zip': 'zip',
};

const HOLDS_TEXT: ReadonlySet<KindName> = new Set(['csv', 'txt', 'json', 'xml']);

/** Words that say what a field takes when it does not say so itself. */
const SAID: readonly (readonly [RegExp, string])[] = [
  [/\bcsv\b/i, '.csv'], [/\bpdf\b/i, '.pdf'], [/\bjson\b/i, '.json'], [/\bxml\b/i, '.xml'], [/\bjpe?g\b/i, '.jpg'],
  [/\b(?:xlsx?|excel|spreadsheet)\b/i, '.xlsx'], [/\b(?:docx?|word document)\b/i, '.docx'], [/\bzip\b/i, '.zip'],
  [/\b(?:png|photo|picture|image|avatar|logo|screenshot|profile pic)s?\b/i, '.png'], [/\b(?:text file|txt)\b/i, '.txt'],
];

/** acceptSaid is the accept attribute that words amount to, or empty. */
export function acceptSaid(words: string): string {
  return SAID.find(([says]) => says.test(words))?.[1] ?? '';
}

/** sampleFile builds one file for an accept attribute.
 *
 *  The first entry that is supported wins, so an application that lists a type
 *  nothing here can make still gets a real file for the next type it allows.
 *  An empty accept means the field takes anything, and a plain text file is
 *  the least assuming answer. */
export function sampleFile(accept: string, content?: string): Sample | undefined {
  const allowed = accept.split(',').map((raw) => ACCEPT_TOKENS[(raw.split(';')[0] ?? '').trim().toLowerCase()])
    .filter((kind) => kind !== undefined);
  // Text somebody wrote can only go in a file that holds text.
  const chosen = accept.trim() === '' ? 'txt'
    : (content === undefined ? undefined : allowed.find((kind) => HOLDS_TEXT.has(kind))) ?? allowed[0];
  if (chosen === undefined) return undefined;
  const kind = KINDS[chosen];
  return {
    name: `antifailure-sample.${kind.extension}`,
    mimeType: kind.mimeType,
    buffer: kind.build(content),
    // A file whose text the caller wrote says what the caller meant it to.
    generic: kind.generic || (content !== undefined && HOLDS_TEXT.has(chosen)),
  };
}
