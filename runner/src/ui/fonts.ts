// The letters people read, on a machine that does not have them.
//
// Most pages ask for the reader's own interface font. A build machine running
// Linux has none of those and draws DejaVu Sans, whose letters are about a
// seventh wider, so a row that fits on every phone sold wraps here, and a page
// that does not scroll sideways does. Liberation Sans has the widths of Arial,
// which are close to those of the fonts phones and laptops use, and it comes
// with the browser's own dependencies. A font the page brings itself is not
// touched, and nor is one that is installed.

import { mkdtempSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';

const STAND_INS = ['system-ui', 'ui-sans-serif', 'sans-serif', 'sans', '-apple-system', 'BlinkMacSystemFont'];

/** fontEnv is what to start the browser with, or nothing where the fonts are
 *  real. An answer it cannot write is no answer, and the browser starts as it
 *  would have. */
export function fontEnv(platform: NodeJS.Platform = process.platform): Record<string, string> | undefined {
  if (platform !== 'linux' || process.env['FONTCONFIG_FILE']) return undefined;
  const rule = (name: string) => `<match target="pattern"><test name="family" compare="eq"><string>${name}</string></test><edit name="family" mode="prepend" binding="strong"><string>Liberation Sans</string></edit></match>`;
  try {
    const file = join(mkdtempSync(join(tmpdir(), 'af-fonts-')), 'fonts.conf');
    writeFileSync(file, `<?xml version="1.0"?><!DOCTYPE fontconfig SYSTEM "fonts.dtd"><fontconfig><include ignore_missing="yes">/etc/fonts/fonts.conf</include>${STAND_INS.map(rule).join('')}</fontconfig>`);
    return { FONTCONFIG_FILE: file };
  } catch { return undefined; }
}
