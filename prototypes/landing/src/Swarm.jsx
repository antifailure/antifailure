import { useEffect, useRef, useState } from "react";

/*
 * One population of particles that travels with the reader.
 *
 * Sections declare an empty slot with data-swarm="<shape>" and data-tone.
 * The swarm re-forms into the shape of whichever slot is nearest the middle
 * of the viewport, and between slots it drifts down the page edge as a loose
 * column. Every shape says something about its section: production's rows,
 * four capabilities, a terminal prompt, the command list, the comparison, a
 * verdict, the mark.
 */

const reduced = () => typeof window !== "undefined" && window.matchMedia("(prefers-reduced-motion: reduce)").matches;
const clamp = (v, a = 0, b = 1) => Math.max(a, Math.min(b, v));
const rnd = (a, b) => a + Math.random() * (b - a);

// Sample n points along a set of polylines, with a little thickness.
function strokes(lines, n, w, h, thick = 3, accent = () => false) {
  const segs = [];
  let total = 0;
  lines.forEach((pl, li) => {
    for (let i = 0; i < pl.length - 1; i++) {
      const [x1, y1] = pl[i];
      const [x2, y2] = pl[i + 1];
      const len = Math.hypot((x2 - x1) * w, (y2 - y1) * h);
      segs.push({ x1, y1, x2, y2, len, li });
      total += len;
    }
  });
  const out = [];
  for (let k = 0; k < n; k++) {
    let d = Math.random() * total;
    let s = segs[0];
    for (const g of segs) {
      if (d <= g.len) {
        s = g;
        break;
      }
      d -= g.len;
    }
    const t = s.len ? d / s.len : 0;
    out.push({
      x: (s.x1 + (s.x2 - s.x1) * t) * w + rnd(-thick, thick),
      y: (s.y1 + (s.y2 - s.y1) * t) * h + rnd(-thick, thick),
      a: accent(s.li, t),
    });
  }
  return out;
}

function grid(cells, n, w, h) {
  const out = [];
  for (let k = 0; k < n; k++) {
    const c = cells[k % cells.length];
    out.push({ x: c.x * w, y: c.y * h, a: c.a });
  }
  return out;
}

