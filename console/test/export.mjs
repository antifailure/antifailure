// The static export in out/, served the way the control plane serves it.

import { existsSync, readFileSync, statSync } from "node:fs";
import path from "node:path";

const TYPES = {
  ".html": "text/html; charset=utf-8",
  ".js": "text/javascript",
  ".css": "text/css",
  ".json": "application/json",
  ".txt": "text/plain; charset=utf-8",
  ".svg": "image/svg+xml",
  ".woff2": "font/woff2",
  ".png": "image/png",
  ".ico": "image/x-icon",
};

function fileFor(out, pathname) {
  const clean = path.normalize(decodeURIComponent(pathname)).replace(/^([/\\])+/, "");
  const candidates = [clean, `${clean}.html`, path.join(clean, "index.html")];
  for (const candidate of candidates) {
    const full = path.join(out, candidate);
    if (!full.startsWith(out)) return null;
    if (existsSync(full) && statSync(full).isFile()) return full;
  }
  return null;
}

/** Answers with the exported file for this path, or with a 404. */
export function sendFile(out, pathname, res) {
  const file = fileFor(out, pathname);
  if (file === null) {
    res.statusCode = 404;
    res.end("not found");
    return;
  }
  res.setHeader("content-type", TYPES[path.extname(file)] ?? "application/octet-stream");
  res.end(readFileSync(file));
}
