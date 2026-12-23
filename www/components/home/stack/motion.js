/* The small movements of the home page.
   The page is complete without this file: it only draws the pictures and lets one thing move in each.

   Nothing here runs forever. A picture plays its event once when it is on the screen, and again when the pointer
   comes to it. The first picture repeats while somebody is there: REST seconds after the last scroll, key or pointer
   movement everything settles on its finished picture and stays still until somebody moves again. */
import { Model, W, D, clamp, ss, mix, fit, climb } from "./model.js";
import { S, SEE, V, LAYER, moment, notesAt, Notes } from "./scenes.js";

const LOCKED = 9.5; // seconds, from the recorded run
const REST = 45;
const $ = (s, r = document) => r.querySelector(s);
const $$ = (s, r = document) => [...r.querySelectorAll(s)];

const setTime = (el, v) => {
  const t = String(Math.floor(v * 38 + 0.001) / 38);
  if (el && el.dataset.t !== t) {
    el.dataset.t = t;
    el.style.setProperty("--t", t);
  }
};

const layers = () =>
  LAYER.map((l, i) => {
    const q = S.at[0][i];
    const bad = climb(S.hit0, i) > 0.5;
    const word = bad ? (i ? "waits" : "locked") : ["orders", "requests", "your code", "checkout"][i];
    return {
      k: "p" + i,
      h: `<b>${l.name}</b><span${bad ? ' class="bad"' : ""}>${word}</span>`,
      at: [q[0] + W / 2, q[1], q[2] - D / 2],
      side: "right",
    };
  });

const onlyThePages = () => {
  for (let i = 0; i < 3; i++) S.at[1][i][3] = 0;
  for (const q of S.at[0]) q[3] = 0;
  S.wall = S.out = 0;
};
const lockUp = (t) => {
  S.hit0 = t <= 0 ? 0 : 0.02 + 0.98 * t;
  S.card = S.out = 0;
};

/* What each picture shows. from, to: its part of the story. sec: how long the event takes. see, az, el: what the camera
   shows and from where. pad: the room left for words (left, right, top, bottom). */
const WIDE = {
  hero: { from: 0, to: 0, sec: LOCKED, see: "both", pad: [30, 30, 16, 18] },
  stop: {
    from: 1.96,
    to: 1.96,
    sec: 6,
    see: "tower",
    az: 40,
    el: 25,
    pad: [8, 104, 14, 18],
    fix: lockUp,
    notes: () => notesAt(1.96, true),
  },
  lock: {
    from: 3.47,
    to: 3.57,
    sec: 7,
    see: "both",
    az: 24,
    el: 25,
    pad: [8, 12, 60, 18],
    fix: () => (S.out = 0),
    notes: (g) => notesAt(g, true),
  },
  out: {
    from: 3.312,
    to: 3.418,
    sec: 3.6,
    see: "blocked",
    az: 20,
    el: 24,
    pad: [4, 6, 70, 8],
    notes: (g) => notesAt(g, true).filter((n) => n.k !== "copy"),
  },
  agent: { from: 3.622, to: 3.7215, sec: 7, see: "desk", az: 8, el: 54, pad: [10, 10, 14, 14], fix: onlyThePages },
};
const TALL = {
  hero: { from: 0, to: 0, sec: LOCKED, see: "both", az: 22, el: 27, pad: [20, 20, 6, 14], apart: 1.95 },
  stop: {
    from: 1.9,
    to: 1.9,
    sec: 4.5,
    see: "tower",
    az: 40,
    el: 25,
    pad: [14, 100, 14, 14],
    fix: lockUp,
    notes: layers,
    apart: 1.95,
  },
  copy: {
    from: 3.07,
    to: 3.215,
    sec: 2.6,
    see: "both",
    az: 24,
    el: 27,
    pad: [16, 16, 58, 12],
    notes: (g) => notesAt(g, true),
    apart: 1.35,
  },
  out: {
    from: 3.312,
    to: 3.418,
    sec: 3.4,
    see: "blocked",
    az: 20,
    el: 24,
    pad: [16, 16, 58, 12],
    notes: (g) => notesAt(g, true),
  },
  lock: {
    from: 1.9,
    to: 1.9,
    sec: 4.5,
    see: "tower",
    az: 40,
    el: 25,
    pad: [14, 100, 14, 14],
    fix: (t) => {
      lockUp(t);
      S.drop0 = 1;
    },
    notes: layers,
    apart: 1.95,
  },
  agent: { from: 3.622, to: 3.7215, sec: 6, see: "desk", az: 8, el: 56, pad: [12, 12, 8, 14], fix: onlyThePages },
};

/* The first picture: a second of calm, the lock, a rest, and back. */
const heroAt = (seconds) => {
  const c = seconds % 17;
  if (c < 1) return [0, "Your change runs here"];
  if (c < 1 + LOCKED) return [(c - 1) / LOCKED, "Locked for at least 9.5 s"];
  if (c < 15.6) return [1, "Check failed. Limit 2 s"];
  return [1 - ss(15.6, 16.8, c), "Your change runs here"];
};
const HERO_DONE = 12;