const SHAPES = {
  // production's row counts: a dense table, one column marked
  rows(n, w, h) {
    const cells = [];
    const R = 9;
    const C = Math.max(12, Math.round((w / h) * R * 1.15));
    for (let r = 0; r < R; r++) {
      const len = r === 0 ? C : Math.round(C * rnd(0.55, 1));
      for (let c = 0; c < len; c++) cells.push({ x: 0.04 + (c / (C - 1)) * 0.92, y: 0.08 + (r / (R - 1)) * 0.84, a: r === 4 && c < len * 0.4 });
    }
    return grid(cells.sort(() => Math.random() - 0.5), n, w, h);
  },
  // four things: four rings, the second one lit
  four(n, w, h) {
    const out = [];
    const centers = [
      [0.28, 0.3],
      [0.72, 0.3],
      [0.28, 0.74],
      [0.72, 0.74],
    ];
    const r = Math.min(w, h) * 0.17;
    for (let k = 0; k < n; k++) {
      const i = k % 4;
      const ang = Math.random() * Math.PI * 2;
      const rr = r * (Math.random() < 0.7 ? 1 : rnd(0.2, 0.75));
      out.push({ x: centers[i][0] * w + Math.cos(ang) * rr, y: centers[i][1] * h + Math.sin(ang) * rr, a: i === 1 });
    }
    return out;
  },
  // a terminal prompt with a cursor
  prompt(n, w, h) {
    const s = Math.min(w / 1.7, h);
    const ox = (w - s * 1.5) / 2;
    const oy = (h - s * 0.8) / 2;
    const P = (x, y) => [(ox + x * s) / w, (oy + y * s) / h];
    return strokes(
      [
        [P(0.05, 0.05), P(0.5, 0.4), P(0.05, 0.75)],
        [P(0.7, 0.78), P(1.45, 0.78)],
      ],
      n,
      w,
      h,
      1.6,
      (li) => li === 1
    );
  },
  // the seven commands, as rows of evenly spaced dots
  steps(n, w, h) {
    const lens = [0.55, 0.85, 0.4, 0.75, 0.35, 0.6, 0.45];
    const gap = 9;
    const cells = [];
    lens.forEach((l, r) => {
      const count = Math.max(2, Math.floor((l * w) / gap));
      for (let c = 0; c < count; c++) cells.push({ x: (c * gap + 2) / w, y: 0.06 + (r / (lens.length - 1)) * 0.88, a: r === 5 });
    });
    return grid(cells.sort(() => Math.random() - 0.5), n, w, h);
  },
  // the comparison: three short columns and one that answers everything
  bars(n, w, h) {
    const hs = [0.32, 0.46, 0.38, 0.95];
    const cells = [];
    const cols = 6;
    hs.forEach((bh, b) => {
      const x0 = 0.08 + b * 0.235;
      const rows = Math.round(bh * 16);
      for (let r = 0; r < rows; r++)
        for (let c = 0; c < cols; c++) cells.push({ x: x0 + (c / (cols - 1)) * 0.15, y: 0.95 - (r / 15) * 0.9, a: b === 3 });
    });
    return grid(cells.sort(() => Math.random() - 0.5), n, w, h);
  },
  // a verdict
  check(n, w, h) {
    const s = Math.min(w, h) * 0.9;
    const ox = (w - s) / 2;
    const oy = (h - s) / 2;
    const P = (x, y) => [(ox + x * s) / w, (oy + y * s) / h];
    return strokes([[P(0.12, 0.52), P(0.4, 0.8), P(0.9, 0.2)]], n, w, h, 4.5, () => true);
  },
  // the mark: four square corners
  mark(n, w, h) {
    const s = Math.min(w, h) * 0.9;
    const ox = (w - s) / 2;
    const oy = (h - s) / 2;
    const P = (x, y) => [(ox + (x / 18) * s) / w, (oy + (y / 18) * s) / h];
    return strokes(
      [
        [P(1.8, 6.4), P(1.8, 1.8), P(6.4, 1.8)],
        [P(11.6, 1.8), P(16.2, 1.8), P(16.2, 6.4)],
        [P(16.2, 11.6), P(16.2, 16.2), P(11.6, 16.2)],
        [P(6.4, 16.2), P(1.8, 16.2), P(1.8, 11.6)],
      ],
      n,
      w,
      h,
      s * 0.035,
      () => true
    );
  },
};

const TONES = {
  light: { base: [15, 15, 16, 0.55], accent: [51, 191, 0, 0.95] },
  dark: { base: [236, 236, 234, 0.6], accent: [72, 214, 22, 1] },
};

const easeInOut = (t) => (t < 0.5 ? 4 * t * t * t : 1 - Math.pow(-2 * t + 2, 3) / 2);
const easeOut = (t) => 1 - Math.pow(1 - t, 3);
const mix = (a, b, t) => a + (b - a) * t;
const DUR = 1150;

