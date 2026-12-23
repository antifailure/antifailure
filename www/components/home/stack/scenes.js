/* One number g says where in the story we are. moment(g) turns it into a picture and notesAt(g) into the words on it.
   Nothing else decides what is shown, so the same g is always the same picture. */
import { W, D, COPY, OUT, RING, NAMEROW, climb, clamp, ss, mix, line } from "./model.js";

/* the four plates: what they are, and what waits on them when `orders` is locked */
const LAYER = [
  { name: "Postgres", ok: "<code>orders</code>, 5,999,697 rows", bad: "<code>orders</code> is locked", tell: "" },
  { name: "Queue", ok: "requests on their way", bad: "requests pile up", tell: "" },
  { name: "Service", ok: "your code", bad: "checkout.ts waits", tell: "" },
  { name: "Pages", ok: "what users see", bad: "checkout stands still", tell: "" },
];

const S = {
  at: [[], []],
  ties: [0, 0, 0, 0],
  slide: [0, 0, 0, 0],
  flow0: 0,
  flow1: 0,
  night: 0,
  plan: 0,
  card: 0,
  gap: 9,
};
const corners = (x, y, z, w = W / 2, d = D / 2) => [
    [x - w, y, z - d],
    [x + w, y, z - d],
    [x - w, y, z + d],
    [x + w, y, z + d],
  ],
  room = (a, b, c, d, e, f) => [
    [a, c, e],
    [b, c, e],
    [a, d, e],
    [b, d, e],
    [a, c, f],
    [b, c, f],
    [a, d, f],
    [b, d, f],
  ];
const outside = () => corners(OUT.x, S.outY, OUT.z, OUT.s / 2, OUT.s / 2),
  tower = (x, g, w, d) => [...corners(x, -0.4, 0, w, d), ...corners(x, g * 3 + 1, 0, w, d)];
const SEE = {
  both: () => [...tower(0, S.gap), ...tower(COPY, S.gap, ...RING)],
  tower: () => tower(0, S.gap),
  blocked: () => [...tower(COPY, S.gap, ...RING), ...outside()],
  desk: () => {
    const y = S.gap * 3;
    return room(COPY - 18, COPY + 18, y, y + 0.5, -10, 10);
  },
};
/* what the agent does on the copy: signs in, opens the orders page, reads the spend of every customer */
const STOPS = [
  [0, 0, 9],
  [0.12, -12.6, -4.6],
  [0.26, -13.4, -0.7],
  [0.4, 8.6, -7.4],
  ...[0, 1, 2, 3, 4].map((i) => [0.52 + i * 0.1, 15.6, NAMEROW(i) - 0.5]),
];
const agent = (t) => {
  let i = 0;
  while (i < STOPS.length - 1 && t > STOPS[i + 1][0]) i++;
  const a = STOPS[i],
    b = STOPS[i + 1] || a,
    u = b === a ? 0 : ss(0.12, 0.88, (t - a[0]) / (b[0] - a[0])),
    on = (at) => ss(at - 0.015, at + 0.03, t);
  return {
    x: mix(a[1], b[1], u),
    z: mix(a[2], b[2], u),
    mark: [
      [-16.6, -10.4, -5.4, -4.05, 0],
      ...[0, 1, 2, 3, 4].map((j) => [6.3, 16.9, NAMEROW(j) - 1.05, NAMEROW(j) + 0.55, on(0.52 + j * 0.1)]),
    ],
  };
};
// a phone is tall: there the plates stand further apart (TALLER), and the report shows the stack itself instead of a flat plan (FLAT)
const V = { taller: 1, flat: 1, clean: false };
const moment = (at, hero, ph) => {
  const g = Math.min(at, 4),
    late = g > 2.96;
  S.gap = 5.2;
  if (g > 0.1) S.gap = mix(5.2, 1.75, ss(0.1, 0.42, g));
  if (g > 0.5) S.gap = mix(1.75, 11, ss(0.52, 0.88, g));
  if (g > 1.29) S.gap = mix(11, 14, ss(1.3, 1.39, g));
  if (g > 1.7) S.gap = mix(14, 11, ss(1.715, 1.82, g));
  if (g > 2.85) S.gap = mix(11, 8, ss(2.85, 3, g));
  S.gap *= V.taller;
  const G = S.gap,
    gone = late ? line(3.9, 3.99, g) * 13 : line(0.03, ph ? 0.17 : 0.24, g) * 13;
  S.down = gone;
  S.card = g < 2.44 ? line(1.365, 1.655, g) : 1 - line(2.52, 2.8, g);
  S.drop0 = g < 2.05 ? line(1.13, 1.26, g) : 1 - ss(2.78, 2.93, g);
  S.hit0 = g < 2.2 ? 0.02 * line(1.262, 1.27, g) + 0.98 * line(1.675, 1.95, g) : 1 - line(2.42, 2.78, g);
  S.high = G * 3 + 14;
  S.drop1 = hero ? 1 : late ? line(3.44, 3.465, g) : 0;
  S.hit1 = hero ? hero.hit : late ? line(3.465, 3.57, g) : 0;
  if (g > 3.578) {
    S.hit1 = 1 - line(3.58, 3.6, g);
    S.drop1 = 0;
  }
  if (g > 3.75) S.hit1 = line(3.768, 3.81, g);
  S.plan = V.flat * ss(3.73, 3.775, g) * (1 - ss(3.862, 3.895, g));
  S.clean = V.clean;
  const away = ss(3.262, 3.3, g) * (1 - ss(3.42, 3.452, g)) + ss(3.59, 3.62, g) * (1 - ss(3.862, 3.9, g));
  S.wall = late ? ss(3.235, 3.3, g) * (1 - ss(3.715, 3.735, g)) + ss(3.892, 3.903, g) : 1;
  S.out = late
    ? ss(3.255, 3.3, g) * (1 - ss(3.575, 3.6, g)) + ss(3.875, 3.9, g)
    : (1 - ss(1.085, 1.12, g) + ss(1.7, 1.78, g)) * (1 - ss(2.86, 2.94, g));
  S.stripe = late && g < 3.6 ? line(3.295, 3.42, g) : 0;
  if (hero) S.stripe = 1;
  S.outY = G * 2;
  S.dark = false;
  const lift = [0, 1, 2, 3].map((i) => S.slide.reduce((a, n, j) => a + (j < i ? n * 3.2 : 0), 0));
  for (let i = 0; i < 4; i++) {
    const sl = S.slide[i];
    S.fog = away;
    S.at[0][i] = [(V.clean ? 0 : -90 * away) + sl * 2, i * G + lift[i], sl * 5.5, away > 0.98 ? 0 : 1];
    // the copy: every plate slides out of its original, the pages first
    const t = late ? ss(0, 1, line(3.015 + (3 - i) * 0.036, 3.105 + (3 - i) * 0.036, g)) : g < 0.3 && gone < 13 ? 1 : 0,
      inside = (V.clean ? 0.6 : 0.03) * (1 - t);
    S.ties[i] = late ? ss(0, 0.08, t) * (1 - ss(3.225, 3.26, g)) : 0;
    const p = [mix(0, COPY, t), i * G - inside, -inside, t > 0 && gone < 13 ? 1 : 0],
      k = clamp(S.plan * 1.3 - (3 - i) * 0.1),
      q = ss(0, 1, k);
    S.at[1][i] =
      q > 0
        ? [
            mix(p[0], COPY + (i % 2 ? -19.2 : 19.2), q),
            mix(p[1], i * 0.2, q),
            mix(0, (i > 1 ? -1 : 1) * (ph ? 16.6 : 13.6), q),
            p[3],
          ]
        : p;
  }
  S.agent = g > 3.61 && g < 3.735 ? agent(line(3.62, 3.722, g)) : null;
  return S;
};

