/*
 * What the top of each comparison shows: on the left what the other tool does, in the colours of that company, and on
 * the right what Antifailure does, in its own. Both sentences say something that the page below also says, so change
 * them together. Selenium is the one company in another colour, because its green is almost the one of Antifailure.
 */
import { type Mark, Model, type Paint, type V, appear, drop, hops, mix, paint, pop, slide } from "./iso.ts";
import { frog } from "./frog.ts";
import { BROKEN, CROSS, INK, OK, PAPER, TICK, bar, bubble, cloud, code, database, floor, form, laptop, page, person, phone, say, server } from "./things.ts";

interface Look {
  main: Paint;
  deep: Paint;
  hex: string;
  soft: string;
}
interface Picture {
  /** The colour behind the model of the other tool, and the main colour of the model. */
  back: string;
  color: string;
  them: string;
  us: string;
  left: (m: Model, c: Look) => void;
  right: (m: Model, a: Look) => void;
}

const GROUND: Paint = { top: "#fbfdfb", front: "#d3ded7", side: "#b0c2b7" };
const GRID = "#c9d6ce";
const LINE = "#0c1a12";
const base = (m: Model) => floor(m, 26, 15, GROUND, GRID);
/** A round mark that stands in front of something. */
const badge = (m: Model, at: V, good: boolean, when: number, radius = 1.7) => {
  m.coin(at, radius, 0.6, good ? paint(OK) : BROKEN, good ? TICK("#fff", radius * 0.62) : CROSS("#fff", radius * 0.62));
  m.move(pop(when), at);
};