export function Swarm({ ready }) {
  const ref = useRef(null);
  const readyRef = useRef(ready);
  readyRef.current = ready;

  useEffect(() => {
    const canvas = ref.current;
    const ctx = canvas.getContext("2d");
    const still = reduced();
    let W = 0;
    let H = 0;
    let dpr = 1;
    let raf = 0;
    let N = 0;
    let parts = [];
    let active = null;
    let tone = TONES.light;
    let fromTone = TONES.light;
    let changedAt = 0;
    let lastY = -1;
    let cache = new Map();

    const size = () => {
      W = window.innerWidth;
      H = window.innerHeight;
      dpr = Math.min(2, window.devicePixelRatio || 1);
      canvas.width = Math.round(W * dpr);
      canvas.height = Math.round(H * dpr);
      canvas.style.width = `${W}px`;
      canvas.style.height = `${H}px`;
      const want = W < 720 ? 220 : 340;
      if (want !== N) {
        N = want;
        const logo = document.querySelector(".hdr .logo svg");
        const lr = logo ? logo.getBoundingClientRect() : { left: 100, top: 21, width: 22, height: 22 };
        // born inside the header logo, where the intro handed off
        parts = Array.from({ length: N }, (_, i) => {
          const x = lr.left + Math.random() * lr.width;
          const y = lr.top + Math.random() * lr.height + window.scrollY;
          return { i, fx: x, fy: y, x, y: y - window.scrollY, k: i, start: 0, fa: 0, a: 0, acc: false, facc: false };
        });
      }
      cache = new Map();
    };

    const shapeOf = (el) => {
      const r = el.getBoundingClientRect();
      const key = `${el.dataset.swarm}:${Math.round(r.width)}x${Math.round(r.height)}`;
      let pts = cache.get(key);
      if (!pts) {
        pts = SHAPES[el.dataset.swarm](N, r.width, r.height).sort((p, q) => p.x - q.x);
        cache.set(key, pts);
      }
      return { pts, r };
    };

    const pick = () => {
      let best = null;
      let bestD = Infinity;
      document.querySelectorAll("[data-swarm]").forEach((el) => {
        const r = el.getBoundingClientRect();
        if (r.width < 10 || r.bottom < H * 0.1 || r.top > H * 0.9) return;
        const d = Math.abs(r.top + r.height / 2 - H * 0.45);
        if (d < bestD) {
          bestD = d;
          best = el;
        }
      });
      return best;
    };

    const retarget = (el, now, instant = false) => {
      const sy = window.scrollY;
      // every particle leaves from exactly where it is, in page coordinates,
      // and is handed a point in the same left to right order
      const order = [...parts].sort((p, q) => p.x - q.x);
      order.forEach((p, k) => {
        p.fx = p.x;
        p.fy = p.y + sy;
        p.fa = p.a;
        p.facc = p.acc;
        p.k = k;
        p.start = instant || still ? -Infinity : now + (k / N) * 280 + Math.random() * 90;
      });
      fromTone = tone;
      tone = TONES[el.dataset.tone] || TONES.light;
      changedAt = now;
      active = el;
    };

    const draw = (now) => {
      const sy = window.scrollY;
      ctx.setTransform(dpr, 0, 0, dpr, 0, 0);
      ctx.clearRect(0, 0, W, H);
      if (!active) return false;
      const { pts, r } = shapeOf(active);
      const toneT = clamp((now - changedAt) / DUR);
      let moving = false;
      for (const p of parts) {
        const pt = pts[p.k % pts.length];
        const e = still ? 1 : easeInOut(clamp((now - p.start) / DUR));
        if (e < 1) moving = true;
        const fromX = p.fx;
        const fromY = p.fy - sy;
        p.x = mix(fromX, r.left + pt.x, e);
        p.y = mix(fromY, r.top + pt.y, e);
        p.a = mix(p.fa, 1, e);
        p.acc = e > 0.5 ? pt.a : p.facc;
        if (p.y < -10 || p.y > H + 10 || p.a < 0.02) continue;
        const ca = p.acc ? tone.accent : fromTone === tone ? tone.base : null;
        let c = ca;
        if (!c) {
          const b0 = fromTone.base;
          const b1 = tone.base;
          c = [mix(b0[0], b1[0], toneT), mix(b0[1], b1[1], toneT), mix(b0[2], b1[2], toneT), mix(b0[3], b1[3], toneT)];
        }
        ctx.fillStyle = `rgba(${c[0] | 0},${c[1] | 0},${c[2] | 0},${(c[3] * p.a).toFixed(3)})`;
        ctx.beginPath();
        ctx.arc(p.x, p.y, p.acc ? 1.8 : 1.4, 0, Math.PI * 2);
        ctx.fill();
      }
      return moving;
    };

    let moving = false;
    const frame = (now) => {
      raf = 0;
      if (!readyRef.current) {
        raf = requestAnimationFrame(frame);
        return;
      }
      const next = pick();
      const changed = !!next && next !== active;
      if (changed) retarget(next, now);
      const sy = window.scrollY;
      if (changed || moving || sy !== lastY) {
        moving = draw(now);
        lastY = sy;
      }
      // only keep animating while something is in flight; scroll wakes it
      if (moving) raf = requestAnimationFrame(frame);
    };
    const wake = () => {
      if (!raf) raf = requestAnimationFrame(frame);
    };

    size();
    raf = requestAnimationFrame(frame);
    const onResize = () => {
      size();
      lastY = -1;
      if (active) {
        const el = active;
        active = null;
        retarget(el, performance.now(), true);
      }
      wake();
    };
    window.addEventListener("resize", onResize);
    window.addEventListener("scroll", wake, { passive: true });
    const poll = setInterval(wake, 400);
    return () => {
      cancelAnimationFrame(raf);
      clearInterval(poll);
      window.removeEventListener("resize", onResize);
      window.removeEventListener("scroll", wake);
    };
  }, []);

  return <canvas ref={ref} className="swarm" aria-hidden="true" />;
}

