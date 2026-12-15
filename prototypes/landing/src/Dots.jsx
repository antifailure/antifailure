import { useEffect, useRef, useState } from "react";

const INK = [15, 15, 16];
const NEON = [51, 191, 0];
const RED = [210, 73, 63];
const CYCLE = 8000;

const reducedMotion = () => typeof window !== "undefined" && window.matchMedia("(prefers-reduced-motion: reduce)").matches;
const clamp = (v, a = 0, b = 1) => Math.max(a, Math.min(b, v));
const ease = (t) => 1 - Math.pow(1 - clamp(t), 3);
const span = (t, a, b) => clamp((t - a) / (b - a));

function cubic(p0, p1, p2, p3, t) {
  const u = 1 - t;
  return [
    u * u * u * p0[0] + 3 * u * u * t * p1[0] + 3 * u * t * t * p2[0] + t * t * t * p3[0],
    u * u * u * p0[1] + 3 * u * u * t * p1[1] + 3 * u * t * t * p2[1] + t * t * t * p3[1],
  ];
}

/*
 * The hero field. A grid of quiet dots holds the story the product tells:
 * a masked golden on the left, one line out of it, three twins branched off
 * that line, a failure caught on one twin, and every twin dissolved after.
 * It plays once after the intro and rests on the caught failure.
 */