const pictures: Record<string, Picture> = {
  index: {
    back: "#e9ecea",
    color: "#3a413d",
    them: "Most check one part of your app.",
    us: "Checks the whole app.",
    left(m, c) {
      base(m);
      parts(m, (i) => (i === 1 ? c.main : PAPER));
    },
    right(m, a) {
      base(m);
      parts(m, () => a.main, 0.5);
      frog(m, [0.5, 11, -0.5], "front", 0.34);
      m.move(drop(1.8, 2));
    },
  },

  coderabbit: {
    back: "#ffe6d9",
    color: "#ff570a",
    them: "Comments on your code.",
    us: "Times your database changes.",
    left(m, c) {
      base(m);
      code(m, [-10, 0, -3], [12, 12.5], PAPER, "#cfd5d1", { 4: c.hex, 5: c.hex });
      m.still();
      bubble(m, [3, 4.4, -2.2], [8.6, 4.8], c.main, 0.8);
      m.sign([3, 6, -2.15], [8.6, 4.8], bar(1.1, 1.1, 6.2, 0.6, "#fff") + bar(1.1, 2.2, 5, 0.6, "#fff") + bar(1.1, 3.3, 3.4, 0.6, "#fff"));
      m.move(pop(0.6, 0.5), [3.6, 4.4, -2]);
    },
    right(m, a) {
      base(m);
      database(m, [-5, 0, -1], 4.6, [a.deep, a.main, a.deep]);
      m.still();
      frog(m, [-5, 5.4, -1], "front", 0.5);
      m.still();
      m.cube([4.6, 0, -1.6], [2.4, 1.2, 1.8], INK);
      m.cube([5.2, 9.4, -1.1], [1.2, 1.1, 0.8], INK);
      m.coin([5.8, 5.2, -0.3], 4.3, 1, INK, `<circle r="3.6" fill="#fff"/>${ring(12, 3.1, 0.35, "#9aa8a0")}<g class="hand"><path d="M0 .7V-2.8" stroke="${BROKEN.front}" style="stroke-width:.5px;vector-effect:none" stroke-linecap="round"/></g><circle r=".45" fill="#0c110d"/>`);
      m.still();
      m.spin("hand", 1.4, 1.6, -300, 45);
    },
  },

  greptile: {
    back: "#48445a",
    color: "#28e99f",
    them: "Maps your code, then comments.",
    us: "Sends traffic to a copy of your app.",
    left(m, c) {
      base(m);
      const files: [number, number][] = [[-8, -4], [0, -5], [8, -3.5], [-9, 2.5], [-0.5, 1], [8, 3.5]];
      const links = [[4, 1], [4, 0], [4, 2], [4, 3], [4, 5]] as const;
      for (const [from, to] of links) {
        const [a, b] = [files[from]!, files[to]!];
        m.wire([[a[0], 0.05, a[1]], [b[0], 0.05, b[1]]], "#48445a", 0.4);
      }
      m.still();
      files.forEach(([x, z], i) => {
        const lit = i === 4 ? c.main : PAPER;
        m.cube([x - 2.2, 0, z - 1.7], [4.4, i === 4 ? 3 : 1.6, 3.4], lit, lines(i === 4 ? "#0c3b28" : "#aab3ae"));
        if (i === 4) m.still();
        else m.move(drop(0.3 + i * 0.12, 6));
      });
      bubble(m, [-1.6, 4.6, 1], [9, 4.8], PAPER, 0.9);
      m.sign([-1.6, 6.2, 1.05], [9, 4.8], bar(1.1, 1.1, 6.6, 0.6, "#48445a") + bar(1.1, 2.2, 5.2, 0.6, "#48445a") + bar(1.1, 3.3, 3.4, 0.6, c.hex));
      m.move(pop(1.2, 0.5), [-0.6, 4.6, 1]);
    },
    right(m, a) {
      base(m);
      page(m, [0.5, 0, -6], [11.5, 9.6], PAPER, a.deep.front, form(11.5, a.soft, a.hex), 3.4);
      m.still();
      frog(m, [6.3, 9.6, -4.3], "front", 0.4);
      m.still();
      const crowd: [number, number][] = [[-10.5, -5], [-7, -4.6], [-3.5, -5.2], [-9, -1.6], [-5.4, -1.2], [-11, 1.6], [-7.4, 2], [-3.6, 2.2], [0.4, 2.6], [-9.4, 5], [-5.4, 5.4], [-1.4, 5.6]];
      crowd.sort((p, q) => p[1] - q[1] || q[0] - p[0]);
      crowd.forEach(([x, z], i) => {
        person(m, [x, 0, z], i % 3 ? PAPER : a.main, i % 3 ? PAPER : { top: "#c6f0a8", front: "#8fd866", side: "#5a9c3a" }, 1.1);
        m.move(slide(0.7 + i * 0.07, [-12.4 - x, 0, 0], 1.3, true));
      });
    },
  },

  momentic: {
    back: "#eefbd9",
    color: "#87f700",
    them: "Tests an app you already run.",
    us: "Builds the app to test, too.",
    left(m, c) {
      base(m);
      page(m, [-8, 0, -3], [15, 12], PAPER, "#1d2320", [], 0.9);
      m.sign([-7, 0.8, -2.05], [13, 9.6], [0, 1, 2].map((i) => bar(0, 0.4 + i * 3.1, 2.1, 2.1, i < 2 ? c.hex : "#dfe6da", 0.3) + bar(3.2, 1.05 + i * 3.1, [8.6, 6.4, 7.6][i]!, 0.8, "#1d2320")).join(""));
      m.still();
      [0, 1, 2].forEach((i) => {
        m.sign([-7, 0.8 + 9.6 - 2.5 - i * 3.1, -2], [2.1, 2.1], `${bar(0, 0, 2.1, 2.1, c.hex, 0.3)}<g transform="translate(1.05 1.05)">${TICK("#1d2320", 0.85)}</g>`);
        m.move(pop(0.5 + i * 0.35), [-6, 0.8 + 9.6 - 1.5 - i * 3.1, -2]);
      });
    },
    right(m, a) {
      base(m);
      database(m, [-3, 0, 0], 5.4, [a.deep, a.main], 2);
      m.move(drop(0.5, 6));
      m.cube([-7.2, 4, -3], [8.4, 2.2, 6], PAPER, [{ at: [0.7, 0.8], size: [0.6, 0.6], color: a.hex }, { at: [1.8, 0.8], size: [0.6, 0.6], color: a.hex }, { at: [4.6, 0.9], size: [3, 0.35], color: "#1d2320" }]);
      m.move(drop(0.95, 5));
      page(m, [-7, 6.2, -1.6], [8, 7.6], PAPER, a.deep.front, [{ at: [0.8, 2], size: [4, 0.7], color: "#1d2320" }, { at: [0.8, 3.3], size: [6.4, 1], color: a.soft }, { at: [0.8, 5.2], size: [3.6, 1.3], color: a.hex }], 0.9);
      m.move(drop(1.4, 2.5));
      frog(m, [8, 0, 1.4], "left", 0.5);
      m.still();
    },
  },

  "qa-wolf": {
    back: "#3b3bef",
    color: "#7d7dff",
    them: "Its engineers can write your tests.",
    us: "You ask in plain English.",
    left(m, c) {
      base(m);
      [[8.4, -3.4], [0.2, -3.4], [-8, -3.4]].forEach(([x, z], i) => {
        person(m, [x!, 0, z!], c.main, { top: "#ffe3cc", front: "#f7c9a4", side: "#d9a47c" }, 1.9);
        m.cube([x! - 3, 0, z! + 2.2], [6, 2.2, 2.6], PAPER);
        m.cube([x! - 1.7, 2.2, z! + 3.6], [3.4, 2.3, 0.35], INK, [{ at: [1.35, 0.8], size: [0.7, 0.7], color: "#8f8fff", round: true }]);
        m.move(drop(0.8 - i * 0.25, 5));
      });
    },
    right(m, a) {
      base(m);
      bubble(m, [-11, 4, -3.5], [15.5, 6], PAPER, 2);
      m.sign([-10, 5.6, -3.45], [13.5, 6], say(0.4, 2.6, 1.7, "“Buy a shirt with", "#0c110d") + say(0.4, 4.8, 1.7, "my saved card.”", "#0c110d"));
      m.move(pop(1.3, 0.5), [-3, 6, -4]);
      m.cube([-2.6, 0, 0.6], [13, 1.2, 5.4], a.main);
      m.sign([-2.6, 1.22, 0.6], [13, 5.4], say(1.3, 3.7, 3, "Buy", "#fff"), true);
      m.move({ at: 2.72, for: 0.3, ease: "ease-in-out", frames: [{ t: 0 }, { t: 0.4, d: [0, -0.5, 0] }, { t: 1 }] });
      frog(m, [7.4, 1.2, 3.3], "front", 0.42);
      m.move(hops(1.7, [[-17.4, -1.2, 1.2], [-13, -1.2, 1.2], [0, 0, 0]], { height: 6 }));
    },
  },

  meticulous: {
    back: "#2a2130",
    color: "#ee9c74",
    them: "Plays back recorded visits.",
    us: "Runs your server for real.",
    left(m, c) {
      base(m);
      m.cube([-9, 0, -1.6], [18, 11.4, 2.2], c.main, [
        { at: [1.2, 1], size: [15.6, 6.8], color: "#fff4ec" },
        { at: [1.2, 1], size: [15.6, 1.1], color: "#a773d0" },
        { at: [3.4, 3.2], size: [11.2, 3.6], color: "#2a2130" },
        { at: [4.2, 9], size: [9.6, 2.4], color: c.main.side },
      ]);
      m.still();
      for (const [i, x] of [-3.6, 3.6].entries()) {
        const wheel = `<circle r="1.5" fill="#fff"/><g class="reel${i}">${ring(6, 1.15, 0.7, "#2a2130")}</g><circle r=".5" fill="#2a2130"/>`;
        m.sign([x, 6.4, 0.65], [0, 0], wheel);
        m.spin(`reel${i}`, 0.4, 2.2, -540, 0);
      }
      m.still();
    },
    right(m, a) {
      base(m);
      const at: V = [-4.5, 0, -3.5];
      server(m, at, [9, 7], [PAPER, PAPER, PAPER, PAPER], "#c3cfc8", 2.3);
      m.still();
      for (let i = 0; i < 4; i++) {
        m.sign([at[0], i * 2.3, 3.55], [9, 2.05], [0, 1, 2].map((k) => bar(0.6 + k * 0.8, 0.6, 0.5, 0.5, a.hex)).join(""));
        m.move(appear(1.7 + i * 0.28));
      }
      frog(m, [0.2, 9.2, 0], "front", 0.5);
      m.still();
    },
  },

  mabl: {
    back: "#f6e3fb",
    color: "#c04fe0",
    them: "Tests the address you give it.",
    us: "Tests a copy on your own machine.",
    left(m, c) {
      base(m);
      cloud(m, [-8.5, 5.4, -4], { top: "#fff", front: "#fff", side: "#d9a5e6" });
      m.move(slide(0.2, [-5, 1, 0], 1.4, true));
      page(m, [-5, 0, 0], [10, 6.4], PAPER, "#1e1b5a", [{ at: [0.8, 2], size: [4.4, 0.6], color: "#1d2320" }, { at: [0.8, 3.1], size: [8.4, 0.8], color: "#f0dcf5" }, { at: [0.8, 4.5], size: [3.4, 1.1], color: c.hex }]);
      m.still();
    },
    right(m, a) {
      base(m);
      laptop(m, [-8, 0, -4.2], [14, 9.4, 6.6], PAPER, "#f4faf5", [
        { at: [0.4, 0.4], size: [13.2, 1], color: a.deep.front },
        { at: [1.6, 2.4], size: [5, 0.7], color: "#1d2320" },
        { at: [1.6, 3.8], size: [10.8, 1], color: a.soft },
        { at: [1.6, 5.8], size: [4, 1.4], color: a.hex },
      ]);
      m.still();
      frog(m, [2.4, 0.6, -0.6], "front", 0.42);
      m.move(hops(1.5, [[7.6, -0.6, 3], [7.6, -0.6, 3], [0, 0, 0]], { height: 6 }));
    },
  },

  autosana: {
    back: "#ebebea",
    color: "#23272a",
    them: "Uses your phone app for you.",
    us: "Checks the data behind it, too.",
    left(m) {
      base(m);
      const apps = (tint: string): Mark[] => Array.from({ length: 6 }, (_, i): Mark => ({ at: [1.1 + (i % 2) * 2.7, 2.2 + Math.floor(i / 2) * 2.7], size: [2.1, 2.1], color: tint }));
      phone(m, [-8.5, 0, -2], [7, 13], INK, "#ffffff", apps("#dfe3e1"));
      phone(m, [2, 0, -2], [7, 13], PAPER, "#1d2320", apps("#4a524e"));
      m.still();
      for (const [i, x] of [-7.4, 3.1].entries()) {
        m.sign([x, 13 - 2.2 - 2.1, -1.15], [2.1, 2.1], `${bar(0, 0, 2.1, 2.1, i ? "#10b981" : "#f26522")}<g transform="translate(1.05 1.05)">${TICK("#fff", 0.85)}</g>`);
        m.move(pop(0.7 + i * 0.5), [x + 1, 9.8, -1.15]);
      }
    },
    right(m, a) {
      base(m);
      m.wire([[-4.5, 0.1, 0], [-1, 0.1, 2.8], [5.4, 0.1, 0]], a.deep.front, 0.7);
      m.still();
      phone(m, [-10.5, 0, -2], [6.4, 12], PAPER, a.soft, [{ at: [1.1, 2.4], size: [3.4, 0.7], color: "#1d2320" }, { at: [1.1, 4], size: [4.2, 1], color: "#fff" }, { at: [1.1, 5.6], size: [4.2, 1], color: "#fff" }, { at: [1.1, 8.6], size: [4.2, 1.6], color: a.hex }]);
      database(m, [5.4, 0, 0], 4.4, [a.main, a.deep, a.main], 1.9);
      m.still();
      frog(m, [5.4, 5.7, 0], "front", 0.5);
      m.move(hops(1.4, [[-12, -5.7, 5], [-6, -5.7, 5.2], [0, 0, 0]], { height: 5 }));
    },
  },

  playwright: {
    back: "#fde4e1",
    color: "#e2574c",
    them: "One test, three browsers.",
    us: "Can run your Playwright tests, too.",
    left(m) {
      base(m);
      const heads = ["#e2574c", "#2ead33", "#2b6cb0"];
      for (const i of [2, 1, 0]) {
        const at: V = [-11.6 + i * 8, 0, -2.4];
        page(m, at, [7.2, 9.4], PAPER, heads[i]!, [{ at: [0.8, 2], size: [3.4, 0.6], color: "#1d2320" }, { at: [0.8, 3.2], size: [5.6, 0.9], color: "#e7ebe8" }]);
        m.still();
        m.coin([at[0] + 3.6, 2.7, at[2] + 1.4], 1.7, 0.5, paint(heads[i]!), TICK("#fff", 1.05));
        m.move(pop(0.5 + i * 0.4), [at[0] + 3.6, 2.7, at[2] + 1.4]);
      }
    },
    right(m, a) {
      base(m);
      code(m, [-9.6, 3.4, -0.6], [7, 8.4], { top: "#fff", front: "#fdeae8", side: "#e2574c" }, "#e2574c", {}, 0.6);
      m.move(slide(1.2, [0, 3.4, 0], 0.9, true));
      m.cube([-11.6, 0, 0.1], [12.6, 5.8, 4], a.main, [
        { on: "top", at: [1.8, 0.4], size: [8.6, 0.6], color: "#0c2a14" },
        { at: [1.2, 1.4], size: [6, 3.6], color: "#fff" },
      ]);
      m.sign([-10.4, 0.8, 4.15], [6, 3.6], say(0.8, 2.4, 1.7, "Tests", "#0c110d"));
      m.still();
      badge(m, [-1.5, 2.7, 4.6], true, 2.2, 1.5);
      frog(m, [7.8, 0, 1], "left", 0.5);
      m.still();
    },
  },

  cypress: {
    back: "#dff3ec",
    color: "#4fbf93",
    them: "Steps back through a failed test.",
    us: "Starts the app for you.",
    left(m, c) {
      base(m);
      for (let i = 0; i < 4; i++) {
        const at: V = [2 - i * 3.9, 0, -5.4 + i * 3];
        page(m, at, [9, 9], i === 1 ? c.main : PAPER, i === 3 ? BROKEN.front : "#1b1e2e", [{ at: [0.8, 2], size: [4, 0.6], color: "#1d2320" }, { at: [0.8, 3.2], size: [7.4, 0.9], color: i === 1 ? "#d9f5ea" : "#e7ebe8" }, { at: [0.8, 4.7], size: [7.4, 0.9], color: i === 1 ? "#d9f5ea" : "#e7ebe8" }], 0.5);
        if (i) m.move({ at: 0.4 + (3 - i) * 0.3, for: 0.6, frames: [{ t: 0, d: [3.9 * i, 0, -3 * i], o: 1 }, { t: 1 }] });
        else m.still();
      }
    },
    right(m, a) {
      base(m);
      page(m, [-2.4, 0, -5.4], [13.4, 11.4], INK, "#0c110d", [], 1);
      m.still();
      m.sign([-2.4, 0, -4.35], [13.4, 11.4], bar(0.5, 1.3, 12.4, 9.6, "#ffffff") + bar(1.4, 2.5, 6, 0.8, "#1d2320") + bar(1.4, 4.1, 10.4, 1.1, a.soft) + bar(1.4, 5.9, 10.4, 1.1, a.soft) + bar(1.4, 8, 5, 1.6, a.hex));
      m.move(appear(2.5, 0.2));
      m.cube([-11.4, 0, -0.6], [7.6, 1.1, 7], INK);
      m.still();
      m.drum([-7.6, 1.1, 2.9], 3.2, 1, BROKEN);
      m.move({ at: 2.3, for: 0.3, ease: "ease-in-out", frames: [{ t: 0 }, { t: 0.4, d: [0, -0.6, 0] }, { t: 1 }] });
      frog(m, [-7.6, 2.1, 2.9], "front", 0.34);
      m.move({ at: 1.5, for: 1.1, ease: "linear", frames: [{ t: 0, ease: "ease-out" }, { t: 0.4, d: [0, 5, 0], ease: "ease-in" }, { t: 0.76 }, { t: 0.86, d: [0, -0.6, 0] }, { t: 1 }] });
    },
  },

  selenium: {
    back: "#e4edf5",
    color: "#5c8db8",
    them: "Your code drives real browsers.",
    us: "Many checks need no code.",
    left(m, c) {
      base(m);
      const views: V[] = [[-1.5, 0, -5.4], [6, 0, -5.4], [-1.5, 0, 1.6], [6, 0, 1.6]];
      for (const [x, , z] of views) m.wire([[-7.5, 0.05, 0.4], [x + 2.8, 0.05, z + 0.4]], c.hex, 0.4);
      m.still();
      code(m, [-11.5, 0, -1], [7, 9.4], c.main, "#ffffff", {}, 0.8);
      m.still();
      views.forEach(([x, y, z], i) => {
        page(m, [x, y, z], [5.8, 5], PAPER, "#1d2320", [{ at: [0.7, 1.9], size: [4.4, 0.8], color: "#d5e2ee" }, { at: [0.7, 3.3], size: [2.4, 0.9], color: c.hex }], 0.6);
        m.move(pop(0.5 + i * 0.2), [x + 2.9, 0, z]);
      });
    },
    right(m, a) {
      base(m);
      frog(m, [2.6, 9.2, -5], "front", 0.4);
      m.move(slide(2.7, [0, -4.6, 0], 0.5));
      m.cube([-7.2, 0, -2], [12.4, 11.6, 1], a.main, [{ at: [0.9, 1.2], size: [10.6, 9.6], color: "#fff" }]);
      m.cube([-5.6, 10.8, -1], [5.2, 1.6, 0.7], INK);
      m.sign([-6.3, 0.8, -0.95], [10.6, 9.6], ["Pages", "Data", "Speed", "Keys"].map((word, i) => say(3.2, 2.35 + i * 2.2, 1.65, word)).join(""));
      m.still();
      for (let i = 0; i < 4; i++) {
        m.sign([-4.7, 8.6 - i * 2.2, -0.9], [0, 0], `<circle r=".95" fill="${OK}"/>${TICK("#fff", 0.62)}`);
        m.move(pop(1.5 + i * 0.28), [-4.7, 8.6 - i * 2.2, -0.9]);
      }
    },
  },

  puppeteer: {
    back: "#d8f4ee",
    color: "#2fb5a2",
    them: "Your code moves the browser.",
    us: "Tells you what broke.",
    left(m, c) {
      base(m);
      const swing = { at: 0.4, for: 1.9, ease: "ease-in-out", frames: [{ t: 0, d: [-5, 0, 0] as V }, { t: 0.35, d: [3, 0.8, 0] as V }, { t: 0.7, d: [-1.5, 0, 0] as V }, { t: 1 }] };
      page(m, [-5.5, 0.8, -1.4], [11, 6.8], PAPER, c.main.front, [{ at: [0.8, 2], size: [5, 0.7], color: "#1d2320" }, { at: [0.8, 3.3], size: [9.4, 0.9], color: "#dcefeb" }, { at: [0.8, 5], size: [4, 1.3], color: c.hex }], 0.8);
      m.layered();
      for (const x of [-5, 0, 5]) m.wire([[x, 7.6, -1], [x * 0.9, 12, -1]], "#1d2320", 0.18);
      m.layered();
      m.cube([-6, 12, -1.5], [12, 0.9, 1], c.main);
      m.layered();
      m.cube([-0.6, 12.9, -4], [1.2, 0.9, 6], c.main);
      m.move(swing);
    },
    right(m, a) {
      base(m);
      m.cube([-10, 0, -3], [14.6, 11.6, 0.9], PAPER, [{ at: [0, 0], size: [14.6, 2.3], color: a.deep.front }]);
      m.sign([-10, 0, -2.05], [14.6, 11.6], say(1, 1.65, 1.35, "Antifailure", "#fff") + ["Sign in works", "Checkout stops", "Orders load"].map((words, i) => say(3.5, 4.75 + i * 2.7, 1.3, words)).join(""));
      m.still();
      [true, false, true].forEach((good, i) => {
        const at: V = [-10 + 1.9, 11.6 - 4.25 - i * 2.7, -2];
        m.sign(at, [0, 0], `<circle r="1" fill="${good ? OK : BROKEN.front}"/>${good ? TICK("#fff", 0.62) : CROSS("#fff", 0.62)}`);
        m.move(pop(1.6 + i * 0.35), at);
      });
      frog(m, [8.8, 0, 1.4], "left", 0.5);
      m.still();
    },
  },

  k6: {
    back: "#e4deff",
    color: "#7d64ff",
    them: "Sends a crowd to an address.",
    us: "Tries the old and the new, side by side.",
    left(m, c) {
      base(m);
      server(m, [5.4, 0, -4], [6, 6.4], [PAPER, PAPER, PAPER, PAPER], c.hex, 2.1);
      m.still();
      for (let row = 0; row < 4; row++)
        for (let k = 0; k < 5; k++) {
          person(m, [2.6 - k * 3.1, 0, -5 + row * 3.3], (row + k) % 3 ? c.main : INK, (row + k) % 3 ? { top: "#e9e3ff", front: "#cfc3ff", side: "#a08ff0" } : c.main, 1);
          m.move(slide(0.2 + k * 0.12 + row * 0.05, [-14.6 + k * 3.1, 0, 0], 1.3, true));
        }
    },
    right(m, a) {
      base(m);
      for (const [i, z] of [-3.6, 3.2].entries()) {
        const long = i ? 16 : 7;
        const bar: [V, V] = [[-6, 0, z - 1.3], [long, 1.6, 2.6]];
        m.within(...bar, () => {
          m.cube(...bar, i ? BROKEN : a.main);
          m.move({ at: 1.1, for: long / 9, ease: "linear", frames: [{ t: 0, d: [-long, 0, 0] }, { t: 1 }] });
        });
        m.cube([-11.6, 0, z - 2.3], [5.6, i ? 2.4 : 4, 4.6], i ? a.deep : PAPER);
        m.sign([-11.6, i ? 2.42 : 4.02, z - 2.3], [5.6, 4.6], say(2.8, 3.25, 2.9, i ? "New" : "Old", i ? "#fff" : "#0c110d", ' text-anchor="middle"'), true);
        m.still();
      }
      frog(m, [6.6, 0, -3.4], "left", 0.42);
      m.still();
    },
  },

  neon: {
    back: "#0f1112",
    color: "#34d59a",
    them: "Copies your database.",
    us: "Copies your whole app.",
    left(m, c) {
      base(m);
      m.wire([[-6, 0.05, 0], [6.4, 0.05, 0]], c.hex, 0.6);
      m.still();
      database(m, [6.4, 0, 0], 4, [c.main, c.main, c.main], 2.3);
      m.move(slide(0.5, [-12.4, 0, 0], 1));
      database(m, [-6, 0, 0], 4, [INK, INK, INK], 2.3);
      m.still();
    },
    right(m, a) {
      base(m);
      const app = (x: number, main: Paint, deep: Paint, button: string) => {
        database(m, [x - 2.4, 0, 2.2], 2.7, [deep, main], 1.7);
        m.cube([x + 1.2, 0, 0.4], [3.8, 3.2, 3.8], main, [{ at: [0.6, 0.7], size: [0.5, 0.5], color: "#fff" }, { at: [1.4, 0.7], size: [0.5, 0.5], color: "#fff" }, { at: [0.6, 1.9], size: [2.6, 0.35], color: "#fff" }]);
        page(m, [x - 4.8, 0, -4], [9.6, 9], PAPER, deep.front, [{ at: [0.8, 1.9], size: [4.4, 0.7], color: "#1d2320" }, { at: [0.8, 3.2], size: [8, 1], color: button }]);
      };
      const grey = { top: "#eef2ef", front: "#c5cfc9", side: "#98a69e" };
      app(7, a.main, a.deep, a.soft);
      m.layered();
      frog(m, [4.6, 3.4, 2.2], "front", 0.32);
      m.move(slide(1.6, [-13.6, 0, 0], 1.1));
      app(-6.6, grey, { top: "#aebab3", front: "#87958d", side: "#66756c" }, "#e4e9e6");
      m.still();
    },
  },

  signadot: {
    back: "#dfe8ff",
    color: "#1f4fe0",
    them: "Starts only the parts you changed.",
    us: "Copies the whole app each time.",
    left(m, c) {
      base(m);
      grid(m, (i, k) => (i === 2 && k === 1 ? null : PAPER));
      m.still();
      const at: V = [-10 + 2 * 5.2, 3.2, -6 + 4.2];
      m.cube(at, [4.2, 3, 3.2], c.main, [{ at: [0.6, 0.7], size: [0.6, 0.6], color: "#fff" }, { at: [1.6, 0.7], size: [0.6, 0.6], color: "#fff" }, { at: [0.6, 1.8], size: [3, 0.35], color: "#fff" }]);
      m.move({ at: 0.5, for: 0.8, frames: [{ t: 0, d: [0, -3.2, 0] }, { t: 1 }] });
    },
    right(m, a) {
      base(m);
      for (let k = 0; k < 3; k++)
        for (let i = 3; i >= 0; i--) {
          grid(m, (x, z) => (x === i && z === k ? ((i + k) % 2 ? a.main : a.deep) : null), [i, k]);
          m.move(drop(0.5 + (3 - i) * 0.12 + k * 0.16, 1.8));
        }
      frog(m, [-2.7, 3, -0.2], "front", 0.4);
      m.move(drop(1.7, 2.4));
    },
  },

  tonic: {
    back: "#eeddff",
    color: "#8000ff",
    them: "Makes safe test data.",
    us: "Tests your app on safe data.",
    left(m, c) {
      base(m);
      m.cube([-9.5, 0, -2.6], [18.5, 12.6, 0.9], PAPER, [{ at: [0, 0], size: [18.5, 2.2], color: "#e9ddf6" }]);
      m.sign([-9.5, 0, -1.65], [18.5, 12.6], say(1, 1.6, 1.3, "Name", "#3d0a70") + say(11.6, 1.6, 1.3, "Paid", "#3d0a70") + ["Maria Lopez", "Tom Becker", "Anna Meyer", "Sam Carter"].map((who, i) => say(1, 4.4 + i * 2.5, 1.5, who) + say(11.6, 4.4 + i * 2.5, 1.5, ["$42", "$18", "$97", "$63"][i]!)).join(""));
      m.still();
      for (let i = 0; i < 4; i++) {
        m.cube([-9, 12.6 - 5 - i * 2.5, -1.7], [9.6, 1.9, 0.25], c.main);
        m.sign([-9, 12.6 - 5 - i * 2.5, -1.4], [9.6, 1.9], say(0.6, 1.45, 1.4, ["Person 1", "Person 2", "Person 3", "Person 4"][i]!, "#fff"));
        m.move(pop(0.6 + i * 0.25), [-4.2, 8.5 - i * 2.5, -1.5]);
      }
    },
    right(m, a) {
      base(m);
      for (let i = 0; i < 3; i++) m.cube([-10.4, i * 1.5, -4.6], [16.4, 1.25, 9.4], i === 2 ? a.main : i ? PAPER : a.deep, [{ at: [0.8, 0.45], size: [5, 0.4], color: i === 1 ? a.hex : "#fff" }, { at: [9, 0.45], size: [3, 0.4], color: i === 1 ? a.hex : "#fff" }]);
      m.still();
      page(m, [-8.4, 4.3, -3], [11.6, 8.4], PAPER, a.deep.front, [{ at: [0.8, 2], size: [5, 0.7], color: "#1d2320" }, { at: [0.8, 3.3], size: [10, 1], color: a.soft }, { at: [0.8, 5.4], size: [4.6, 1.5], color: a.hex }]);
      m.move(drop(1, 2));
      badge(m, [2.4, 11.6, -1.4], true, 2.8, 1.8);
      frog(m, [2.2, 4.3, 1.6], "front", 0.36);
      m.move(hops(2, [[8.2, -4.3, 2.4], [8.2, -4.3, 2.4], [0, 0, 0]], { height: 4 }));
    },
  },

  localstack: {
    back: "#1c1140",
    color: "#7b4dff",
    them: "Stands in for cloud services.",
    us: "Can run it inside your app’s copy.",
    left(m, c) {
      base(m);
      laptop(m, [-9, 0, -4.6], [17, 8.6, 9.6], PAPER, "#150c33");
      m.still();
      [["Code", 2], ["Queue", 1], ["Files", 0]].forEach(([word, i]) => {
        const at: V = [-8 + Number(i) * 5.4, 0.6, -2.6];
        m.cube(at, [4.8, 4.8, 3.4], i === 1 ? c.main : paint("#4b2bd1"));
        m.sign([at[0], at[1], at[2] + 3.45], [4.8, 4.8], say(2.4, 2.95, 1.45, String(word), "#fff", ' text-anchor="middle"'));
        m.move(drop(0.4 + Number(i) * 0.25, 4));
      });
    },
    right(m, a) {
      base(m);
      m.cube([-10.4, 0, -5.4], [17, 1, 10.8], a.deep);
      page(m, [-9.4, 1, -4.4], [9, 9], PAPER, a.deep.front, [{ at: [0.8, 1.9], size: [4.4, 0.7], color: "#1d2320" }, { at: [0.8, 3.2], size: [7.4, 1], color: a.soft }, { at: [0.8, 5], size: [3.6, 1.3], color: a.hex }]);
      database(m, [-5.2, 1, 1.6], 2.7, [a.main, a.main], 1.7);
      m.still();
      m.cube([1, 1, -2], [4.6, 4.6, 4.6], paint("#7b4dff"));
      m.sign([1, 1, 2.65], [4.6, 4.6], say(2.3, 2.1, 1.5, "Local", "#fff", ' text-anchor="middle"') + say(2.3, 3.75, 1.5, "Stack", "#fff", ' text-anchor="middle"'));
      m.layered();
      frog(m, [3.3, 5.6, 0.2], "front", 0.3);
      m.move(slide(1, [0, 3.5, 0], 0.9, true));
    },
  },

  testcontainers: {
    back: "#d5eff3",
    color: "#17a3b8",
    them: "Starts a database for your test.",
    us: "Starts your whole app.",
    left(m, c) {
      base(m);
      container(m, [-7.5, 0, -5.4], [14, 9.6, 7], c.main);
      m.sign([-6.9, 0.5, 1.65], [12.8, 8.6], bar(0, 0, 12.8, 8.6, "#0f3f49"));
      m.within([-6.9, 0.5, 1.65], [12.8, 8.6, 9], () => {
        database(m, [-0.5, 0, 3.2], 3.4, [PAPER, PAPER, PAPER], 1.9);
        m.move({ at: 0.5, for: 1.1, frames: [{ t: 0, d: [0, 0.4, -7] }, { t: 1 }] });
      });
      m.cube([6, 0.3, 1.6], [0.4, 9, 5], c.main);
      m.still();
    },
    right(m, a) {
      base(m);
      container(m, [-11.4, 0, -4.4], [20.4, 3.4, 8], a.deep);
      m.still();
      page(m, [2.6, 3.4, -1], [6, 6.4], PAPER, a.hex, [{ at: [0.7, 1.9], size: [3, 0.6], color: "#1d2320" }, { at: [0.7, 3], size: [4.6, 0.8], color: a.soft }, { at: [0.7, 4.4], size: [2.6, 1.1], color: a.hex }]);
      m.move(drop(1.1, 1.8));
      server(m, [-3.4, 3.4, -2.8], [5, 5], [PAPER, PAPER, PAPER], a.hex, 1.9);
      m.move(drop(0.8, 3));
      database(m, [-7.6, 3.4, -0.4], 2.9, [a.main, a.main, a.main], 1.8);
      m.move(drop(0.5, 3));
      frog(m, [0.6, 0, 5.6], "front", 0.36);
      m.still();
    },
  },

  snyk: {
    back: "#e6e0fa",
    color: "#7a4fd0",
    them: "Finds unsafe packages.",
    us: "Finds what your change breaks.",
    left(m, c) {
      base(m);
      const boxes: [V, V][] = [[[-10.6, 0, -4], [6.6, 5.4, 6]], [[-2.8, 0, -4], [6.6, 5.4, 6]], [[5, 0, -4], [6.6, 5.4, 6]], [[-6.6, 5.4, -3.6], [6, 4.6, 5.2]]];
      boxes.forEach(([at, size], i) => {
        const bad = i === 1;
        const look = bad ? c.main : { top: "#f3e1c4", front: "#e3c79c", side: "#bf9f70" };
        m.cube(at, size, look, [{ at: [size[0] / 2 - 0.6, 0], size: [1.2, 2], color: bad ? "#fff" : "#fff7ea" }, { on: "top", at: [size[0] / 2 - 0.6, 0], size: [1.2, size[2]], color: bad ? "#fff" : "#fff7ea" }]);
      });
      m.still();
      m.coin([0.6, 2.7, 3], 1.9, 0.6, BROKEN, `<path d="M0-1V.2M0 .95V1" stroke="#fff" style="stroke-width:.5px;vector-effect:none" stroke-linecap="round"/>`);
      m.move(pop(0.8, 0.5), [0.6, 2.7, 3]);
    },
    right(m, a) {
      base(m);
      for (let y = 0; y < 3; y++)
        for (let x = 2; x >= 0; x--) {
          if (x === 1 && y === 1) continue;
          m.cube([-7.6 + x * 4.6, y * 4.1, -3.4], [4.6, 4.1, 3.4], (x + y) % 2 ? PAPER : a.main);
          if (x === 1 && y === 0) frog(m, [-0.7, 4.1, -2], "front", 0.3);
        }
      m.still();
      m.cube([4.6, 0, 1.8], [4.4, 3.9, 3.4], BROKEN);
      m.sign([6.8, 1.95, 5.25], [0, 0], CROSS("#fff", 1.2));
      m.move({ at: 1.5, for: 0.9, ease: "linear", frames: [{ t: 0, d: [-7.6, 4.1, -5.2], ease: "ease-in" }, { t: 0.4, d: [-5, 4.1, 0], ease: "ease-in" }, { t: 0.8, ease: "ease-out" }, { t: 0.9, d: [0, 0.5, 0], ease: "ease-in" }, { t: 1 }] });
    },
  },

  gitguardian: {
    back: "#0b1a3d",
    color: "#4e73db",
    them: "Finds leaked keys, old ones too.",
    us: "Finds changes that lock your data.",
    left(m, c) {
      base(m);
      for (let i = 0; i < 6; i++) m.cube([-8.5, i * 1.15, -4], [15, 0.95, 8.4], i === 2 ? c.main : PAPER, [{ at: [0.8, 0.3], size: [[6, 9, 5, 8, 7, 9][i]!, 0.35], color: i === 2 ? "#fff" : "#aeb8d0" }]);
      m.still();
      const gold = paint("#ffc531");
      m.coin([-3.6, 10.6, 1], 2.3, 0.8, gold, `<circle r="1" fill="#0b1a3d"/>`);
      m.cube([-1.6, 10.1, 0.2], [7, 1.1, 0.8], gold);
      m.cube([2.6, 8.5, 0.2], [1, 1.6, 0.8], gold);
      m.cube([4.4, 8.5, 0.2], [1, 1.6, 0.8], gold);
      m.move({ at: 0.6, for: 1, frames: [{ t: 0, d: [-9, -7, 5], o: 0 }, { t: 0.2, d: [-8, -7, 4.4], o: 1 }, { t: 1 }] });
    },
    right(m, a) {
      base(m);
      database(m, [-5.4, 0, -0.6], 5, [a.deep, a.main, a.deep], 2.2);
      m.still();
      m.sign([-7.65, 5.9, 4.9], [4.5, 3.6], `<path d="M.6 3.9V2a1.65 1.65 0 0 1 3.3 0V3.9" fill="none" stroke="#1d2320" style="stroke-width:.85px;vector-effect:none"/>`);
      m.move({ at: 1.7, for: 0.45, frames: [{ t: 0, d: [0, 1.4, 0], o: 0 }, { t: 0.3, d: [0, 1.4, 0] }, { t: 1 }] });
      m.cube([-8.2, 1.4, 4.4], [5.6, 4.6, 1], BROKEN, [{ at: [2.3, 1.4], size: [1, 1.9], color: "#0c110d" }]);
      m.move(pop(1.4, 0.4), [-5.4, 3.6, 4.9]);
      frog(m, [6.6, 0, 0.6], "left", 0.55);
      m.still();
    },
  },
};

