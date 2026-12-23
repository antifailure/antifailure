/* The model: one whole application as four plates over each other, and its closed copy, drawn like an engineering drawing.
   From below: Postgres (every fine cell of `orders` is 1,000 rows, 6,000 cells are 5,999,697 orders), the queue, the service (its code), the pages.
   Three shafts go through all plates: sign in down to `customers`, checkout and the orders page down to `orders`. Requests run on wires through the slots.
   Tops are paper, faces a quiet green, ends deep green, edges ink. Black is what is locked. Only what moves is bright.
   draw(state, box) paints one moment and nothing else decides how it looks, so scrolling back shows the same picture again. */
import * as T from "three";
import { RUN } from "./run.js";

export const W = 36,
  D = 20,
  COPY = 53,
  SPLIT = -9,
  SLOT = 8.5,
  CARD = { x: -1.5, w: 10.6, h: 2.2, d: 0.36 },
  OUT = { x: 26, z: -4.5, s: 6 },
  RING = [19.4, 11.4],
  ROWS = 5999697,
  EACH = 1000;
export const REST = 3.3;
export const ORD = { x: -8, z: -9, nx: 100, nz: 60, px: 0.216, pz: 0.27 };
export const clamp = (v, a = 0, b = 1) => Math.min(b, Math.max(a, v)),
  ss = (a, b, v) => {
    const t = clamp((v - a) / (b - a));
    return t * t * (3 - 2 * t);
  },
  mix = (a, b, t) => a + (b - a) * t,
  line = (a, b, v) => clamp((v - a) / (b - a));
const rnd = (n) => {
  const s = Math.sin(n * 127.1 + 11.7) * 43758.5453;
  return s - Math.floor(s);
};
const css = (name) => {
  const c = document.createElement("canvas");
  c.width = c.height = 1;
  const x = c.getContext("2d", { willReadFrequently: true });
  x.fillStyle = getComputedStyle(document.querySelector(".hm")).getPropertyValue(name).trim() || "#000";
  x.fillRect(0, 0, 1, 1);
  const d = x.getImageData(0, 0, 1, 1).data;
  return new T.Color(d[0] / 255, d[1] / 255, d[2] / 255);
};
/* how far the black has come on each plate, from how far the rewrite has come. Below first, the pages last. */
const STEP = [
    [0.0, 0.14],
    [0.22, 0.42],
    [0.44, 0.66],
    [0.7, 0.97],
  ],
  GAP = [
    [0.05, 0.3],
    [0.36, 0.54],
    [0.58, 0.8],
  ];
export const climb = (hit, i) => (hit <= 0 ? 0 : Math.max(i ? 0 : 0.02, line(STEP[i][0], STEP[i][1], hit)));
// the black spreads from the slot of the checkout over the plate
const wave = (x, z) => Math.hypot((x - CARD.x) / 19.5, (z - SLOT) / 18.5) / 1.42,
  WAVE = `float wave(vec2 p) { return length(vec2((p.x + ${(-CARD.x).toFixed(1)}) / 19.5, (p.y - ${SLOT}) / 18.5)) / 1.42; }`;

const FACE = /* glsl */ `
  varying vec2 vQ; varying vec2 vDim; varying vec3 vN; varying float vInk; varying vec3 vCol; varying float vFlat; varying float vSoft; varying vec3 vWipe;
  uniform vec3 uPaper, uInk, uEdge, uSide, uDeep; uniform float uNight, uLine, uFog;
  ${WAVE}
  float shade(vec3 w) { return smoothstep(0., .008, w.z * 1.008 - (w.x > 90. ? 0. : wave(w.xy))); }
  void main() {
    vec2 w = max(fwidth(vQ), vec2(1e-5)), d = min(vQ, vDim - vQ) / w, px = vDim / w;
    float line = 1. - smoothstep(uLine - .5, uLine + .5, min(d.x, d.y)); line *= mix(.12, 1., smoothstep(2.2, 9., min(px.x, px.y)));
    float ink = vWipe.z < 0. ? vInk : shade(vWipe);
    vec3 n = normalize(vN); float top = step(.5, abs(n.y)), side = step(.5, abs(n.x));
    vec3 drawn = mix(mix(vCol, mix(uPaper, vCol, .16), top), mix(uSide, vCol, .1), side), flatly = vCol * mix(1., .8, side);
    vec3 green = mix(drawn, flatly, vFlat), black = (vWipe.z < 0. ? uInk : mix(uDeep, vCol * vec3(.3, .52, .38), mix(.25, .5, top))) * mix(1., .72, side) + uNight * mix(mix(.04, .1, top), .0, side);
    vec3 edge = mix(uEdge, mix(vec3(.4, .66, .5), vec3(.5, .58, .54), uNight), ink);
    gl_FragColor = vec4(mix(mix(mix(green, black, ink), edge, line * mix(.62, .55, ink) * (1. - vSoft)), uPaper, uFog), 1.);
  }`;

// where a piece of a plate is. When the copy takes itself apart, each plate goes in three parts.
const PLACE = /* glsl */ `
  uniform vec4 uP[4]; uniform vec4 uC; uniform float uDown, uClean;
  // small screens: a plate leaves as one piece, it shrinks into its middle
  float whole(float pl) { return uClean > .5 ? 1. - smoothstep(0., 1., clamp((uDown - (3. - floor(pl + .5)) * 3.) / 3., 0., 1.)) : 1.; }
  float climbOf(float pl) { return pl < .5 ? uC.x : pl < 1.5 ? uC.y : pl < 2.5 ? uC.z : uC.w; }
  float leaving(float pl, float x) { return clamp(uDown - ((3. - floor(pl + .5)) * 3. + (x < -9. ? 0. : x < 5. ? 1. : 2.)), 0., 1.); }`;