export function TwinField({ className }) {
  const wrapRef = useRef(null);
  const canvasRef = useRef(null);

  useEffect(() => {
    const wrap = wrapRef.current;
    const canvas = canvasRef.current;
    const ctx = canvas.getContext("2d");
    let W = 0;
    let H = 0;
    let dpr = 1;
    let dots = [];
    let labels = [];
    let raf = 0;
    let visible = true;
    let start = performance.now();
    const still = reducedMotion();

    const build = () => {
      const r = wrap.getBoundingClientRect();
      W = r.width;
      H = r.height;
      dpr = Math.min(2, window.devicePixelRatio || 1);
      canvas.width = Math.round(W * dpr);
      canvas.height = Math.round(H * dpr);
      canvas.style.width = `${W}px`;
      canvas.style.height = `${H}px`;

      const step = W < 560 ? 12 : 15;
      const cx = H / 2;
      const gold = { x: W * 0.1, y: cx, w: step * 6, h: step * 8 };
      const trunkA = [gold.x + gold.w + step, cx];
      const fork = [W * 0.46, cx];
      const spread = Math.min(H * 0.3, 150);
      const twinX = W < 560 ? W * 0.74 : W * 0.7;
      const ends = [
        [twinX, cx - spread],
        [twinX, cx],
        [twinX, cx + spread],
      ];

      // Sample the trunk and the three branches into one ordered path.
      const samples = [];
      const trunkLen = fork[0] - trunkA[0];
      for (let i = 0; i <= 60; i++) {
        const t = i / 60;
        samples.push({ x: trunkA[0] + t * trunkLen, y: cx, along: t * 0.42, b: -1 });
      }
      ends.forEach((e, b) => {
        const p1 = [fork[0] + (e[0] - fork[0]) * 0.45, fork[1]];
        const p2 = [fork[0] + (e[0] - fork[0]) * 0.55, e[1]];
        for (let i = 1; i <= 80; i++) {
          const t = i / 80;
          const [x, y] = cubic(fork, p1, p2, [e[0] - step, e[1]], t);
          samples.push({ x, y, along: 0.42 + t * 0.58, b });
        }
      });

      const twinW = step * 6;
      const twinH = step * 4;
      const twins = ends.map((e) => ({ x: e[0], y: e[1] - twinH / 2, w: twinW, h: twinH }));

      dots = [];
      const cols = Math.ceil(W / step) + 1;
      const rows = Math.ceil(H / step) + 1;
      const ox = (W - (cols - 1) * step) / 2;
      const oy = (H - (rows - 1) * step) / 2;
      for (let j = 0; j < rows; j++) {
        for (let i = 0; i < cols; i++) {
          const x = ox + i * step;
          const y = oy + j * step;
          const d = { x, y, seed: Math.random(), path: null, twin: -1, gold: false, fail: false };
          if (x >= gold.x && x <= gold.x + gold.w && y >= gold.y - gold.h / 2 && y <= gold.y + gold.h / 2) d.gold = true;
          twins.forEach((tw, k) => {
            if (x >= tw.x && x <= tw.x + tw.w && y >= tw.y && y <= tw.y + tw.h) {
              d.twin = k;
              d.tx = (x - tw.x) / tw.w;
              // the failure: a cluster in the middle twin's lower right
              if (k === 1 && d.tx > 0.45 && y > tw.y + tw.h * 0.35) d.fail = true;
            }
          });
          if (!d.gold && d.twin < 0) {
            let best = Infinity;
            let bestS = null;
            for (const s of samples) {
              const dd = (s.x - x) ** 2 + (s.y - y) ** 2;
              if (dd < best) {
                best = dd;
                bestS = s;
              }
            }
            if (Math.sqrt(best) < step * 0.55) d.path = bestS;
          }
          dots.push(d);
        }
      }

      labels = [
        { x: gold.x, y: gold.y + gold.h / 2 + step * 1.6, text: "production, masked", tone: "ink", show: [0.05, 1] },
        { x: twins[0].x + twinW + step, y: twins[0].y + twinH / 2 + 4, text: "pr-481", tone: "dim", show: [0.42, 0.8] },
        { x: twins[1].x + twinW + step, y: twins[1].y + twinH / 2 + 4, text: "pr-482", tone: "dim", show: [0.42, 0.8] },
        { x: twins[2].x + twinW + step, y: twins[2].y + twinH / 2 + 4, text: "pr-483", tone: "dim", show: [0.42, 0.8] },
        { x: twins[1].x, y: twins[1].y + twinH + step * 1.5, text: "lock held 9.5 s, caught", tone: "red", show: [0.54, 0.8] },
      ];
      if (W < 560) labels = labels.filter((l) => l.tone !== "dim");
    };

    const draw = (now) => {
      // the story plays once, after the intro, and rests on its last frame
      if (!document.body.classList.contains("ready")) start = now;
      const t = still ? 0.62 : Math.min(0.62, (now - start) / CYCLE);
      done = t >= 0.62;
      ctx.setTransform(dpr, 0, 0, dpr, 0, 0);
      ctx.clearRect(0, 0, W, H);

      const goldIn = ease(span(t, 0.0, 0.1));
      const head = span(t, 0.1, 0.38);
      const twinFill = span(t, 0.36, 0.48);
      const failIn = ease(span(t, 0.52, 0.56));
      const dissolve = span(t, 0.8, 0.92);
      const trailOut = span(t, 0.82, 0.95);

      for (const d of dots) {
        let a = 0.11;
        let r = 1.05;
        let c = INK;

        if (d.gold) {
          a = 0.11 + 0.75 * goldIn;
          r = 1.05 + 0.5 * goldIn;
        } else if (d.path) {
          const lit = head >= d.path.along ? 1 : 0;
          if (lit) {
            const age = (head - d.path.along) * 3.2;
            const fresh = clamp(1 - age);
            c = fresh > 0.05 ? NEON : INK;
            a = (0.35 + 0.55 * fresh) * (1 - trailOut) + 0.11 * trailOut;
            r = 1.1 + 0.9 * fresh;
          }
        } else if (d.twin >= 0) {
          const on = twinFill > d.tx * 0.9 ? ease(clamp((twinFill - d.tx * 0.9) * 6)) : 0;
          const gone = dissolve > d.seed ? 1 : 0;
          const v = on * (1 - gone);
          a = 0.11 + 0.6 * v;
          r = 1.05 + 0.45 * v;
          c = INK;
          if (d.fail && v > 0) {
            c = failIn > 0 ? RED : INK;
            a = 0.11 + 0.75 * v;
            r = 1.05 + 0.75 * v * failIn;
          }
        }


        ctx.fillStyle = `rgba(${c[0]},${c[1]},${c[2]},${a.toFixed(3)})`;
        ctx.beginPath();
        ctx.arc(d.x, d.y, r, 0, Math.PI * 2);
        ctx.fill();
      }

      ctx.font = `500 12px "Geist Mono Variable", ui-monospace, monospace`;
      for (const l of labels) {
        const inA = ease(span(t, l.show[0], l.show[0] + 0.04));
        const outA = l.show[1] < 1 ? span(t, l.show[1], l.show[1] + 0.05) : 0;
        const a = still ? (t >= l.show[0] && t <= l.show[1] ? 1 : 0) : inA * (1 - outA);
        if (a <= 0) continue;
        const col = l.tone === "red" ? RED : l.tone === "dim" ? [102, 106, 115] : INK;
        ctx.fillStyle = `rgba(${col[0]},${col[1]},${col[2]},${a})`;
        const tw = ctx.measureText(l.text).width;
        ctx.fillText(l.text, Math.max(2, Math.min(l.x, W - tw - 4)), l.y);
      }
    };

    let done = false;
    const loop = (now) => {
      if (visible) draw(now);
      if (!still && !done) raf = requestAnimationFrame(loop);
    };

    build();
    if (still) draw(performance.now());
    else raf = requestAnimationFrame(loop);

    const ro = new ResizeObserver(() => {
      build();
      if (still || done) draw(performance.now());
    });
    ro.observe(wrap);
    const io = new IntersectionObserver(([e]) => {
      visible = e.isIntersecting;
    });
    io.observe(wrap);

    return () => {
      cancelAnimationFrame(raf);
      ro.disconnect();
      io.disconnect();
    };
  }, []);

  return (
    <div ref={wrapRef} className={className} aria-hidden="true">
      <canvas ref={canvasRef} />
    </div>
  );
}