/** Draws the pictures and starts the movement. Returns what stops all of it. */
export function mount() {
  const stop = new AbortController();
  const { signal } = stop;
  const root = document.documentElement;
  const on = (target, name, fn, options) => target.addEventListener(name, fn, { ...options, signal });
  const phone = matchMedia("(max-width: 860px)").matches;
  const moves = !matchMedia("(prefers-reduced-motion: reduce)").matches;
  // a mouse, not a finger: only there can a picture lean towards the pointer and play again when it comes
  const mouse = matchMedia("(hover: hover) and (pointer: fine)").matches;
  const PIC = phone ? TALL : WIDE;
  const headerHeight = 64;

  // one drawing board for all pictures; each picture is a copy of what was drawn on it
  const board = document.createElement("canvas");
  let model;
  try {
    model = new Model(board, true, true);
  } catch {
    root.classList.add("hm-failed");
    return () => root.classList.remove("hm-failed");
  }
  V.clean = phone;
  V.taller = 1;
  S.slide.fill(0);
  S.flow0 = S.flow1 = 7.3;

  const pics = $$(".hm [data-pic]").filter((f) => f.clientWidth && PIC[f.dataset.pic]);
  const state = new Map(pics.map((f) => [f, { t: f.dataset.pic === "hero" ? 0.4 : 0, x: 0, y: 0, tx: 0, ty: 0 }]));
  const say = $("#herosay");
  // sharpness, lowered once on a computer without a graphics chip or a slow phone
  let cap = 2;
  // pictures drawn in one frame; a slow phone draws one
  let per = 2;

  const draw = (f, W0 = 0, H0 = 0) => {
    const name = f.dataset.pic;
    const P = PIC[name];
    const q = state.get(f);
    const w = f.clientWidth;
    const h = f.clientHeight;
    if (!w || !h) return;
    const d = Math.min(cap, devicePixelRatio || 1);
    const canvas = $("canvas", f) || f.appendChild(document.createElement("canvas"));
    const cw = Math.round(w * d);
    const ch = Math.round(h * d);
    if (canvas.width !== cw || canvas.height !== ch) {
      canvas.width = cw;
      canvas.height = ch;
    }
    let t = clamp((q.t - 0.4) / P.sec);
    if (name === "hero") {
      const [hit, words] = heroAt(q.t);
      t = hit;
      if (say && say.textContent !== words) say.textContent = words;
    }
    const g = mix(P.from, P.to, t);
    const box = { x: 0, y: 0, w, h };
    model.size(Math.max(w, W0), Math.max(h, H0), d);
    S.card = 1;
    V.taller = P.apart || 1;
    moment(g, P.from === P.to && (phone || name === "hero") ? { hit: t } : null, phone);
    P.fix?.(t);
    if (phone && name === "hero" && w < 520) S.out = 0;
    S.night = 0;
    // a wide and low first picture is seen from further down
    const flat = P.az === undefined ? clamp((w / h - 2.7) / 1.1) : 0;
    S.az = P.az ?? 13 - 5 * flat;
    S.el = P.el ?? 22 - 5 * flat;
    [S.tx, S.ty, S.tz, S.k] = fit(SEE[P.see](), S.az, S.el, box, P.pad);
    S.az += q.x * 3;
    S.el += q.y * 2;
    model.draw(S, box);
    const pen = canvas.getContext("2d");
    pen.clearRect(0, 0, cw, ch);
    pen.drawImage(board, 0, 0, cw, ch, 0, 0, cw, ch);
    if (P.notes) {
      if (!f.notes) {
        const layer = document.createElement("div");
        layer.className = "notes";
        f.append(layer);
        f.notes = new Notes(layer);
      }
      f.notes.put(P.notes(g), model, box, true);
    }
    setTime($(".time", f.closest("article, .first")), t);
  };

  const finish = () => {
    for (const f of pics) {
      const q = state.get(f);
      q.t = f.dataset.pic === "hero" ? HERO_DONE : 99;
      q.x = q.y = 0;
      draw(f);
    }
  };

  // ---- who may move, and when
  let paused = !moves;
  let awake = moves;
  let quiet = 0;
  let frame = 0;
  let last = 0;
  let turn = 0;
  const buttons = $$(".hm [data-calm-toggle]");
  const running = () => !paused && awake && !document.hidden;

  const tick = (now) => {
    frame = 0;
    if (!running()) return;
    const dt = Math.min(0.05, (now - last) / 1000 || 0.016);
    last = now;
    quiet += dt;
    if (quiet > REST) return sleep();
    S.flow0 += dt;
    S.flow1 += dt;
    const seen = pics.filter((f) => {
      const r = f.getBoundingClientRect();
      const part = (Math.min(r.bottom, innerHeight) - Math.max(r.top, headerHeight)) / r.height;
      const q = state.get(f);
      if (part > 0.55 || (part > 0 && q.t > 0)) q.t += dt;
      const k = 1 - Math.exp(-dt * 5);
      q.x += (q.tx - q.x) * k;
      q.y += (q.ty - q.y) * k;
      return part > 0;
    });
    const w = Math.max(0, ...seen.map((f) => f.clientWidth));
    const h = Math.max(0, ...seen.map((f) => f.clientHeight));
    // two pictures a frame at most, so the page scrolls smoothly on a small laptop too
    for (let i = 0; i < Math.min(per, seen.length); i++) draw(seen[turn++ % seen.length], w, h);
    frame = requestAnimationFrame(tick);
  };
  const go = () => {
    root.classList.toggle("hm-awake", !paused && awake);
    if (!frame && running()) {
      last = performance.now();
      frame = requestAnimationFrame(tick);
    }
  };
  const sleep = () => {
    awake = false;
    finish();
    go();
  };
  const wake = () => {
    quiet = 0;
    if (awake || !moves) return;
    awake = true;
    go();
  };
  const pause = (value) => {
    paused = value;
    quiet = 0;
    awake = true;
    if (paused) finish();
    for (const b of buttons) {
      b.textContent = paused ? "Play motion" : "Pause motion";
      b.setAttribute("aria-pressed", String(paused));
    }
    go();
  };

  const ready = document.fonts?.ready ?? Promise.resolve();
  ready.then(() => {
    if (signal.aborted) return;
    if (!moves) return finish();
    for (const f of pics) draw(f);
    go();
  });

  let wait = 0;
  on(window, "resize", () => {
    clearTimeout(wait);
    wait = setTimeout(() => !signal.aborted && pics.forEach((f) => draw(f)), 120);
  });
  on(window, "beforeprint", finish);

  if (moves) {
    root.classList.add("hm-alive");
    for (const name of ["scroll", "pointermove", "pointerdown", "keydown"]) on(window, name, wake, { passive: true });
    on(document, "visibilitychange", go);
    for (const b of buttons) on(b, "click", () => pause(!paused));
    // the band between two sections runs five turns; while somebody is there it starts again
    on(document, "animationend", (e) => {
      if (e.animationName !== "hm-strip" || !running()) return;
      root.classList.remove("hm-awake");
      requestAnimationFrame(go);
    });

    // the picture leans a little towards the pointer, and plays again when the pointer comes back to it
    if (mouse) {
      for (const f of pics) {
        const area = f.closest(".cell") || f;
        const q = state.get(f);
        on(area, "pointermove", (e) => {
          const r = f.getBoundingClientRect();
          q.tx = clamp((r.left + r.width / 2 - e.clientX) / r.width, -0.5, 0.5) * 2;
          q.ty = clamp((e.clientY - r.top - r.height / 2) / r.height, -0.5, 0.5) * 2;
        });
        on(area, "pointerleave", () => (q.tx = q.ty = 0));
        if (f.dataset.pic !== "hero")
          on(area, "pointerenter", () => q.t > PIC[f.dataset.pic].sec + 1 && !paused && (q.t = 0.3));
      }
    }

    // the steps light up one after the other, once
    const io = new IntersectionObserver(
      (entries) => {
        for (const e of entries) {
          if (!e.isIntersecting) continue;
          e.target.classList.add("pass");
          io.unobserve(e.target);
        }
      },
      { threshold: 0.6 },
    );
    for (const e of $$(".hm .cell .spec, .hm .cell .fix ol, .hm .st .ans ol")) {
      [...e.children].forEach((li, i) => li.style.setProperty("--i", i));
      io.observe(e);
    }
    signal.addEventListener("abort", () => io.disconnect());

    // on a phone the small drawings in the overview open as they pass the middle of the screen
    if (phone) {
      const rows = $$(".hm .quick li");
      const light = () => {
        if (paused) return;
        const middle = innerHeight * 0.56;
        for (const e of rows) {
          const r = e.getBoundingClientRect();
          e.classList.toggle("lit", r.top < middle && r.bottom > middle);
        }
      };
      on(window, "scroll", light, { passive: true });
      light();
    }

    /* A computer without a graphics chip needs a third of a second for one picture, and every tap would wait for it.
       So the page looks once how fast it is. If it is that slow, a computer shows the finished pictures and draws fewer
       points. A phone measures slow while the page is still loading, so it only draws less sharply and keeps moving. */
    const gaps = [];
    let before = 0;
    const look = (t) => {
      if (signal.aborted || document.hidden) return;
      if (before) gaps.push(t - before);
      before = t;
      if (gaps.length < 7) return requestAnimationFrame(look);
      if (gaps.sort((a, b) => a - b)[3] > 110) {
        cap = 1;
        // a phone is slowest while the page loads, so it keeps moving, less sharp and one picture a frame
        if (mouse) {
          if (!paused) pause(true);
        } else per = 1;
      }
    };
    setTimeout(() => requestAnimationFrame(look), 400);
  }

  return () => {
    stop.abort();
    clearTimeout(wait);
    cancelAnimationFrame(frame);
    root.classList.remove("hm-alive", "hm-awake");
    for (const f of pics) {
      f.replaceChildren();
      delete f.notes;
    }
    model.dispose();
  };
}