const PIECE = /* glsl */ `
  attribute vec3 aPos, aSize, aCol; attribute vec4 aK; attribute float aR; uniform float uHit, uMade; uniform vec3 uPale;
  varying vec2 vQ; varying vec2 vDim; varying vec3 vN; varying float vInk; varying vec3 vCol; varying float vFlat; varying float vSoft; varying vec3 vWipe;
  ${PLACE}
  void main() {
    vec4 P = uP[int(aK.x + .5)]; float c = climbOf(aK.x), scale = P.w, kind = aK.w, turn = 0.; vec3 p = aPos; vInk = 0.; vSoft = 0.; vFlat = 0.; vWipe = vec3(0., 0., -1.);
    if (kind < 1.5 || kind > 2.5) { vWipe = vec3(aPos.xz, aK.y > .5 ? c * 1.02 - .001 : -1.); vSoft = kind < .5 || kind > 3.5 ? 0. : kind < 1.5 ? mix(.62, .88, uClean) : .75 * uClean; }
    else if (kind < .5) vInk = aK.y * step(aK.z, c * 1.02 - .001);
    else if (kind < 1.5) { float t = clamp((c * 1.22 - aK.z) / .2, 0., 1.) * aK.y; turn = t < .5 ? t * 3.14159 : (t - 1.) * 3.14159; vInk = step(.5, t); p.y += sin(t * 3.14159) * .55; vSoft = .62; }
    else if (kind < 2.5) { scale *= smoothstep(aK.z, aK.z + .05, c * 1.05); vFlat = 1.; }
    else if (kind < 3.5) { float t = clamp((uHit * 1.07 - aK.z) / .06, 0., 1.); turn = t < .5 ? t * 3.14159 : (t - 1.) * 3.14159; vInk = step(.5, t); p.y += sin(t * 3.14159) * (.35 + 2.6 * aR * aR * aR); }
    else if (kind < 4.5) vWipe = vec3(aPos.xz, aK.y > .5 ? c * 1.02 - .001 : -1.);
    else vInk = step(.0001, c);
    float all = whole(aK.x), r = uClean > .5 ? 0. : leaving(aK.x, aPos.x); p.xz *= all; if (all < .02) scale = 0.; scale *= 1. - smoothstep(.3, .9, r + aR * .3 * step(.001, r)); p.y += r * r * 6.;
    vec3 size = aSize * (scale > 0. ? mix(1., scale, step(scale, .999)) : 0.), q = position * size * vec3(all, 1., all), n = normal; float cs = cos(turn), sn = sin(turn);
    q.yz = mat2(cs, sn, -sn, cs) * q.yz; n.yz = mat2(cs, sn, -sn, cs) * n.yz; vN = n;
    if (vWipe.z >= 0.) vWipe.xy = aK.x < .5 ? vec2(99.) : aPos.xz + position.xz * aSize.xz;
    vec3 an = abs(normal); vDim = an.x > .5 ? size.zy : an.y > .5 ? size.xz : size.xy; vQ = ((an.x > .5 ? position.zy : an.y > .5 ? position.xz : position.xy) + .5) * vDim;
    vCol = mix(aCol, uPale, uMade * .5 * (1. - vFlat));
    gl_Position = scale <= 0. ? vec4(2., 2., 2., 1.) : projectionMatrix * viewMatrix * vec4(p + q + P.xyz, 1.);
  }`;
// words printed on the plates
const PRINT = /* glsl */ `
  attribute vec3 aPos; attribute vec2 aDim; attribute vec4 aUv; attribute vec3 aK; uniform float uSite; varying vec2 vU; varying vec4 vL; varying float vA;
  ${PLACE}
  void main() { vec4 P = uP[int(aK.x + .5)]; float all = whole(aK.x); vec3 q = (aPos + vec3(position.x * aDim.x, 0., -position.y * aDim.y)) * vec3(all, 1., all); vU = aUv.xy + (position.xy + .5) * aUv.zw; vL = vec4(aK.x < .5 ? vec2(99.) : q.xz, aK.y > .5 ? climbOf(aK.x) * 1.02 - .001 : -1., 0.); float r = uClean > .5 ? 0. : leaving(aK.x, aPos.x); vA = 1. - step(.001, r); if (all < .1) vA = 0.;
    bool off = (aK.z > .5 && abs(aK.z - 1. - uSite) > .5) || P.w <= .5; vec4 g = projectionMatrix * viewMatrix * vec4(q + P.xyz, 1.); g.z -= .0006; gl_Position = off ? vec4(2., 2., 2., 1.) : g; }`;
const PRINTED = /* glsl */ `varying vec2 vU; varying vec4 vL; varying float vA; uniform sampler2D uT; uniform vec3 uInk, uPaper; uniform float uFog; ${WAVE} float shade(vec3 w) { return smoothstep(0., .008, w.z * 1.008 - (w.x > 90. ? 0. : wave(w.xy))); } void main() { float a = texture2D(uT, vU).r * vA * (1. - uFog); if (a < .02) discard; gl_FragColor = vec4(mix(uInk, uPaper, vL.z < 0. ? 0. : shade(vL.xyz)), a); }`;

const BOX = /* glsl */ `
  attribute vec3 aPos, aSize, aCol; attribute float aInk;
  varying vec2 vQ; varying vec2 vDim; varying vec3 vN; varying float vInk; varying vec3 vCol; varying float vFlat; varying float vSoft; varying vec3 vWipe;
  void main() { vN = normal; vWipe = vec3(0., 0., -1.); vInk = max(aInk, 0.); vFlat = aInk < 0. ? 1. : 0.; vCol = aCol; vSoft = 0.; vec3 an = abs(normal); vDim = an.x > .5 ? aSize.zy : an.y > .5 ? aSize.xz : aSize.xy; vQ = ((an.x > .5 ? position.zy : an.y > .5 ? position.xz : position.xy) + .5) * vDim;
    gl_Position = aSize.x <= 0. ? vec4(2., 2., 2., 1.) : projectionMatrix * viewMatrix * vec4(aPos + position * aSize, 1.); }`;
const LINE = /* glsl */ `
  attribute vec3 aA, aB; attribute vec4 aCol; attribute float aW; uniform vec2 uRes; varying vec4 vC;
  void main() { vC = aCol; vec4 a = projectionMatrix * viewMatrix * vec4(aA, 1.), b = projectionMatrix * viewMatrix * vec4(aB, 1.); vec2 d = (b.xy - a.xy) * uRes; float l = max(length(d), 1e-4); vec2 n = vec2(-d.y, d.x) / l;
    vec4 p = mix(a, b, position.x + .5); p.xy += n * position.y * aW * 2. / uRes; p.z -= .0004; gl_Position = aCol.a <= 0. ? vec4(2., 2., 2., 1.) : p; }`;

const attr = (g, name, n, size, arr) => {
  const a = new T.InstancedBufferAttribute(arr ? new Float32Array(arr) : new Float32Array(n * size), size);
  g.setAttribute(name, a);
  return a;
};
const live = (a) => {
  a.setUsage(T.DynamicDrawUsage);
  return a;
};
const inst = (n) => {
  const b = new T.BoxGeometry(1, 1, 1),
    g = new T.InstancedBufferGeometry();
  g.setIndex([...b.index.array]);
  g.setAttribute("position", b.attributes.position);
  g.setAttribute("normal", b.attributes.normal);
  g.instanceCount = n;
  return g;
};
const quad = () => {
  const g = new T.InstancedBufferGeometry(),
    q = new T.PlaneGeometry(1, 1);
  g.index = q.index;
  g.setAttribute("position", q.attributes.position);
  return g;
};

/* ---- what lies on the plates. Sizes in units, x to the right, z to the front. */
const SHEETS = [
    [-17.2, -9.8, 0],
    [-7.4, 4.4, 1],
    [6, 17.2, 1],
  ],
  SHZ = [-9, 7.5];
const NAMES = RUN;
// next/font gives the families names of its own, so they are read from the page
const family = (name, last) =>
  `${getComputedStyle(document.querySelector(".hm")).getPropertyValue(name).trim() || last}, ${last}`;
const sans = () => family("--font-geist-sans", "sans-serif"),
  mono = () => family("--font-geist-mono", "monospace");