/* the four parts of an app: its pages, its code, its data and its traffic */
function parts(m: Model, look: (i: number) => Paint, when = 0) {
  const icon = (i: number, ink: string) =>
    [
      `<rect x="-1.7" y="-1.4" width="3.4" height="2.8" fill="none" stroke="${ink}" style="stroke-width:.4px;vector-effect:none"/><path d="M-1.7-.5H1.7" stroke="${ink}" style="stroke-width:.4px;vector-effect:none"/>`,
      `<path d="M-.8-1.2L-2 0L-.8 1.2M.8-1.2L2 0L.8 1.2" fill="none" stroke="${ink}" style="stroke-width:.45px;vector-effect:none" stroke-linecap="round" stroke-linejoin="round"/>`,
      `<ellipse cy="-1.1" rx="1.6" ry=".6" fill="none" stroke="${ink}" style="stroke-width:.4px;vector-effect:none"/><path d="M-1.6-1.1V1.1a1.6 .6 0 0 0 3.2 0V-1.1M-1.6 0a1.6 .6 0 0 0 3.2 0" fill="none" stroke="${ink}" style="stroke-width:.4px;vector-effect:none"/>`,
      `<path d="M-1.6 1.4V.2M-.5 1.4V-.6M.6 1.4V-.1M1.7 1.4V-1.4" stroke="${ink}" style="stroke-width:.6px;vector-effect:none"/>`,
    ][i]!;
  [[0, 1, 0], [0, 0, 1], [1, 1, 2], [1, 0, 3]].forEach(([y, x, i], order) => {
    const at: V = [-6.6 + x! * 7.1, y! * 5.5, -3];
    const paper = look(i!) === PAPER;
    m.cube(at, [7.1, 5.5, 5], look(i!));
    m.sign([at[0] + 3.55, at[1] + 2.75, 2.05], [0, 0], icon(i!, paper ? "#b3beb7" : "#fff"));
    if (when) m.move(drop(when + order * 0.25, 3));
  });
  m.still();
}

