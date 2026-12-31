/*
 * Small models for the top of a comparison, in the manner of the ones on the home page: paper on top, colour in front,
 * a deep side and a thin line around every edge. They are drawn while the docs are built, as plain SVG.
 *
 * x runs to the right, y up and z to the front. Every part is written where it ends up, and its motion only says where
 * it came from. So the picture is complete without any motion, and that is what people see who asked for less of it.
 */
const TURN = (30 * Math.PI) / 180;
const TILT = (27 * Math.PI) / 180;
const [CT, ST, CE, SE] = [Math.cos(TURN), Math.sin(TURN), Math.cos(TILT), Math.sin(TILT)];
export type V = [number, number, number];
const flat = ([x, y, z]: V): [number, number] => [x * CT + z * ST, -y * CE + (z * CT - x * ST) * SE];
const n = (value: number) => String(Math.round(value * 100) / 100);
const short = (...points: [number, number][]) => points.flat().map((v) => n(v).replace(/^(-?)0\./, "$1.")).join(" ").replaceAll(" -", "-");
const poly = (points: V[]) => `M${points.map((p) => flat(p).map(n).join(" ")).join("L")}z`;

/** The line around a cloud of points. */
function outline(points: [number, number][]): [number, number][] {
  const sorted = [...points].sort((a, b) => a[0] - b[0] || a[1] - b[1]);
  const half = (list: [number, number][]) => {
    const hull: [number, number][] = [];
    for (const p of list) {
      while (hull.length > 1) {
        const [a, b] = [hull.at(-2)!, hull.at(-1)!];
        if ((b[0] - a[0]) * (p[1] - a[1]) - (b[1] - a[1]) * (p[0] - a[0]) > 0) break;
        hull.pop();
      }
      hull.push(p);
    }
    return hull.slice(0, -1);
  };
  return [...half(sorted), ...half(sorted.reverse())];
}

const rgb = (hex: string) => [1, 3, 5].map((i) => Number.parseInt(hex.slice(i, i + 2), 16));
export const mix = (a: string, b: string, part: number) => `#${rgb(a).map((v, i) => Math.round(v + (rgb(b)[i]! - v) * part).toString(16).padStart(2, "0")).join("")}`;

export interface Paint {
  top: string;
  front: string;
  side: string;
}
export const paint = (color: string, light = 0.22, dark = 0.3): Paint => ({ top: mix(color, "#ffffff", light), front: color, side: mix(color, "#04140a", dark) });

type Face = "front" | "side" | "top";
/** Something flat on a face of a box: from the left, from the top, how wide and how high. */
export interface Mark {
  on?: Face;
  at: [number, number];
  size?: [number, number];
  color: string;
  line?: [number, number][];
  thick?: number;
  round?: boolean;
}
interface Solid {
  at: V;
  size: V;
  draw: () => string;
}

export interface Motion {
  at: number;
  for: number;
  ease?: string;
  /** The way to the final place: how far from it, how visible and how large, each at a part of the time. */
  frames: { t: number; d?: V; o?: number; s?: number; ease?: string }[];
}

export class Model {
  private out: string[] = [];
  private solids: Solid[] = [];
  private styles: string[] = [];
  private count = 0;
  private layer = "";
  private box = [Infinity, Infinity, -Infinity, -Infinity];

  private readonly id: string;
  readonly line: string;

  constructor(id: string, line: string) {
    this.id = id;
    this.line = line;
  }

  private see(points: V[]) {
    for (const [x, y] of points.map(flat)) this.box = [Math.min(this.box[0]!, x), Math.min(this.box[1]!, y), Math.max(this.box[2]!, x), Math.max(this.box[3]!, y)];
  }

  private solid(at: V, size: V, draw: () => string) {
    const [x, y, z] = at;
    const [w, h, d] = size;
    this.see([x, x + w].flatMap((a) => [y, y + h].flatMap((b) => [z, z + d].map((c): V => [a, b, c]))));
    this.solids.push({ at, size, draw });
  }

