/* The things that the models are made of. Each one takes its colours from the side of the picture it is on. */
import { type Mark, type Model, type Paint, type V, paint } from "./iso.ts";

export const PAPER: Paint = { top: "#ffffff", front: "#f1f5f2", side: "#cbd6cf" };
export const INK: Paint = { top: "#3a413d", front: "#1d2320", side: "#0c110d" };
export const BROKEN = paint("#ff6b35");
export const OK = "#3cb50c";

export const TICK = (color = "#fff", s = 1) => `<path d="M${-0.9 * s} ${0.05 * s}L${-0.25 * s} ${0.7 * s}L${0.95 * s} ${-0.65 * s}" fill="none" stroke="${color}" style="stroke-width:${0.5 * s}px;vector-effect:none" stroke-linecap="round" stroke-linejoin="round"/>`;
export const CROSS = (color = "#fff", s = 1) => `<path d="M${-0.7 * s} ${-0.7 * s}L${0.7 * s} ${0.7 * s}M${0.7 * s} ${-0.7 * s}L${-0.7 * s} ${0.7 * s}" fill="none" stroke="${color}" style="stroke-width:${0.5 * s}px;vector-effect:none" stroke-linecap="round"/>`;
export const say = (x: number, y: number, size: number, words: string, color = "#0c110d", more = "") => `<text x="${x}" y="${y}" font-size="${size}" fill="${color}"${more}>${words}</text>`;
export const bar = (x: number, y: number, w: number, h: number, color: string, r = 0) => `<rect x="${x}" y="${y}" width="${w}" height="${h}" fill="${color}"${r ? ` rx="${r}"` : ""}/>`;

/** The ground that every model stands on: tiles of paper, and a thin edge in the colour of the side. */
export function floor(m: Model, w: number, d: number, look: Paint, grid: string) {
  const lines: Mark[] = [];
  for (let x = 1; x < w; x++) lines.push({ on: "top", at: [x, 0], color: grid, line: [[0, 0], [0, d]], thick: 0.05 });
  for (let z = 1; z < d; z++) lines.push({ on: "top", at: [0, z], color: grid, line: [[0, 0], [w, 0]], thick: 0.05 });
  m.cube([-w / 2, -0.7, -d / 2], [w, 0.7, d], look, lines);
  m.still();
}

/** A page of an app that stands upright. `at` is its lower left corner at the back. */
export function page(m: Model, at: V, [w, h]: [number, number], look: Paint, head: string, marks: Mark[] = [], deep = 0.8) {
  m.cube(at, [w, h, deep], look, [
    { at: [0, 0], size: [w, 1.1], color: head },
    ...[0.45, 1.1, 1.75].map((x): Mark => ({ at: [x, 0.35], size: [0.4, 0.4], color: "#ffffff", round: true })),
    ...marks,
  ]);
}
/** What is on a page: a title, some fields and a button. */
export const form = (w: number, soft: string, button: string, y = 2): Mark[] => [
  { at: [0.8, y], size: [w * 0.45, 0.7], color: "#1d2320" },
  { at: [0.8, y + 1.5], size: [w - 1.6, 1], color: soft },
  { at: [0.8, y + 3], size: [w - 1.6, 1], color: soft },
  { at: [0.8, y + 4.7], size: [w * 0.45, 1.3], color: button },
];

export function code(m: Model, at: V, [w, h]: [number, number], look: Paint, line: string, strong: Record<number, string> = {}, deep = 0.7) {
  const wide = [0.5, 0.72, 0.6, 0.4, 0.78, 0.55, 0.66, 0.35, 0.7, 0.5];
  const step = [0, 1, 2, 2, 1, 2, 3, 2, 1, 0];
  const rows = Math.floor((h - 1.2) / 1.15);
  m.cube(at, [w, h, deep], look, Array.from({ length: rows }, (_, i): Mark => ({ at: [0.8 + step[i % 10]! * 0.6, 0.9 + i * 1.15], size: [(w - 3) * wide[i % 10]!, 0.5], color: strong[i] ?? line })));
}

export function database(m: Model, [x, y, z]: V, radius: number, looks: Paint[], each = 1.8) {
  looks.forEach((look, i) => m.drum([x, y + i * each, z], radius, each, look));
}

export function server(m: Model, at: V, [w, d]: [number, number], looks: Paint[], light: string, each = 1.9) {
  looks.forEach((look, i) =>
    m.cube([at[0], at[1] + i * each, at[2]], [w, each - 0.25, d], look, [
      ...[0, 1, 2].map((k): Mark => ({ at: [0.6 + k * 0.8, 0.6], size: [0.5, 0.5], color: light })),
      { at: [w - 3, 0.7], size: [2.3, 0.3], color: "#0c110d" },
    ]),
  );
}

export function person(m: Model, [x, y, z]: V, body: Paint, head: Paint, s = 1) {
  m.drum([x, y, z], 0.75 * s, 1.5 * s, body);
  m.ball([x, y + 2.15 * s, z], 0.68 * s, head);
}

export function phone(m: Model, at: V, [w, h]: [number, number], look: Paint, screen: string, marks: Mark[] = []) {
  m.cube(at, [w, h, 0.8], look, [{ at: [0.45, 0.45], size: [w - 0.9, h - 0.9], color: screen }, { at: [w / 2 - 0.7, 0.75], size: [1.4, 0.35], color: look.side }, ...marks]);
}

export function laptop(m: Model, [x, y, z]: V, [w, h, d]: V, look: Paint, screen: string, marks: Mark[] = []) {
  m.cube([x, y, z], [w, 0.6, d], look, [
    ...Array.from({ length: 3 }, (_, row) => Array.from({ length: 9 }, (_, k): Mark => ({ on: "top", at: [1 + (k * (w - 2)) / 9, 1.1 + row * 0.95], size: [(w - 2) / 9 - 0.25, 0.7], color: look.side }))).flat(),
    { on: "top", at: [w / 2 - 1.6, 4.4], size: [3.2, 1.3], color: look.side },
  ]);
  m.cube([x, y + 0.6, z - 0.5], [w, h, 0.5], INK, [{ at: [0.4, 0.4], size: [w - 0.8, h - 0.8], color: screen }, ...marks]);
}
/** A cloud, cut out of a thick sheet. It is 16 wide and 8 high. */
export const cloud = (m: Model, at: V, look: Paint) => m.cutout(at, [16, 8], 2.4, "M3.2 8a3.1 3.1 0 0 1-.5-6.15A4.9 4.9 0 0 1 11.6 1.9 3.3 3.3 0 0 1 13 8z", look);
/** A card with words, and the small corner that says who speaks. */
export function bubble(m: Model, [x, y, z]: V, [w, h]: [number, number], look: Paint, tail: number) {
  const r = 0.7;
  m.cutout([x, y, z], [w, h + 1.6], 0.7, `M${r} 0H${w - r}a${r} ${r} 0 0 1 ${r} ${r}V${h - r}a${r} ${r} 0 0 1-${r} ${r}H${tail + 1.8}L${tail} ${h + 1.6}V${h}H${r}a${r} ${r} 0 0 1-${r}-${r}V${r}a${r} ${r} 0 0 1 ${r}-${r}z`, look);
}