export const NAMEROW = (i) => -1.9 + i * 1.9,
  SPENT = [0.92, 0.7, 0.58, 0.4, 0.3];
const build = (C) => {
  const B = [],
    P = [],
    kinds = { plain: 0, tile: 1, token: 2, cell: 3, wipe: 4, tray: 5 };
  const box = (pl, x0, x1, y0, y1, z0, z1, col, kind = "wipe", ord, r = 0) => {
    const x = (x0 + x1) / 2,
      z = (z0 + z1) / 2;
    B.push([
      x,
      (y0 + y1) / 2,
      z,
      x1 - x0,
      y1 - y0,
      z1 - z0,
      col,
      pl,
      x > SPLIT ? 1 : 0,
      ord ?? wave(x, z),
      kinds[kind],
      r,
    ]);
  };
  const say = (pl, x, z, size, text, o = {}) =>
    P.push({
      pl,
      x,
      z,
      y: o.y ?? 0.02,
      size,
      text,
      mono: !!o.mono,
      site: o.site || 0,
      end: !!o.end,
      w: o.weight || 500,
    });
  // the ground of a plate: tiles of one unit, with slots for the requests, and nothing where something else lies
  const holes = (x) => (x > -16 && x < -11) || (x > -7 && x < 4) || (x > 7 && x < 16);
  const ground = (pl, taken) => {
    for (let i = -18; i < 18; i++)
      for (let j = -10; j < 10; j++) {
        const x = i + 0.5,
          z = j + 0.5;
        if ((pl > 0 && j === 8 && holes(x)) || taken(x, z)) continue;
        box(pl, i, i + 1, -0.42, 0, j, j + 1, C.front, "tile", Math.min(1, wave(x, z)), rnd(i * 31 + j * 7 + pl));
      }
  };
  // 3: the pages
  const sheet = (x, z) => SHEETS.some(([a, b]) => x > a + 0.3 && x < b - 0.3 && z > SHZ[0] + 0.3 && z < SHZ[1] - 0.6);
  ground(3, sheet);
  for (const [a, b] of SHEETS) box(3, a, b, -0.4, 0.2, SHZ[0], SHZ[1], C.pale);
  const field = (a, b, z, name) => {
    box(3, a, b, 0.2, 0.34, z, z + 1.45, C.pale);
    say(3, a + 0.35, z + 1.08, 0.98, name, { y: 0.37, weight: 400 });
  };
  say(3, -16.6, -6.7, 1.75, "Sign in", { y: 0.23 });
  field(-16.6, -10.4, -5.4, "Email");
  field(-16.6, -10.4, -3.5, "Password");
  box(3, -16.6, -10.4, 0.2, 0.6, -1.4, 0.2, C.side);
  for (let i = 0; i < 9; i++)
    box(3, -16.6, -16.6 + 6.2 * (0.45 + 0.5 * rnd(i + 90)), 0.2, 0.26, 1.4 + i * 0.62, 1.62 + i * 0.62, C.front);
  say(3, -6.8, -6.7, 1.75, "Checkout", { y: 0.23 });
  field(-6.8, 3.8, -5.6, "Name");
  field(-6.8, 3.8, -3.8, "Email");
  field(-6.8, 3.8, -2, "Card");
  for (let r = 0; r < 3; r++) {
    const z = 0.1 + r * 1.55;
    for (let i = 0; i < 4; i++)
      for (let j = 0; j < 4; j++)
        box(
          3,
          -6.8 + i * 0.31,
          -6.52 + i * 0.31,
          0.2,
          0.26 + 0.34 * rnd(r * 16 + i * 4 + j),
          z + j * 0.31,
          z + j * 0.31 + 0.28,
          rnd(r * 77 + i * 5 + j) > 0.5 ? C.front : C.side,
          "plain",
        );
    box(3, -5.1, -5.1 + 3 + 2.6 * rnd(r + 5), 0.2, 0.27, z + 0.2, z + 0.48, C.side);
    box(3, -5.1, -5.1 + 2 + 2 * rnd(r + 9), 0.2, 0.25, z + 0.76, z + 0.98, C.front);
    box(3, 2.4, 3.8, 0.2, 0.27, z + 0.2, z + 0.48, C.side);
  }
  say(3, 6.6, -6.7, 1.75, "Orders", { y: 0.23 });
  say(3, 6.6, -4.55, 0.9, "Customer", { y: 0.23, weight: 400 });
  say(3, 14.4, -4.55, 0.9, "Spent", { y: 0.23, weight: 400 });
  box(3, 6.6, 16.6, 0.2, 0.23, -4.1, -4.04, C.side);
  for (let i = 0; i < 5; i++) {
    const z = NAMEROW(i);
    say(3, 6.6, z, 0.94, NAMES.production[i][0], { y: 0.24, site: 1 });
    say(3, 6.6, z, 0.94, NAMES.twin[i][0], { y: 0.24, site: 2 });
    box(3, 14.75, 14.75 + 1.95 * SPENT[i], 0.2, 0.36, z - 0.62, z - 0.02, C.front);
    box(3, 6.6, 16.6, 0.2, 0.22, z + 0.62, z + 0.66, C.side);
  }
  // 2: the service, its code line by line
  const MOD = [
    [-17, -10, "auth.ts"],
    [-7.2, 4.2, "checkout.ts"],
    [6.2, 17, "orders.ts"],
  ];
  ground(2, (x, z) => MOD.some(([a, b]) => x > a + 0.4 && x < b - 0.4 && z > -8.6 && z < 6.8));
  MOD.forEach(([a, b, name], m) => {
    box(2, a, b, -0.4, 0.3, -9, 7.2, C.pale);
    say(2, a + 0.5, -7.35, 1.4, name, { y: 0.33, mono: 1 });
    let ind = 0;
    for (let k = 0; k < 24; k++) {
      const z = -6.4 + k * 0.56,
        s = m * 100 + k * 9;
      if (rnd(s) > 0.93) continue;
      ind = clamp(ind + (rnd(s + 1) > 0.62 ? 1 : rnd(s + 1) < 0.34 ? -1 : 0), 0, 3);
      let x = a + 1.4 + ind * 0.7;
      box(2, a + 0.5, a + 0.8, 0.3, 0.36, z, z + 0.24, C.side);
      const n = 1 + Math.floor(rnd(s + 2) * 4);
      for (let q = 0; q < n; q++) {
        const w = 0.6 + rnd(s + 3 + q) * 2;
        if (x + w > b - 0.5) break;
        box(
          2,
          x,
          x + w,
          0.3,
          0.38 + 0.3 * rnd(s + q * 3),
          z,
          z + 0.32,
          rnd(s + 5 + q) > 0.7 ? C.side : C.front,
          "plain",
        );
        x += w + 0.28;
      }
    }
  });
  // 1: the queue. Lanes with places. They are empty as long as Postgres answers.
  ground(1, () => false);
  for (let i = 0; i < 32; i++) {
    const x = -16.6 + i * 1.07;
    if (Math.abs(x - SPLIT) < 0.75) continue;
    box(1, x - 0.4, x - 0.37, 0, 0.12, -9, 7.4, C.side);
    box(1, x + 0.37, x + 0.4, 0, 0.12, -9, 7.4, C.side);
    for (let j = 0; j < 22; j++) {
      const z = 6.9 - j * 0.74;
      box(1, x - 0.26, x + 0.26, 0, 0.05, z - 0.27, z + 0.27, C.front, "wipe");
      if (x > SPLIT)
        box(
          1,
          x - 0.27,
          x + 0.27,
          0.05,
          0.5,
          z - 0.29,
          z + 0.29,
          C.live,
          "token",
          clamp(j / 23 + rnd(i * 3) * 0.12 - 0.05, 0, 0.94),
        );
    }
  }
  // 0: Postgres. Tables and indexes are fields of cells in trays.
  const cells = (x0, z0, nx, nz, px, pz, hi, seed, own) => {
    box(0, x0 - 0.16, x0 + nx * px + 0.16, -0.4, 0.14, z0 - 0.16, z0 + nz * pz + 0.16, C.side, "tray", 0);
    for (let j = 0; j < nz; j++)
      for (let i = 0; i < nx; i++) {
        const n = seed + j * 131 + i,
          low = Math.sin(i * 0.21 + seed) * Math.sin(j * 0.33 + seed * 0.7),
          h = hi * (0.35 + 0.3 * rnd(n) + 0.35 * (low * 0.5 + 0.5));
        box(
          0,
          x0 + i * px,
          x0 + (i + 1) * px - px * 0.07,
          0.14,
          0.14 + h,
          z0 + j * pz,
          z0 + (j + 1) * pz - pz * 0.07,
          rnd(n * 1.7) > 0.5 ? C.front : C.front2,
          "cell",
          own ? clamp(1 - (j + 0.5) / nz + (rnd(n + 3) - 0.5) * 0.05, 0.004, 0.996) : 9,
          rnd(n + 9),
        );
      }
  };
  const near = (x, z, a, b, c, d) => x > a && x < b && z > c && z < d;
  ground(
    0,
    (x, z) =>
      near(x, z, -17.1, -10.1, -8.7, 6.9) || near(x, z, -7.9, 13.6, -8.7, 6.9) || near(x, z, 14.4, 17.6, -8.7, 6.9),
  );
  cells(-17.1, ORD.z, 26, 60, 0.27, 0.27, 0.34, 11, false);
  cells(ORD.x, ORD.z, ORD.nx, ORD.nz, ORD.px, ORD.pz, 0.42, 5, true);
  cells(14.3, ORD.z, 5, 60, 0.27, 0.27, 0.8, 23, true);
  cells(16.25, ORD.z, 5, 60, 0.27, 0.27, 0.6, 37, true);

  return { B, P };
};