  /** A box. `at` is its lower left corner at the back. */
  cube(at: V, size: V, look: Paint, marks: Mark[] = [], edge = 0.55) {
    const [x, y, z] = at;
    const [w, h, d] = size;
    this.solid(at, size, () => {
      const [X, Y, Z] = [x + w, y + h, z + d];
      const faces: Record<Face, V[]> = {
        side: [[x, y, z], [x, Y, z], [x, Y, Z], [x, y, Z]],
        top: [[x, Y, z], [X, Y, z], [X, Y, Z], [x, Y, Z]],
        front: [[x, y, Z], [x, Y, Z], [X, Y, Z], [X, y, Z]],
      };
      const place: Record<Face, (u: number, v: number) => V> = {
        front: (u, v) => [x + u, Y - v, Z],
        side: (u, v) => [x, Y - v, z + u],
        top: (u, v) => [x + u, Y, z + v],
      };
      return (["side", "top", "front"] as const)
        .map(
          (face) =>
            `<path d="${poly(faces[face])}" fill="${look[face]}"${edge ? ` stroke="${this.line}" stroke-opacity="${edge}"` : ""}/>` +
            marks.filter(({ on = "front" }) => on === face).map((mark) => this.mark(mark, place[face])).join(""),
        )
        .join("");
    });
  }

  private mark({ at: [u, v], size: [w, h] = [0, 0], color, line, thick = 0.5, round }: Mark, place: (u: number, v: number) => V): string {
    if (line) return `<path d="M${line.map(([a, b]) => flat(place(u + a, v + b)).map(n).join(" ")).join("L")}" fill="none" stroke="${color}" style="stroke-width:${thick}px;vector-effect:none" stroke-linejoin="round" stroke-linecap="round"/>`;
    if (round) {
      const ring = Array.from({ length: 24 }, (_, i): V => place(u + w / 2 + (w / 2) * Math.cos((i / 12) * Math.PI), v + h / 2 + (h / 2) * Math.sin((i / 12) * Math.PI)));
      return `<path d="${poly(ring)}" fill="${color}"/>`;
    }
    return `<path d="${poly([place(u, v), place(u + w, v), place(u + w, v + h), place(u, v + h)])}" fill="${color}"/>`;
  }

  /** An upright round body, such as one layer of a database. `at` is the middle of its foot. */
  drum([x, y, z]: V, radius: number, height: number, look: Paint, marks = "") {
    this.solid([x - radius, y, z - radius], [radius * 2, height, radius * 2], () => {
      const [cx, low] = flat([x, y, z]);
      const [, high] = flat([x, y + height, z]);
      const [rx, ry] = [radius, radius * SE];
      const cut = rx * 0.42;
      const drop = ry * Math.sqrt(1 - (cut / rx) ** 2);
      const stroke = `stroke="${this.line}" stroke-opacity=".55"`;
      const body = `M${n(cx - rx)} ${n(high)}V${n(low)}A${n(rx)} ${n(ry)} 0 0 0 ${n(cx + rx)} ${n(low)}V${n(high)}z`;
      const shade = `M${n(cx - rx)} ${n(high)}V${n(low)}A${n(rx)} ${n(ry)} 0 0 0 ${n(cx - cut)} ${n(low + drop)}V${n(high)}z`;
      return `<path d="${body}" fill="${look.front}"/><path d="${shade}" fill="${look.side}"/><path d="${body}" fill="none" ${stroke}/>${marks}<ellipse cx="${n(cx)}" cy="${n(high)}" rx="${n(rx)}" ry="${n(ry)}" fill="${look.top}" ${stroke}/>`;
    });
  }

  ball([x, y, z]: V, radius: number, look: Paint) {
    this.solid([x - radius, y - radius, z - radius], [radius * 2, radius * 2, radius * 2], () => {
      const [cx, cy] = flat([x, y, z]);
      return `<circle cx="${n(cx)}" cy="${n(cy)}" r="${n(radius)}" fill="${look.front}" stroke="${this.line}" stroke-opacity=".55"/><circle cx="${n(cx + radius * 0.2)}" cy="${n(cy - radius * 0.3)}" r="${n(radius * 0.5)}" fill="${look.top}"/>`;
    });
  }