/* ---- notes: the name and the state of a plate, tied to its corner by one line. They stand in their own strip at the right of the drawing. */
const notesAt = (g, ph) => {
  const out = [],
    n = (k, h, at, o = {}) => out.push({ k, h, at, side: "right", ...o }),
    txt = (i, bad) =>
      `<b>${LAYER[i].name}</b><span${bad ? ' class="bad"' : ""}>${ph ? (bad ? (i ? "waits" : "locked") : ["orders", "requests", "your code", "checkout"][i]) : bad ? LAYER[i].bad : LAYER[i].ok}</span>`;
  if ((g > 0.78 && g < 1.3) || (g > 1.8 && g < 2.98) || g > 4.34) {
    for (let i = 0; i < 4; i++) {
      const p = S.at[0][i],
        bad = climb(S.hit0, i) > 0.5;
      n("p" + i, txt(i, bad), [p[0] + W / 2, p[1], p[2] - D / 2], { hot: S.slide[i] > 0.5 });
    }
    if (!ph && S.out > 0.95)
      n("out", "<b>Outside</b><span>Stripe, email</span>", [OUT.x + OUT.s / 2, S.outY, OUT.z - OUT.s / 2]);
  } else if ((g > 3.06 && g < 3.222) || (g > 3.455 && g < 3.585) || (g > 3.9 && g < 4.1)) {
    const turned = g > 3.4 && g < 3.7,
      y = 3 * S.gap;
    n("prod", `<b>Production</b><span>${turned ? "keeps running" : "real names"}</span>`, [-W / 2, y, D / 2], {
      side: "top",
    });
    if (g < 3.6 && (!ph || turned || S.at[1][3][0] > COPY * 0.82))
      n(
        "copy",
        `<b>The copy</b><span${turned ? ' class="bad"' : ""}>${turned ? "<code>orders</code> locked" : "made-up names"}</span>`,
        turned ? [COPY + RING[0], y, -RING[1]] : [S.at[1][3][0] + W / 2, S.at[1][3][1], -D / 2],
        { side: "top", end: "r" },
      );
  } else if (g > 3.305 && g < 3.42) {
    n(
      "out",
      '<b>Outside</b><span class="bad">Stripe, email: blocked</span>',
      [OUT.x - OUT.s / 2, S.outY, OUT.z - OUT.s / 2],
      { side: "top" },
    );
    n("copy", "<b>The copy</b><span>closed network</span>", [COPY + RING[0], 3 * S.gap, -RING[1]], {
      side: "top",
      end: "r",
    });
  } else if (!V.flat && g > 3.74 && g < 3.87) {
    [
      ["Pages", "waited"],
      ["Service", "waited"],
      ["Queue", "piled up"],
      ["Postgres", "locked"],
    ].forEach(([a, c], i) => {
      const p = S.at[1][3 - i];
      n(
        "s" + i,
        `<b>${a}</b><span${climb(S.hit1, 3 - i) > 0.5 ? ' class="bad"' : ""}>${climb(S.hit1, 3 - i) > 0.5 ? c : "running"}</span>`,
        [p[0] + W / 2, p[1], p[2] - D / 2],
      );
    });
  } else if (S.plan > 0.98) {
    [
      ["Pages", "checkout and orders waited", "waited"],
      ["Service", "their code waited", "waited"],
      ["Queue", "requests piled up", "piled up"],
      ["Postgres", "<code>orders</code> locked at least 9.5 s", "locked at least 9.5 s"],
    ].forEach(([a, b, c], i) => {
      const p = S.at[1][3 - i];
      n("s" + i, `<b>${a}</b><span class="bad">${ph ? c : b}</span>`, [p[0] - W / 2, 0, p[2] + D / 2], {
        side: "under",
        big: !ph,
      });
    });
  }
  return out;
};
class Notes {
  constructor(host) {
    this.host = host;
    this.svg = document.createElementNS("http://www.w3.org/2000/svg", "svg");
    host.append(this.svg);
    this.pool = new Map();
  }
  mk(n, c) {
    const e = document.createElementNS("http://www.w3.org/2000/svg", n);
    if (c) e.setAttribute("class", c);
    this.svg.append(e);
    return e;
  }
  put(list, m, b, ph) {
    for (const [k, q] of this.pool)
      if (!list.some((n) => n.k === k)) {
        q.e.remove();
        q.a.remove();
        q.b.remove();
        q.c.remove();
        this.pool.delete(k);
      }
    const strip = b.x + b.w - (ph ? 92 : 204);
    for (const n of list) {
      let q = this.pool.get(n.k);
      const cls = "nt" + (n.end === "r" ? " r" : "") + (n.big ? " big" : "") + (n.hot ? " hot" : "");
      if (!q) {
        const e = document.createElement("div");
        this.host.append(e);
        q = { e, a: this.mk("path", "halo"), b: this.mk("path"), c: this.mk("circle"), h: "" };
        this.pool.set(n.k, q);
      }
      if (q.cls !== cls) q.e.className = q.cls = cls;
      if (q.h !== n.h) {
        q.h = n.h;
        q.e.innerHTML = n.h;
        q.w = q.e.offsetWidth;
        q.t = q.e.offsetHeight;
      }
      const [px, py] = m.at(...n.at);
      let x,
        y,
        d = "";
      // the label of the outside world steps aside when a plate comes too near
      if (n.k === "out" && n.side === "right") {
        const near = list.some((o) => o !== n && Math.abs(m.at(...o.at)[1] - py) < 46);
        q.e.style.visibility = near ? "hidden" : "";
        if (near) {
          for (const l of [q.a, q.b]) l.setAttribute("d", "");
          q.c.setAttribute("r", 0);
          continue;
        }
      }
      if (n.side === "right") {
        x = strip;
        y = py - (ph ? 9 : 11);
        d = `M${px} ${py}H${x + 3}`;
      } else if (n.side === "over") {
        x = n.end === "r" ? b.w - 18 - q.w : 18;
        y = Math.max(b.y + 4, py - q.t - 10);
      } else if (n.side === "under") {
        x = px - (ph ? 7 : 9);
        y = py + (ph ? 3 : 8);
      } else {
        const lx = Math.round(px) + 0.5;
        x = n.end === "r" ? lx - q.w : lx;
        y = b.y + (ph ? 18 : 14);
        d = `M${lx} ${y + 2}V${py}`;
      }
      q.e.style.transform = `translate(${Math.round(x)}px, ${Math.round(y)}px)`;
      q.a.setAttribute("d", d);
      q.b.setAttribute("d", d);
      q.c.setAttribute("r", d ? 3 : 0);
      q.c.setAttribute("cx", px);
      q.c.setAttribute("cy", py);
    }
  }
}
export { S, SEE, V, LAYER, moment, notesAt, Notes };