function grid(m: Model, look: (i: number, k: number) => Paint | null, only?: [number, number]) {
  for (let k = 0; k < 3; k++)
    for (let i = 3; i >= 0; i--) {
      if (only && (only[0] !== i || only[1] !== k)) continue;
      const paper = look(i, k);
      if (!paper) continue;
      const dot = paper === PAPER ? "#b3beb7" : "#fff";
      m.cube([-10 + i * 5.2, 0, -6 + k * 4.2], [4.2, 3, 3.2], paper, [{ at: [0.6, 0.7], size: [0.6, 0.6], color: dot }, { at: [1.6, 0.7], size: [0.6, 0.6], color: dot }, { at: [0.6, 1.8], size: [3, 0.35], color: dot }]);
    }
}

function container(m: Model, at: V, size: V, look: Paint) {
  const ribs = Math.floor(size[0] / 1.3);
  m.cube(at, size, look, [
    ...Array.from({ length: ribs }, (_, i): Mark => ({ at: [0.5 + i * ((size[0] - 0.6) / ribs), 0.7], size: [0.35, size[1] - 1.4], color: look.side })),
    ...Array.from({ length: 4 }, (_, i): Mark => ({ on: "side", at: [0.7 + i * ((size[2] - 0.6) / 4), 0.7], size: [0.3, size[1] - 1.4], color: mix(look.side, "#000000", 0.25) })),
  ]);
}