  /** Small cubes of one size, with a colour for each, as on the ladybugs of the home page. */
  voxels(at: V, [w, h, d]: V, unit: number, color: (x: number, y: number, z: number, face: Face) => string | undefined, edge = 0.16) {
    this.solid(at, [w * unit, h * unit, d * unit], () => {
      const full = (x: number, y: number, z: number) => x >= 0 && y >= 0 && z >= 0 && x < w && y < h && z < d && color(x, y, z, "top") !== undefined;
      const from = (x: number, y: number, z: number) => `M${short(flat([at[0] + x * unit, at[1] + y * unit, at[2] + z * unit]))}`;
      const [right, up, near] = ([[unit, 0, 0], [0, unit, 0], [0, 0, unit]] as V[]).map(flat) as [[number, number], [number, number], [number, number]];
      const back = ([x, y]: [number, number]): [number, number] => [-x, -y];
      const shape = { side: `l${short(up, near, back(up))}z`, top: `l${short(right, near, back(right))}z`, front: `l${short(up, right, back(up))}z` };
      const paths: [string, string][] = [];
      const add = (fill: string, d: string) => {
        if (paths.at(-1)?.[0] === fill) paths.at(-1)![1] += d;
        else paths.push([fill, d]);
      };
      for (let z = 0; z < d; z++)
        for (let y = 0; y < h; y++)
          for (let x = w - 1; x >= 0; x--) {
            if (!full(x, y, z)) continue;
            if (!full(x - 1, y, z)) add(color(x, y, z, "side")!, from(x, y, z) + shape.side);
            if (!full(x, y + 1, z)) add(color(x, y, z, "top")!, from(x, y + 1, z) + shape.top);
            if (!full(x, y, z + 1)) add(color(x, y, z, "front")!, from(x, y, z + 1) + shape.front);
          }
      return `<g stroke="${this.line}" stroke-opacity="${edge}">${paths.map(([fill, path]) => `<path fill="${fill}" d="${path}"/>`).join("")}</g>`;
    });
  }

  /** Plain SVG on an upright plane that looks to the front, or on one that lies flat. One unit is one unit of the model. */
  sign(at: V, size: [number, number], markup: string, lying = false) {
    const [x, y, z] = at;
    const [w, h] = size;
    this.solid(at, lying ? [w, 0, h] : [w, h, 0], () => {
      const [ox, oy] = flat(lying ? at : [x, y + h, z]);
      const down = lying ? [ST, CT * SE] : [0, CE];
      return `<g transform="matrix(${[CT, -ST * SE, ...down, ox, oy].map((v) => Math.round(v * 1e4) / 1e4).join(" ")})">${markup}</g>`;
    });
  }

  /** A shape cut out of a thick sheet, such as a cloud. `path` is drawn in units from the upper left corner of `size`. */
  cutout([x, y, z]: V, size: [number, number], thick: number, path: string, look: Paint) {
    this.solid([x, y, z - thick], [...size, thick], () => {
      const at = (back: number, fill: string, stroke = "") => {
        const [ox, oy] = flat([x, y + size[1], z - back]);
        return `<path transform="matrix(${[CT, -ST * SE, 0, CE, ox, oy].map((v) => Math.round(v * 1e4) / 1e4).join(" ")})" d="${path}" fill="${fill}"${stroke}/>`;
      };
      const layers = Math.ceil(thick / 0.12);
      const stroke = ` stroke="${this.line}" stroke-opacity=".55"`;
      return at(thick, look.side, stroke) + Array.from({ length: layers }, (_, i) => at(thick - (i * thick) / layers, look.side)).join("") + at(0, look.front, stroke);
    });
  }