export class Model {
  constructor(canvas, keep = false, words = true) {
    this.r = new T.WebGLRenderer({
      canvas,
      antialias: true,
      alpha: true,
      preserveDrawingBuffer: keep,
      powerPreference: "high-performance",
    });
    this.r.autoClear = false;
    this.r.setClearColor(0, 0);
    this.scene = new T.Scene();
    this.cam = new T.OrthographicCamera(-1, 1, 1, -1, -400, 400);
    this.v = new T.Vector3();
    const C = (this.C = {
      front: css("--m-front"),
      front2: css("--m-front-2"),
      pale: css("--m-pale"),
      side: css("--m-side"),
      live: css("--m-live"),
      out: css("--c-1"),
      mark: css("--pg-mark"),
      ink: css("--pg-ink"),
      paper: new T.Color(1, 1, 1),
    });
    this.common = {
      uPaper: { value: C.paper },
      uInk: { value: C.ink },
      uEdge: { value: new T.Color(0.06, 0.13, 0.09) },
      uSide: { value: C.side },
      uNight: { value: 0 },
      uDeep: { value: new T.Color(0.035, 0.2, 0.105) },
      uLine: { value: 0.5 },
      uFog: { value: 0 },
    };
    const { B, P } = build(C),
      n = B.length,
      g = inst(n);
    this.count = n;
    attr(
      g,
      "aPos",
      n,
      3,
      B.flatMap((b) => [b[0], b[1], b[2]]),
    );
    attr(
      g,
      "aSize",
      n,
      3,
      B.flatMap((b) => [b[3], b[4], b[5]]),
    );
    attr(
      g,
      "aCol",
      n,
      3,
      B.flatMap((b) => [b[6].r, b[6].g, b[6].b]),
    );
    attr(
      g,
      "aK",
      n,
      4,
      B.flatMap((b) => [b[7], b[8], b[9], b[10]]),
    );
    attr(
      g,
      "aR",
      n,
      1,
      B.map((b) => b[11]),
    );
    const pg = quad(),
      tex = this.print(pg, P),
      V4 = T.Vector4;
    this.sites = [0, 1].map((s) => {
      const u = {
          ...this.common,
          uP: { value: [0, 1, 2, 3].map(() => new V4()) },
          uC: { value: new V4() },
          uHit: { value: 0 },
          uDown: { value: 0 },
          uMade: { value: s },
          uPale: { value: C.pale },
          uSite: { value: s },
          uT: { value: tex },
          uClean: { value: 0 },
          uFog: { value: 0 },
        },
        add = (geo, m) => {
          const q = new T.Mesh(geo, m);
          q.frustumCulled = false;
          this.scene.add(q);
          return q;
        };
      const a = add(g, new T.ShaderMaterial({ uniforms: u, vertexShader: PIECE, fragmentShader: FACE })),
        b = add(
          pg,
          new T.ShaderMaterial({
            uniforms: u,
            vertexShader: PRINT,
            fragmentShader: PRINTED,
            transparent: true,
            depthWrite: false,
            side: T.DoubleSide,
          }),
        );
      b.renderOrder = 1;
      return { u, a, b, sql: this.sql(words), card: this.card() };
    });
    this.boxes(1500);
    this.lines(420);
    this.arrow();
    this.w = this.h = 0;
  }
  // every word on the plates, written once into one picture
  print(g, P) {
    const S = 64,
      c = document.createElement("canvas");
    c.width = 2048;
    c.height = 1024;
    const tex = new T.CanvasTexture(c);
    tex.anisotropy = 8;
    tex.generateMipmaps = true;
    tex.minFilter = T.LinearMipmapLinearFilter;
    const n = P.length,
      pos = attr(g, "aPos", n, 3),
      dim = attr(g, "aDim", n, 2),
      uv = attr(g, "aUv", n, 4),
      k = attr(g, "aK", n, 3);
    g.instanceCount = n;
    const write = () => {
      const x = c.getContext("2d");
      x.fillStyle = "#000";
      x.fillRect(0, 0, 2048, 1024);
      x.fillStyle = "#fff";
      x.textBaseline = "alphabetic";
      let px = 4,
        py = 4,
        row = 0;
      P.forEach((p, i) => {
        x.font = `${p.w} ${p.size * S}px ${p.mono ? mono() : sans()}`;
        const w = Math.ceil(x.measureText(p.text).width) + 8,
          h = Math.ceil(p.size * S * 1.3);
        if (px + w > 2044) {
          px = 4;
          py += row + 4;
          row = 0;
        }
        x.fillText(p.text, px + 4, py + p.size * S);
        const W2 = w / S,
          H2 = h / S;
        pos.array.set([p.x + (p.end ? -W2 / 2 : W2 / 2), p.y, p.z - p.size + H2 / 2], i * 3);
        dim.array.set([W2, H2], i * 2);
        uv.array.set([px / 2048, 1 - (py + h) / 1024, w / 2048, h / 1024], i * 4);
        k.array.set([p.pl, p.x > SPLIT ? 1 : 0, p.site], i * 3);
        px += w + 4;
        row = Math.max(row, h);
      });
      for (const a of [pos, dim, uv, k]) a.needsUpdate = true;
      tex.needsUpdate = true;
    };
    write();
    Promise.all([
      document.fonts?.load(`500 60px ${sans()}`),
      document.fonts?.load(`400 60px ${sans()}`),
      document.fonts?.load(`500 60px ${mono()}`),
    ]).then(write, () => {});
    return tex;
  }
  boxes(n) {
    const g = inst(n);
    this.bx = {
      n,
      i: 0,
      g,
      p: live(attr(g, "aPos", n, 3)),
      s: live(attr(g, "aSize", n, 3)),
      c: live(attr(g, "aCol", n, 3)),
      k: live(attr(g, "aInk", n, 1)),
    };
    const m = new T.Mesh(g, new T.ShaderMaterial({ uniforms: this.common, vertexShader: BOX, fragmentShader: FACE }));
    m.frustumCulled = false;
    this.scene.add(m);
  }
  lines(n) {
    const g = quad();
    this.ln = {
      n,
      i: 0,
      g,
      a: live(attr(g, "aA", n, 3)),
      b: live(attr(g, "aB", n, 3)),
      c: live(attr(g, "aCol", n, 4)),
      w: live(attr(g, "aW", n, 1)),
    };
    this.res = { value: new T.Vector2(1, 1) };
    const m = new T.Mesh(
      g,
      new T.ShaderMaterial({
        uniforms: { uRes: this.res },
        vertexShader: LINE,
        fragmentShader: "varying vec4 vC; void main() { gl_FragColor = vC; }",
        transparent: true,
        side: T.DoubleSide,
      }),
    );
    m.frustumCulled = false;
    m.renderOrder = 2;
    this.scene.add(m);
  }
  // the one line of the pull request, a bar as long as the table
  sql(words) {
    const c = document.createElement("canvas");
    c.width = 2048;
    c.height = 134;
    const tex = new T.CanvasTexture(c);
    tex.anisotropy = 8;
    tex.generateMipmaps = true;
    tex.minFilter = T.LinearMipmapLinearFilter;
    const write = () => {
      const x = c.getContext("2d");
      x.fillStyle = "#000";
      x.fillRect(0, 0, 2048, 134);
      if (words) {
        x.fillStyle = "#fff";
        x.font = `500 58px ${mono()}`;
        x.textBaseline = "middle";
        const s = "ALTER TABLE orders ALTER COLUMN total_cents TYPE bigint;",
          w = x.measureText(s).width;
        x.save();
        x.translate(1024, 69);
        x.scale(1950 / w, 1.12);
        x.textAlign = "center";
        x.fillText(s, 0, 0);
        x.restore();
      }
      tex.needsUpdate = true;
    };
    write();
    document.fonts?.load(`500 57px ${mono()}`).then(write, () => {});
    const m = new T.Mesh(
      new T.BoxGeometry(26, 1.7, 0.7),
      new T.ShaderMaterial({
        uniforms: { ...this.common, uT: { value: tex }, uInvert: { value: 0 } },
        vertexShader:
          "varying vec2 vU; varying vec3 vN; void main() { vU = uv; vN = normal; gl_Position = projectionMatrix * viewMatrix * modelMatrix * vec4(position, 1.); }",
        fragmentShader:
          "varying vec2 vU; varying vec3 vN; uniform sampler2D uT; uniform float uInvert; uniform vec3 uInk, uPaper; void main() { float t = vN.z > .5 ? texture2D(uT, vU).r : 0.; vec3 a = uInk + (vN.y > .5 ? .1 : 0.), b = uPaper * (abs(vN.x) > .5 ? .78 : vN.y > .5 ? .9 : 1.); gl_FragColor = vec4(mix(mix(a, uPaper, t), mix(b, uInk, t), uInvert), 1.); }",
      }),
    );
    m.frustumCulled = false;
    m.visible = false;
    this.scene.add(m);
    return m;
  }
  /* The button of the checkout page. Pressed, it becomes the request and falls through the plates. It says the same thing in another language on every floor,
     and the plate it passes through is the line where the words change: above it the old ones, below it the new ones. */
  card() {
    if (!this.cardTex) {
      const c = document.createElement("canvas"),
        cw = 1408,
        ch = 292,
        says = [
          ["Place order", 0],
          ["POST /checkout", 1],
          ["createOrder()", 1],
          ["INSERT INTO orders", 1],
        ];
      c.width = cw;
      c.height = ch * 4;
      const tex = (this.cardTex = new T.CanvasTexture(c));
      tex.anisotropy = 8;
      tex.generateMipmaps = true;
      tex.minFilter = T.LinearMipmapLinearFilter;
      const write = () => {
        const x = c.getContext("2d");
        x.fillStyle = "#000";
        x.fillRect(0, 0, cw, ch * 4);
        x.fillStyle = "#fff";
        x.textBaseline = "middle";
        x.textAlign = "center";
        says.forEach(([s, m], i) => {
          x.font = m ? `500 118px ${mono()}` : `500 142px ${sans()}`;
          x.fillText(s, cw / 2, ch * i + ch / 2 + 6);
        });
        tex.needsUpdate = true;
      };
      write();
      Promise.all([document.fonts?.load(`500 118px ${sans()}`), document.fonts?.load(`500 118px ${mono()}`)]).then(
        write,
        () => {},
      );
    }
    const m = new T.Mesh(
      new T.BoxGeometry(CARD.w, CARD.h, CARD.d),
      new T.ShaderMaterial({
        uniforms: {
          ...this.common,
          uT: { value: this.cardTex },
          uCut: { value: new T.Vector3() },
          uBlack: { value: 0 },
          uGo: { value: 0 },
          uLive: { value: this.C.live },
          uFace: { value: this.C.out },
        },
        vertexShader:
          "varying vec2 vU; varying vec3 vN; varying float vY; void main() { vU = uv; vN = normal; vec4 w = modelMatrix * vec4(position, 1.); vY = w.y; gl_Position = projectionMatrix * viewMatrix * w; }",
        fragmentShader: `varying vec2 vU; varying vec3 vN; varying float vY; uniform sampler2D uT; uniform vec3 uCut, uInk, uPaper, uLive, uFace, uSide; uniform float uBlack, uGo, uNight;
        void main() { float front = step(.5, vN.z), end = step(.5, abs(vN.x)), row = uGo > .5 ? step(vY, uCut.x) + step(vY, uCut.y) + step(vY, uCut.z) : 0.; float t = front * texture2D(uT, vec2(vU.x, (3. - row + clamp(vU.y, .01, .99)) / 4.)).r;
          vec2 dim = end > .5 ? vec2(${CARD.d}, ${CARD.h}) : front > .5 ? vec2(${CARD.w}, ${CARD.h}) : vec2(${CARD.w}, ${CARD.d}), w = max(fwidth(vU), vec2(1e-5)), d = min(vU, 1. - vU) / w; float edge = 1. - smoothstep(.6, 1.6, min(d.x, d.y)), near = min(abs(vY - uCut.x), min(abs(vY - uCut.y), abs(vY - uCut.z))), cut = uGo * (1. - smoothstep(.05, .1, near));
          vec3 face = mix(mix(uFace, uPaper, .55 * step(.5, abs(vN.y))), uSide, end), day = mix(face, uInk, max(t, edge * .85)), night = mix(uInk + (abs(vN.y) > .5 ? .1 : .0) + .05 * uNight, uPaper, max(t, edge * .7)); gl_FragColor = vec4(mix(mix(day, night, uBlack), uLive, cut * (1. - uBlack)), 1.); }`,
      }),
    );
    m.frustumCulled = false;
    m.visible = false;
    this.scene.add(m);
    return m;
  }
  // the pointer of the agent, lying over the page like on a screen
  arrow() {
    const p = [
        [0, 0],
        [0, 1.62],
        [0.38, 1.27],
        [0.66, 1.9],
        [0.98, 1.76],
        [0.71, 1.14],
        [1.2, 1.1],
      ],
      mk = (grow, col, d) => {
        const cx = 0.45,
          cy = 1,
          s = new T.Shape(
            p.map(([x, y]) => {
              const l = Math.hypot(x - cx, y - cy);
              return new T.Vector2(x + ((x - cx) / l) * grow, -(y + ((y - cy) / l) * grow));
            }),
          ),
          g = new T.ExtrudeGeometry(s, { depth: d, bevelEnabled: false });
        g.rotateX(-Math.PI / 2);
        const m = new T.Mesh(g, new T.MeshBasicMaterial({ color: col, side: T.DoubleSide }));
        m.frustumCulled = false;
        return m;
      };
    this.ptr = new T.Group();
    const a = mk(0.17, new T.Color(1, 1, 1), 0.1),
      b = mk(0, this.C.ink, 0.16);
    a.renderOrder = 3;
    b.renderOrder = 4;
    for (const m of [a, b]) {
      m.material.depthTest = false;
      m.material.transparent = true;
    }
    this.ptr.add(a, b);
    this.ptr.scale.setScalar(1.25);
    this.ptr.visible = false;
    this.scene.add(this.ptr);
  }
  size(w, h, dpr) {
    if (w === this.w && h === this.h && dpr === this.d) return;
    this.w = w;
    this.h = h;
    this.d = dpr;
    this.r.setPixelRatio(dpr);
    this.r.setSize(w, h, false);
    this.common.uLine.value = Math.max(0.5, 0.36 * dpr);
  }
  // ink: 0 drawn like a plate, 1 black, -1 one flat colour
  box(x, y, z, sx, sy, sz, col, ink = 0) {
    const b = this.bx,
      i = b.i;
    if (i >= b.n || sx <= 0 || sy <= 0) return;
    b.p.array.set([x, y, z], i * 3);
    b.s.array.set([sx, sy, sz], i * 3);
    b.c.array[i * 3] = col.r;
    b.c.array[i * 3 + 1] = col.g;
    b.c.array[i * 3 + 2] = col.b;
    b.k.array[i] = ink;
    b.i++;
  }
  line(ax, ay, az, bx, by, bz, col, alpha = 1, w = 1) {
    const l = this.ln,
      i = l.i;
    if (i >= l.n || alpha <= 0) return;
    l.a.array.set([ax, ay, az], i * 3);
    l.b.array.set([bx, by, bz], i * 3);
    l.c.array.set([col.r, col.g, col.b, alpha], i * 4);
    l.w.array[i] = w * this.d;
    l.i++;
  }