/* Fires once when the element first scrolls into view. */
export function useInView(options = { threshold: 0.3 }) {
  const ref = useRef(null);
  const [inView, setInView] = useState(false);
  useEffect(() => {
    if (!ref.current) return;
    if (reducedMotion()) {
      setInView(true);
      return;
    }
    const io = new IntersectionObserver(([e]) => {
      if (e.isIntersecting) {
        setInView(true);
        io.disconnect();
      }
    }, options);
    io.observe(ref.current);
    return () => io.disconnect();
  }, []);
  return [ref, inView];
}

/*
 * pg_locks as a dot matrix. One column per half second of the statement, one
 * dot per waiting session (scaled), the bottom row red while the
 * AccessExclusiveLock is held. Columns arrive left to right, once.
 */
export function LockMatrix({ samples }) {
  const [ref, inView] = useInView({ threshold: 0.35 });
  const COLS = 64;
  const ROWS = 11;
  const per = Math.floor(samples.length / COLS);
  const cols = Array.from({ length: COLS }, (_, i) => {
    const s = samples.slice(i * per, i * per + per);
    const held = s.some((x) => x.held);
    const waiting = Math.max(...s.map((x) => x.waiting));
    return { held, n: Math.round((waiting / 46) * (ROWS - 1)) };
  });
  const gx = 10;
  const gy = 9.5;
  const W = COLS * gx;
  const H = ROWS * gy + 18;
  const heldStart = cols.findIndex((c) => c.held);
  const heldEnd = cols.length - 1 - [...cols].reverse().findIndex((c) => c.held);
  return (
    <svg ref={ref} viewBox={`0 0 ${W} ${H}`} preserveAspectRatio="none" role="img" aria-label="Sessions waiting on the orders table while the lock was held. The lock is held from 21.5 to 31 seconds and up to 46 sessions queue behind it.">
      {cols.map((c, i) =>
        Array.from({ length: ROWS }, (_, j) => {
          const row = ROWS - 1 - j;
          let fill = "rgba(15,15,16,0.1)";
          if (j === 0 && c.held) fill = "#d2493f";
          else if (j > 0 && j <= c.n) fill = "#c99a2e";
          const on = fill !== "rgba(15,15,16,0.1)";
          return (
            <circle
              key={`${i}-${j}`}
              cx={i * gx + gx / 2}
              cy={row * gy + gy / 2}
              r={on ? 3 : 1.6}
              fill={fill}
              style={{
                opacity: inView || !on ? 1 : 0,
                transform: inView || !on ? "none" : "translateY(4px)",
                transformBox: "fill-box",
                transition: `opacity 380ms ease ${i * 22}ms, transform 380ms ease ${i * 22}ms`,
              }}
            />
          );
        })
      )}
      <line x1={heldStart * gx} x2={(heldEnd + 1) * gx} y1={ROWS * gy + 4} y2={ROWS * gy + 4} stroke="#d2493f" strokeWidth="1.5" />
      <text x={heldStart * gx} y={H - 1}>
        21.5 s
      </text>
      <text x={(heldEnd + 1) * gx} y={H - 1} textAnchor="end">
        31.0 s
      </text>
      <text x={0} y={H - 1}>
        0 s
      </text>
    </svg>
  );
}