  /** An upright disc that looks to the front, for a mark, a wheel or a clock. `at` is its middle. */
  coin([x, y, z]: V, radius: number, thick: number, look: Paint, markup = "") {
    this.solid([x - radius, y - radius, z - thick], [radius * 2, radius * 2, thick], () => {
      const matrix = (back: number) => {
        const [cx, cy] = flat([x, y, z - back]);
        return `matrix(${[CT, -ST * SE, 0, CE, cx, cy].map((v) => Math.round(v * 1e4) / 1e4).join(" ")})`;
      };
      const [dx, dy] = flat([0, 0, -thick]);
      // the rim: the outline of the disc in front and of the one behind, joined
      const ring = Array.from({ length: 48 }, (_, i): [number, number] => flat([x + radius * Math.cos((i / 24) * Math.PI), y + radius * Math.sin((i / 24) * Math.PI), z]));
      const hull = outline([...ring, ...ring.map(([a, b]): [number, number] => [a + dx, b + dy])]);
      const stroke = `stroke="${this.line}" stroke-opacity=".55"`;
      return `<path d="M${hull.map((p) => p.map(n).join(" ")).join("L")}z" fill="${look.side}" ${stroke}/><g transform="${matrix(0)}"><circle r="${n(radius)}" fill="${look.front}" ${stroke}/>${markup}</g>`;
    });
  }

  /** A line through the air, such as a string or a wire. */
  wire(points: V[], color: string, thick = 0.35, dash = "") {
    this.see(points);
    const first = points[0]!;
    this.solids.push({ at: first, size: [0, 0, 0], draw: () => `<path d="M${points.map((p) => flat(p).map(n).join(" ")).join("L")}" fill="none" stroke="${color}" style="stroke-width:${thick}px;vector-effect:none"${dash ? ` stroke-dasharray="${dash}"` : ""} stroke-linejoin="round" stroke-linecap="round"/>` });
  }

  /** Everything drawn since the last call, from the back to the front. */
  private sorted(): string {
    const all = this.solids;
    this.solids = [];
    const near = 1e-6;
    // what has to be drawn before something else: it is further back, further to the right, or below
    const before = (a: Solid, b: Solid) => a.at[2] + a.size[2] <= b.at[2] + near || a.at[0] + near >= b.at[0] + b.size[0] || a.at[1] + a.size[1] <= b.at[1] + near;
    const screen = all.map(({ at: [x, y, z], size: [w, h, d] }) => {
      const points = [x, x + w].flatMap((a) => [y, y + h].flatMap((b) => [z, z + d].map((c) => flat([a, b, c]))));
      const [xs, ys] = [points.map(([a]) => a), points.map(([, b]) => b)];
      return [Math.min(...xs), Math.min(...ys), Math.max(...xs), Math.max(...ys)] as const;
    });
    const left = new Set(all.keys());
    const done: string[] = [];
    while (left.size) {
      let next = -1;
      for (const i of left) {
        let free = true;
        for (const j of left) {
          if (i === j) continue;
          const [a, b] = [screen[i]!, screen[j]!];
          if (a[2] <= b[0] || b[2] <= a[0] || a[3] <= b[1] || b[3] <= a[1]) continue;
          if (before(all[j]!, all[i]!) && !before(all[i]!, all[j]!)) {
            free = false;
            break;
          }
        }
        if (free) {
          next = i;
          break;
        }
      }
      if (next < 0) next = left.values().next().value!;
      left.delete(next);
      done.push(all[next]!.draw());
    }
    return done.join("");
  }

  /** Draws what was added so far. What comes later lies over it. */
  still() {
    this.out.push(this.layer + this.sorted());
    this.layer = "";
  }

  move(motion: Motion | Motion[], origin?: V) {
    const inner = this.layer + this.sorted();
    this.layer = "";
    this.out.push([motion].flat().reduce((markup, one) => this.wrap(markup, one, origin), inner));
  }

  private wrap(markup: string, { at, for: long, ease = "cubic-bezier(.3,.7,.3,1)", frames }: Motion, origin?: V): string {
    const name = `${this.id}${this.count++}`;
    const state = ({ d = [0, 0, 0], o = 1, s = 1 }: Motion["frames"][number]) => {
      const [x, y] = flat(d);
      return `${x || y || s !== 1 ? `transform:translate(${n(x)}px,${n(y)}px)${s === 1 ? "" : ` scale(${n(s)})`}` : "transform:none"};opacity:${o}`;
    };
    const last = frames.at(-1)!;
    const point = origin ? `;transform-origin:${flat(origin).map((v) => `${n(v)}px`).join(" ")}` : "";
    this.styles.push(`.${name}{${state(last)}${point};animation:${name} ${n(long)}s ${n(at)}s ${ease} both}`);
    this.styles.push(`@keyframes ${name}{${frames.map((frame) => `${n(frame.t * 100)}%{${state(frame)}${frame.ease ? `;animation-timing-function:${frame.ease}` : ""}}`).join("")}}`);
    return `<g class="${name}">${markup}</g>`;
  }