export function SwarmSlot({ shape, tone = "light", className = "" }) {
  return <div className={`swarm-slot ${className}`} data-swarm={shape} data-tone={tone} aria-hidden="true" />;
}

/*
 * The loading moment. Particles glide in from the edges, settle into the
 * mark, hold for a breath, then glide into the header logo while the page
 * shows through. Eased, never sprung, so nothing overshoots.
 */
export function Intro({ onDone }) {
  const ref = useRef(null);
  const [fading, setFading] = useState(false);
  const doneRef = useRef(false);

  useEffect(() => {
    const finish = () => {
      if (doneRef.current) return;
      doneRef.current = true;
      onDone();
    };
    if (reduced()) {
      finish();
      return;
    }
    const canvas = ref.current;
    const ctx = canvas.getContext("2d");
    const W = window.innerWidth;
    const H = window.innerHeight;
    const dpr = Math.min(2, window.devicePixelRatio || 1);
    canvas.width = W * dpr;
    canvas.height = H * dpr;
    canvas.style.width = `${W}px`;
    canvas.style.height = `${H}px`;
    const N = W < 720 ? 220 : 340;
    const S = Math.min(W, H) * (W < 720 ? 0.32 : 0.2);
    const big = SHAPES.mark(N, S, S).map((p) => ({ x: (W - S) / 2 + p.x, y: (H - S) / 2 + p.y }));
    const logo = document.querySelector(".hdr .logo svg");
    const lr = logo ? logo.getBoundingClientRect() : { left: 100, top: 21, width: 22, height: 22 };
    const small = SHAPES.mark(N, lr.width, lr.height).map((p) => ({ x: lr.left + p.x, y: lr.top + p.y }));
    const parts = big.map((b, i) => {
      const ang = Math.random() * Math.PI * 2;
      const rad = Math.hypot(W, H) * rnd(0.32, 0.6);
      return { sx: W / 2 + Math.cos(ang) * rad, sy: H / 2 + Math.sin(ang) * rad, b, s: small[i], d: rnd(0, 260), d2: rnd(0, 160) };
    });
    const IN = 820;
    const HOLD = 1240;
    const OUT = 560;
    let raf = 0;
    const start = performance.now();
    const frame = (now) => {
      const t = now - start;
      ctx.setTransform(dpr, 0, 0, dpr, 0, 0);
      ctx.clearRect(0, 0, W, H);
      if (t > HOLD) setFading(true);
      for (const p of parts) {
        let x;
        let y;
        let a = 1;
        let r = 1.7;
        if (t < HOLD) {
          const e = easeOut(clamp((t - p.d) / IN));
          x = mix(p.sx, p.b.x, e);
          y = mix(p.sy, p.b.y, e);
          a = e;
        } else {
          const e = easeInOut(clamp((t - HOLD - p.d2) / OUT));
          x = mix(p.b.x, p.s.x, e);
          y = mix(p.b.y, p.s.y, e);
          r = mix(1.7, 0.9, e);
          a = 1 - clamp((t - HOLD - OUT * 0.7 - p.d2) / 260);
        }
        if (a <= 0) continue;
        ctx.fillStyle = `rgba(51,191,0,${a.toFixed(3)})`;
        ctx.beginPath();
        ctx.arc(x, y, r, 0, Math.PI * 2);
        ctx.fill();
      }
      if (t < HOLD + OUT + 420) raf = requestAnimationFrame(frame);
      else finish();
    };
    raf = requestAnimationFrame(frame);
    const skip = () => finish();
    window.addEventListener("pointerdown", skip);
    window.addEventListener("keydown", skip);
    return () => {
      cancelAnimationFrame(raf);
      window.removeEventListener("pointerdown", skip);
      window.removeEventListener("keydown", skip);
    };
  }, []);

  return (
    <div className={`intro${fading ? " out" : ""}`} aria-hidden="true">
      <canvas ref={ref} />
    </div>
  );
}