/*
 * Packets through the sidecar, drawn in dots. Each mode routes the same
 * request differently: refused at the sidecar, out to the internet, or
 * answered inside the twin. It plays a few packets when the mode changes and
 * then rests on the outcome.
 */
const ROUTES = {
  block: { to: "stop", color: "#f2877c" },
  allow: { to: "remote", color: "#e8c46f" },
  sandbox: { to: "remote", color: "#84d98f" },
  capture: { to: "local", color: "#93bdea" },
  mock: { to: "local", color: "#84d98f" },
  emulate: { to: "local", color: "#84d98f" },
  synth: { to: "local", color: "#84d98f" },
};
const LOCAL = { capture: "captured inbox", mock: "fixture pack", emulate: "emulator", synth: "model" };

export function PacketFlow({ mode, host }) {
  const r = ROUTES[mode];
  const still = reducedMotion();
  const paths = {
    stop: "M44,34 L298,34",
    remote: "M44,34 L556,34",
    local: "M44,34 L298,34 L336,90 L556,90",
  };
  const d = paths[r.to];
  const gridDots = [];
  for (let x = 12; x <= 588; x += 12) for (let y = 10; y <= 110; y += 12) gridDots.push([x, y]);
  const node = (x, y, label, on, anchor = "middle") => (
    <g key={label} opacity={on ? 1 : 0.35}>
      {[-1, 0, 1].map((i) => [-1, 0, 1].map((j) => <circle key={`${i}${j}`} cx={x + i * 6} cy={y + j * 6} r="1.9" fill={on ? "#ececea" : "#6b6b66"} />))}
      <text x={anchor === "end" ? x + 8 : anchor === "start" ? x - 8 : x} y={y + 24} textAnchor={anchor} fontSize="12.5" fill={on ? "#a3a39e" : "#6b6b66"} fontFamily="Geist Mono Variable, monospace">
        {label}
      </text>
    </g>
  );
  return (
    <svg key={mode} viewBox="0 0 600 124" width="100%" style={{ display: "block", marginTop: 14 }} role="img" aria-label={`A request from the app passes the sidecar and is ${r.to === "stop" ? "refused" : r.to === "remote" ? "sent out to " + host : "answered inside the twin by the " + LOCAL[mode]}`}>
      {gridDots.map(([x, y]) => (
        <circle key={`${x}-${y}`} cx={x} cy={y} r="0.8" fill="rgba(255,255,255,0.08)" />
      ))}
      <path d={paths.remote} stroke="rgba(255,255,255,0.12)" strokeWidth="1" strokeDasharray="2 4" fill="none" />
      <path d={paths.local} stroke="rgba(255,255,255,0.12)" strokeWidth="1" strokeDasharray="2 4" fill="none" />
      <path d={d} stroke={r.color} strokeOpacity="0.5" strokeWidth="1.2" strokeDasharray="2 4" fill="none" />
      {node(44, 34, "app", true, "start")}
      {node(298, 34, "sidecar", true)}
      {node(556, 34, host.length > 24 ? host.slice(0, 23) + "…" : host, r.to === "remote", "end")}
      {node(556, 90, LOCAL[mode] || "inside the twin", r.to === "local", "end")}
      {r.to === "stop" && <path d="M290,22 l16,24 M306,22 l-16,24" stroke="#f2877c" strokeWidth="2" strokeLinecap="round" />}
      {still ? (
        <circle cx={r.to === "stop" ? 284 : 548} cy={r.to === "local" ? 90 : 34} r="3.4" fill={r.color} />
      ) : (
        [0, 1, 2].map((k) => (
          <circle key={k} r="3.4" fill={r.color} opacity="0">
            <animateMotion dur="1.3s" begin={`${k * 0.42}s`} fill="freeze" path={d} keyPoints={r.to === "stop" ? "0;0.95" : "0;1"} keyTimes="0;1" calcMode="spline" keySplines="0.4 0 0.2 1" />
            <set attributeName="opacity" to="1" begin={`${k * 0.42}s`} />
            {k < 2 && <set attributeName="opacity" to="0" begin={`${k * 0.42 + 1.3}s`} />}
          </circle>
        ))
      )}
    </svg>
  );
}