  /** Turns something round in a sign or a coin, by its class. The angles are where it starts and where it stops. */
  spin(name: string, at: number, long: number, from: number, to: number) {
    const id = `${this.id}${name}`;
    this.styles.push(`.${this.id} .${name}{transform:rotate(${to}deg);animation:${id} ${n(long)}s ${n(at)}s cubic-bezier(.3,.1,.3,1) both}@keyframes ${id}{0%{transform:rotate(${from}deg)}100%{transform:rotate(${to}deg)}}`);
  }

  /** Puts what was added so far in one layer, which moves with what comes next. */
  layered() {
    this.layer += this.sorted();
  }

  /** Shows only what is inside the outline of a box while `run` draws, for what comes out of something else. */
  within(at: V, [w, h, d]: V, run: () => void) {
    const [x, y, z] = at;
    const corners = [x, x + w].flatMap((a) => [y, y + h].flatMap((b) => [z, z + d].map((c) => flat([a, b, c]))));
    const name = `${this.id}-in${this.count++}`;
    this.still();
    this.out.push(`<clipPath id="${name}"><path d="M${outline(corners).map((p) => p.map(n).join(" ")).join("L")}z"/></clipPath><g clip-path="url(#${name})">`);
    run();
    this.still();
    this.out.push("</g>");
  }

  get bounds() {
    return this.box as [number, number, number, number];
  }

  get html() {
    return { svg: this.out.join(""), css: this.styles.join("") };
  }
}

/* the motions */
export const drop = (at: number, height = 12, long = 0.55): Motion => ({
  at,
  for: long,
  ease: "linear",
  frames: [
    { t: 0, d: [0, height, 0], o: 0, ease: "ease-in" },
    { t: 0.25, d: [0, height * 0.9, 0], ease: "cubic-bezier(.5,.1,.9,.6)" },
    { t: 0.7, ease: "ease-out" },
    { t: 0.84, d: [0, height * 0.035, 0], ease: "ease-in" },
    { t: 1 },
  ],
});
export const slide = (at: number, from: V, long = 0.8, hidden = false): Motion => ({ at, for: long, frames: [{ t: 0, d: from, o: hidden ? 0 : 1 }, ...(hidden ? [{ t: 0.2, d: from.map((v) => v * 0.8) as V }] : []), { t: 1 }] });
export const pop = (at: number, long = 0.4): Motion => ({ at, for: long, ease: "cubic-bezier(.3,1.7,.5,1)", frames: [{ t: 0, s: 0, o: 0 }, { t: 0.05, s: 0.05 }, { t: 1 }] });
export const appear = (at: number, long = 0.12): Motion => ({ at, for: long, ease: "linear", frames: [{ t: 0, o: 0 }, { t: 1 }] });
/** Jumps along the points, which are distances from the final place. */
export const hops = (at: number, points: V[], { height = 5, each = 0.42, rest = 0.12 } = {}): Motion => {
  const total = (points.length - 1) * (each + rest);
  const frames: Motion["frames"] = [{ t: 0, d: points[0]! }];
  points.slice(1).forEach((to, i) => {
    const from = points[i]!;
    for (let k = 1; k <= 8; k++) {
      const part = k / 8;
      frames.push({ t: (i * (each + rest) + each * part) / total, d: [0, 1, 2].map((a) => from[a]! + (to[a]! - from[a]!) * part + (a === 1 ? 4 * height * part * (1 - part) : 0)) as V });
    }
    frames.push({ t: ((i + 1) * (each + rest)) / total, d: to });
  });
  return { at, for: total, ease: "linear", frames };
};