/** Small marks around a circle, such as the hours of a clock. */
function ring(count: number, radius: number, long: number, color: string): string {
  return Array.from({ length: count }, (_, i) => {
    const [x, y] = [Math.cos((i / count) * 2 * Math.PI), Math.sin((i / count) * 2 * Math.PI)].map((v) => Math.round(v * 1000) / 1000) as [number, number];
    return `<path d="M${x * radius} ${y * radius}L${x * (radius + long * 0.9)} ${y * (radius + long * 0.9)}" stroke="${color}" style="stroke-width:.3px;vector-effect:none"/>`;
  }).join("");
}
function lines(color: string): Mark[] {
  return [0, 1, 2].map((i): Mark => ({ on: "top", at: [0.6, 0.6 + i * 0.85], size: [[2.8, 2, 2.4][i]!, 0.35], color }));
}

/** Both halves of the picture at the top of a comparison, on one scale, so that their floors are level. */
export function versus(name: string) {
  const picture = pictures[name];
  if (!picture) throw new Error(`the comparison ${name} has no picture in pictures.ts`);
  const look = (hex: string, deep: string): Look => ({ hex, main: paint(hex), deep: paint(deep), soft: mix(hex, "#ffffff", 0.78) });
  const them = new Model("l", LINE);
  const us = new Model("r", LINE);
  picture.left(them, look(picture.color, mix(picture.color, "#0c110d", 0.6)));
  picture.right(us, look("#3fb50c", "#1f5135"));
  const top = Math.min(them.bounds[1], us.bounds[1]) - 0.6;
  const bottom = Math.max(them.bounds[3], us.bounds[3]) + 0.4;
  const view = `-15.6 ${Math.round(top * 100) / 100} 31.2 ${Math.round((bottom - top) * 100) / 100}`;
  return { ...picture, dark: isDark(picture.back), view, them: { says: picture.them, ...them.html }, us: { says: picture.us, ...us.html } };
}

const isDark = (hex: string) => [1, 3, 5].reduce((sum, i) => sum + Number.parseInt(hex.slice(i, i + 2), 16), 0) < 400;

/** The colour of a company for the list of all comparisons. The logos are black, so a dark colour is turned from light to dark. */
export function tileOf(name: string): string {
  const back = pictures[name]?.back ?? "#ffffff";
  return isDark(back) ? `--tile:#${(0xffffff - Number.parseInt(back.slice(1), 16)).toString(16).padStart(6, "0")};--flip:invert(1)` : `--tile:${back}`;
}