  /* The wires through the slots and the requests on them. Requests go down on one wire and answers come up on the next.
     When `orders` is locked, the requests over it stay on their wire, one on top of the other, from the table up to the page. */
  wires(o, S, ink) {
    const { C } = this,
      { Y, x, z } = o;
    for (let i = 0; i < 24; i++) {
      const sh = i < 5 ? 0 : i < 15 ? 1 : 2,
        wx = sh === 0 ? -15.5 + i : sh === 1 ? -6 + (i - 5) : 7.5 + (i - 15),
        up = i % 2 === 1,
        waits = sh > 0;
      if ((sh === 1 && o.solo) || (S.clean && (i % 4 > 1 || o.fog > 0.4))) continue;
      for (let g = 0; g < 3; g++) {
        if (o.show[g] <= 0 || o.show[g + 1] <= 0) continue;
        const dx = x[g],
          dz = z[g];
        if (Math.abs(x[g] - x[g + 1]) + Math.abs(z[g] - z[g + 1]) > 0.3) continue;
        const y0 = Y[g] + 0.04,
          y1 = Y[g + 1] - 0.42,
          L = y1 - y0;
        if (L < 1) continue;
        const X = dx + wx,
          Z = dz + SLOT,
          f = waits ? line(GAP[g][0] + rnd(i + g * 7) * 0.05, GAP[g][1], o.hit) : 0,
          base = g === 0 && waits && o.hit > 0 ? (sh === 1 && o.card >= 1 ? 4.5 : 2.4) : 0.1;
        this.line(X, y0, Z, X, y1 + 0.5, Z, ink, 0.34, 1);
        const pitch = 1.12,
          high = f * (L - base),
          full = Math.floor(high / pitch + 0.001);
        if (waits && !up && (g || !o.quiet))
          for (let q = 0; q < full; q++) this.box(X, y0 + base + 0.5 + q * pitch, Z, 0.46, 0.92, 0.46, C.live, -1);
        if (f >= 1 || (up && waits && o.hit > (g ? GAP[g][0] : 0))) continue;
        const n = Math.max(1, Math.round(L / 4.2));
        for (let q = 0; q < n; q++) {
          let d = ((((q + rnd(i * 5 + g * 3)) / n + ((up ? 1 : -1) * o.flow * (5.4 + rnd(i) * 1.6)) / L) % 1) + 1) % 1;
          d = d * (L - 1) + 0.5;
          if (waits && !up && d < base + full * pitch + 0.9) continue;
          this.box(X, y0 + d, Z, 0.46, 0.92, 0.46, S.night > 0.5 ? C.live : up ? C.out : C.live, -1);
        }
      }
    }
    // on the queue they run along the lanes to the slot
    if (o.show[1] > 0)
      for (let i = 0; i < 32; i++) {
        const lx = -16.6 + i * 1.07;
        if (
          Math.abs(lx - SPLIT) < 0.75 ||
          (lx > SPLIT && o.hit > GAP[1][0] - 0.12) ||
          i % 3 === 1 ||
          (S.clean && (i % 3 || o.fog > 0.4))
        )
          continue;
        const d = (((o.flow * (0.32 + rnd(i) * 0.12) + rnd(i + 40)) % 1) + 1) % 1;
        this.box(x[1] + lx, Y[1] + 0.28, z[1] + mix(-8.6, 7, d), 0.54, 0.42, 0.7, C.live, -1);
      }
  }

