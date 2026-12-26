/**
 * Generates public/og.png, the card a chat or a feed shows for a link to the
 * site, and the same card in the size GitHub wants.
 *
 * It is the first screen of the home page made small: the same headline, the
 * same font and the drawing of the ladybugs at the wall. scripts/og.html holds
 * the layout and a real browser draws it, because the card has to look like
 * the site and the site is drawn by one.
 *
 * Run: npm run og
 *
 * The browser is the one the runner uses, so run `npm ci` in runner/ first, or
 * name another copy of playwright-core in AF_PLAYWRIGHT.
 */
import { createRequire } from "node:module";
import { mkdirSync, readFileSync, writeFileSync } from "node:fs";
import path from "node:path";
import { fileURLToPath } from "node:url";
import sharp from "sharp";

const DIR = path.dirname(fileURLToPath(import.meta.url));
const load = createRequire(path.join(DIR, "..", "..", "runner", "package.json"));
const { chromium } = load(process.env.AF_PLAYWRIGHT ?? "playwright-core");

/**
 * Two sizes, because the two consumers disagree.
 *
 * 1200x630 is what OpenGraph and Twitter want and is what the site serves at
 * /og.png. GitHub's repository social preview is 1280x640, a different aspect
 * ratio, and it centre-crops anything else. There is no REST endpoint for
 * uploading it, so the second file exists to be dragged into
 * Settings > General > Social preview by hand. Without it GitHub generates a
 * grey card from the repo name, which is what antifailure/antifailure has been
 * showing on every link anybody has ever shared.
 */
const TARGETS = [
  { file: path.join(DIR, "..", "public", "og.png"), w: 1200, h: 630 },
  { file: path.join(DIR, "..", "..", "assets", "github-social-preview.png"), w: 1280, h: 640 },
];

const data = (type, ...file) => `data:${type};base64,${readFileSync(path.join(DIR, "..", ...file)).toString("base64")}`;
const page = readFileSync(path.join(DIR, "og.html"), "utf8")
  .replace("{{font}}", data("font/woff2", "node_modules", "geist", "dist", "fonts", "geist-sans", "Geist-Variable.woff2"))
  .replace("{{art}}", data("image/webp", "public", "home", "drawings", "caught-1400.webp"));

const browser = await chromium.launch({ executablePath: process.env.AF_CHROMIUM });
try {
  for (const { file, w, h } of TARGETS) {
    const tab = await browser.newPage({ viewport: { width: w, height: h } });
    await tab.setContent(page.replace("{{w}}", w).replace("{{h}}", h));
    const ready = await tab.evaluate(async () => {
      await document.fonts.load("500 98px Geist");
      await Promise.all([...document.images].map((image) => image.decode()));
      return document.fonts.check("500 98px Geist");
    });
    if (!ready) throw new Error("the font did not load, so the card would be drawn in another one");
    const png = await sharp(await tab.screenshot()).png({ compressionLevel: 9, palette: true, quality: 95 }).toBuffer();
    mkdirSync(path.dirname(file), { recursive: true });
    writeFileSync(file, png);
    const meta = await sharp(png).metadata();
    if (meta.width !== w || meta.height !== h) throw new Error(`${file} came out ${meta.width}x${meta.height}, expected ${w}x${h}`);
    console.log(`wrote ${path.relative(process.cwd(), file)} ${w}x${h} ${(png.length / 1024).toFixed(1)}KB`);
  }
} finally {
  await browser.close();
}