  draw(S, box) {
    const { C, r, cam } = this,
      H2 = this.h,
      night = S.night,
      ink = (C.now ||= new T.Color()).copy(C.ink).lerp(C.paper, night);
    this.common.uNight.value = night;
    const az = (S.az * Math.PI) / 180,
      el = (S.el * Math.PI) / 180,
      k = S.k;
    cam.position.set(
      S.tx + Math.sin(az) * Math.cos(el) * 100,
      S.ty + Math.sin(el) * 100,
      S.tz + Math.cos(az) * Math.cos(el) * 100,
    );
    cam.up.set(-Math.sin(az) * Math.sin(el), Math.cos(el), -Math.cos(az) * Math.sin(el));
    cam.lookAt(S.tx, S.ty, S.tz);
    cam.left = -box.w / 2 / k;
    cam.right = box.w / 2 / k;
    cam.top = box.h / 2 / k;
    cam.bottom = -box.h / 2 / k;
    cam.updateProjectionMatrix();
    cam.updateMatrixWorld();
    this.b = box;
    this.res.value.set(box.w * this.d, box.h * this.d);
    this.bx.i = this.ln.i = 0;
    this.sites.forEach((s, i) => {
      const L = S.at[i],
        on = L.some((p) => p[3] > 0),
        hit = i ? S.hit1 : S.hit0,
        card = i ? 0 : S.card,
        u = s.u,
        gone = i ? S.down : 0;
      s.a.visible = s.b.visible = on;
      const m = s.card,
        q = s.sql;
      m.visible = q.visible = false;
      if (!on) return;
      L.forEach((p, j) => u.uP.value[j].set(...p));
      u.uClean.value = S.clean ? 1 : 0;
      const fog = (u.uFog.value = !i && S.clean ? S.fog || 0 : 0),
        c = [0, 1, 2, 3].map((j) => (S.clean ? line(j * 0.25, j * 0.25 + 0.25, hit) : climb(hit, j)));
      u.uC.value.set(...c);
      u.uHit.value = hit;
      u.uDown.value = gone;
      // the button, or what has become of it
      const top = L[3],
        Ys = L.map((p) => p[1]);
      m.visible = top[3] > 0 && gone < 2;
      if (m.visible) {
        const press = ss(0, 0.05, card) * (1 - ss(0.05, 0.11, card)),
          turn = ss(0.08, 0.22, card),
          fall = clamp((card - 0.22) / 0.78),
          y0 = top[1] + 0.4,
          yt = top[1] + 2.7,
          y1 = L[0][1] + REST,
          flat = 1 - turn,
          f = clamp((gone - 1) / 1);
        m.scale.setScalar(1 - ss(0.3, 0.9, f));
        m.rotation.x = (-Math.PI / 2) * flat;
        if (S.clean) {
          m.visible = gone < 2.6 && fog < 0.5;
          m.scale.setScalar(1 - ss(0, 1, gone / 3));
        }
        m.position.set(
          top[0] + CARD.x * (S.clean ? 1 - ss(0, 1, gone / 3) : 1),
          (fall > 0 ? mix(yt, y1, fall) : mix(y0 - press * 0.26, yt, turn)) + (S.clean ? 0 : f * f * 6),
          top[2] + mix(5.95, SLOT, turn) * (S.clean ? 1 - ss(0, 1, gone / 3) : 1),
        );
        const v = m.material.uniforms;
        v.uGo.value = card > 0.22 ? 1 : 0;
        v.uCut.value.set(Ys[3], Ys[2], Ys[1]);
        v.uBlack.value = card >= 1 || (card <= 0 && c[3] > 0.2) ? 1 : 0;
      }
      // the one line. It falls through every plate onto the table and goes over it from the front to the back.
      const drop = i ? S.drop1 : S.drop0;
      q.visible = false;
      if (q.visible) {
        q.position.set(
          L[0][0] + 4.9,
          L[0][1] + (hit > 0 ? 1.3 : mix(S.high, 1.3, drop)),
          L[0][2] + mix(8.4, -9.6, clamp(hit)),
        );
        q.material.uniforms.uInvert.value = night;
      }
      if (gone <= 0 && S.plan <= 0)
        this.wires(
          {
            Y: Ys,
            x: L.map((p) => p[0]),
            z: L.map((p) => p[2]),
            show: L.map((p) => p[3]),
            hit,
            flow: i ? S.flow1 : S.flow0,
            card,
            solo: card > 0 && card < 1,
            quiet: i === 1,
            fog,
          },
          S,
          ink,
        );
    });
    const P2 = S.at[0][2],
      Q = S.at[1];
    // the outside world, at the height of the service. Production reaches it. The copy has a wall in the way.
    if (S.out > 0) {
      const a = S.out,
        x = OUT.x,
        y = S.outY,
        z = OUT.z,
        n = OUT.s * a;
      for (let i = 0; i < 6; i++)
        for (let j = 0; j < 6; j++) this.box(x + (i - 2.5) * a, y - 0.21, z + (j - 2.5) * a, a, 0.42, a, C.pale, 0);
      this.box(x, y + 0.45, z - 1.35, 4.6 * a, 0.9, 1.9 * a, C.front, 0);
      this.box(x, y + 0.45, z + 1.35, 4.6 * a, 0.9, 1.9 * a, C.front2, 0);
      if (P2[3] > 0 && Math.abs(P2[0]) < 0.5) {
        const x0 = P2[0] + W / 2,
          x1 = x - n / 2;
        for (const [dz, dir] of [
          [-1.35, 1],
          [1.35, 1],
        ]) {
          this.line(x0, y, z + dz, x1, y, z + dz, ink, 0.9, 1.3);
          const d = (((S.flow0 * 0.55 + (dz > 0 ? 0.5 : 0)) % 1) + 1) % 1;
          if (S.hit0 < STEP[2][0] && x1 - x0 > 1)
            this.box(mix(x0 + 0.5, x1 - 0.5, dir > 0 ? d : 1 - d), y + 0.05, z + dz, 0.92, 0.4, 0.5, C.live, -1);
        }
      }
      if (Q[2][3] > 0 && S.wall > 0) {
        const xs = Q[2][0] - W / 2,
          xw = Q[2][0] - RING[0],
          x1 = x + n / 2;
        for (const dz of [-1.35, 1.35]) {
          this.line(xs, y, z + dz, xw, y, z + dz, ink, 0.9 * a, 1.4);
          for (let q = xw - 0.5; q > x1 + 0.1; q -= 0.8)
            this.line(q, y, z + dz, q - 0.42, y, z + dz, ink, 0.55 * a, 1.2);
        }
        if (S.stripe > 0)
          for (let j = 0; j < 2; j++)
            for (let i = 0; i < 2; i++) {
              const s = clamp((S.stripe - 0.08 - i * 0.24 - j * 0.12) / 0.3),
                end = xw + 0.7 + i * 1.3,
                from = Q[2][0] - 9;
              if (s <= 0) continue;
              const back = s >= 1 ? Math.sin(clamp((S.stripe - 0.38 - i * 0.24 - j * 0.12) / 0.1) * Math.PI) * 0.5 : 0;
              this.box(mix(from, end, s * s) + back, y + 0.35, z + (j ? 1.35 : -1.35), 1.05, 0.6, 0.8, C.live, -1);
            }
      }
    }
    // the closed frame: a black collar round every plate and a post at every corner. Nothing passes it.
    // It rises from the floor in one piece, and it is thinner on a small screen.
    const wall = S.wall * (1 - S.plan) * (1 - ss(12, 12.6, S.down));
    if (wall > 0 && Q[0][3] > 0) {
      const [rx, rz] = RING,
        g = S.clean ? 0.24 : 0.28,
        h = S.clean ? 0.5 : 1.02,
        c = S.clean ? -0.2 : 0.01,
        lo = Q[0][1] - 0.45,
        up = mix(lo, Q[3][1] + 0.1, wall);
      for (const p of Q)
        if (p[1] <= up + 0.02)
          for (const s of [-1, 1]) {
            this.box(p[0], p[1] + c, p[2] + s * rz, rx * 2 + g, h, g, C.ink, 1);
            this.box(p[0] + s * rx, p[1] + c, p[2], g, h, rz * 2, C.ink, 1);
          }
      for (const sx of [-1, 1])
        for (const sz of [-1, 1])
          this.box(Q[0][0] + sx * rx, (lo + up) / 2, Q[0][2] + sz * rz, g, up - lo, g, C.ink, 1);
    }
    // while a plate is copied, thin lines tie its corners to the original
    if (S.ties)
      S.at[1].forEach((p, i) => {
        const o = S.at[0][i],
          a = S.ties[i];
        if (a <= 0 || p[3] <= 0) return;
        for (const sx of [-1, 1])
          for (const sz of [-1, 1])
            this.line(
              o[0] + (sx * W) / 2,
              o[1],
              o[2] + (sz * D) / 2,
              p[0] + (sx * W) / 2,
              p[1],
              p[2] + (sz * D) / 2,
              C.mark,
              a,
              1.3,
            );
      });
    // the agent
    const A = S.agent;
    this.ptr.visible = !!A;
    if (A) {
      const p = Q[3];
      this.ptr.position.set(p[0] + A.x, p[1] + 0.7, p[2] + A.z);
      for (const [x0, x1, z0, z1, a] of A.mark)
        if (a > 0)
          this.box(
            p[0] + mix(x0, x1, a / 2),
            p[1] + 0.205,
            p[2] + (z0 + z1) / 2,
            (x1 - x0) * a,
            0.02,
            z1 - z0,
            C.out,
            -1,
          );
    }
    for (const l of [this.bx, this.ln]) {
      l.g.instanceCount = l.i;
      for (const key of ["p", "s", "c", "k", "a", "b", "w"]) if (l[key]?.isBufferAttribute) l[key].needsUpdate = true;
    }
    r.setScissorTest(false);
    r.clear();
    r.setScissorTest(true);
    r.setViewport(box.x, H2 - box.y - box.h, box.w, box.h);
    r.setScissor(box.x, H2 - box.y - box.h, box.w, box.h);
    r.render(this.scene, cam);
  }
  dispose() {
    this.scene.traverse((o) => {
      o.geometry?.dispose();
      for (const k of [o.material].flat())
        if (k) {
          k.uniforms?.uT?.value?.dispose?.();
          k.dispose();
        }
    });
    this.r.dispose();
    this.r.forceContextLoss();
  }
  // a point of the model on the page
  at(x, y, z) {
    const v = this.v.set(x, y, z).project(this.cam),
      b = this.b;
    return [b.x + ((v.x + 1) / 2) * b.w, b.y + ((1 - v.y) / 2) * b.h];
  }
  // which plate is under the pointer, the upper one first
  plate(px, py, L) {
    const b = this.b,
      nx = ((px - b.x) / b.w) * 2 - 1,
      ny = 1 - ((py - b.y) / b.h) * 2,
      o = new T.Vector3(nx, ny, -1).unproject(this.cam),
      d = new T.Vector3(nx, ny, 1).unproject(this.cam).sub(o);
    for (let i = 3; i >= 0; i--) {
      const p = L[i],
        t = (p[1] - o.y) / d.y,
        x = o.x + d.x * t - p[0],
        z = o.z + d.z * t - p[2];
      if (Math.abs(x) < W / 2 && Math.abs(z) < D / 2 + 1) return i;
    }
    return -1;
  }
}
/* Which camera shows a list of points as large as the box allows. "near": where room is left over, the drawing stands at most so many pixels below its place at the top. Returns the target and pixels per unit. */
export const fit = (points, azd, eld, box, pad = [0, 0, 0, 0], zoom = 1, near = 1e9) => {
  const a = (azd * Math.PI) / 180,
    e = (eld * Math.PI) / 180,
    R = [Math.cos(a), 0, -Math.sin(a)],
    U = [-Math.sin(a) * Math.sin(e), Math.cos(e), -Math.cos(a) * Math.sin(e)],
    dot = (p, q) => p[0] * q[0] + p[1] * q[1] + p[2] * q[2];
  let u0 = 1e9,
    u1 = -1e9,
    v0 = 1e9,
    v1 = -1e9,
    c = [0, 0, 0];
  for (const p of points) {
    const u = dot(p, R),
      v = dot(p, U);
    u0 = Math.min(u0, u);
    u1 = Math.max(u1, u);
    v0 = Math.min(v0, v);
    v1 = Math.max(v1, v);
    p.forEach((n, i) => (c[i] += n / points.length));
  }
  const [l, r, t, b] = pad,
    k = Math.max(0.5, Math.min((box.w - l - r) / (u1 - u0), (box.h - t - b) / (v1 - v0)) * zoom),
    up = Math.max(0, (box.h - t - b - (v1 - v0) * k) / 2 - near),
    du = (u0 + u1) / 2 + (r - l) / 2 / k - dot(c, R),
    dv = (v0 + v1) / 2 + (t - b) / 2 / k - up / k - dot(c, U);
  return [c[0] + R[0] * du + U[0] * dv, c[1] + U[1] * dv, c[2] + R[2] * du + U[2] * dv, k];
};
