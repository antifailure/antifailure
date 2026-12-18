'use client';

import { useEffect, useRef, useState } from 'react';

import { reducedMotion } from '@/components/home/af-anim/clock';

/*
 * Behind the closing call to action: the journal of twins being built,
 * exercised and torn down, scrolling slowly, with one status chip that follows
 * a twin from ready to destroyed. Drawn on a canvas, paused off screen.
 *
 * It tells that story once. The journal scrolls while the chip walks from
 * "Twin ready" to "Twin destroyed", then eases to a stop and stays there. It
 * used to scroll and cycle the chip for as long as the section was on screen.
 */

const ROW = 26;
const COLS = [0, 92, 230, 400, 560, 700, 860];
const RESOURCES = ['postgres', 'api', 'worker', 'network', 'redis', 'queue', 'storage'];
const ACTIONS = [
  ['created', 0],
  ['masked', 1],
  ['branched', 0],
  ['exercised', 0],
  ['verdict pass', 1],
  ['destroyed', 0],
  ['journaled', 0],
];
const STATUS = ['Twin ready', 'Masking verified', 'Verdict: pass', 'Twin destroyed, nothing left'];
const STEP_MS = 2600;
// The chip's last step, plus a beat for the journal to slow down under it.
const PLAY_MS = (STATUS.length - 1) * STEP_MS + 1200;
const SETTLE_MS = 1200;

const seeded = (n) => {
  const x = Math.sin(n * 12.9898) * 43758.5453;
  return x - Math.floor(x);
};

const rowText = (i) => {
  const pr = 1400 + Math.floor(i / 7);
  const [action, hot] = ACTIONS[i % ACTIONS.length];
  const res = RESOURCES[Math.floor(seeded(i) * RESOURCES.length)];
  const secs = (i * 7) % 60;
  const mins = Math.floor(i / 9) % 60;
  return {
    hot: hot === 1 && seeded(i + 3) > 0.35,
    cells: [
      String(20000 + i * 3),
      `pr-${pr}`,
      res,
      action,
      `${(seeded(i + 1) * 900 + 40).toFixed(0)} ms`,
      `af-${(seeded(i + 2) * 0xffffff).toString(16).slice(0, 6)}`,
      `2026-12-16 14:${String(mins).padStart(2, '0')}:${String(secs).padStart(2, '0')}`,
    ],
  };
};

const CtaScene = () => {
  const wrapRef = useRef(null);
  const canvasRef = useRef(null);
  const [status, setStatus] = useState(0);

  useEffect(() => {
    const wrap = wrapRef.current;
    const canvas = canvasRef.current;
    const ctx = canvas.getContext('2d');
    const still = reducedMotion();
    if (still) setStatus(STATUS.length - 1);
    const ink = getComputedStyle(wrap).getPropertyValue('--af-ink').trim() || '#0c0d0d';
    const mint = getComputedStyle(wrap).getPropertyValue('--af-mint').trim() || '#e4f1eb';
    const deep = getComputedStyle(wrap).getPropertyValue('--af-deep').trim() || '#285d49';
    let raf = 0;
    let visible = false;
    let offset = 0;
    let last = 0;
    let played = 0;
    let w = 0;
    let h = 0;

    const resize = () => {
      const dpr = Math.min(window.devicePixelRatio || 1, 2);
      w = wrap.clientWidth;
      h = wrap.clientHeight;
      canvas.width = w * dpr;
      canvas.height = h * dpr;
      ctx.setTransform(dpr, 0, 0, dpr, 0, 0);
    };

    const draw = () => {
      ctx.clearRect(0, 0, w, h);
      ctx.font = '13px var(--font-geist-mono), ui-monospace, monospace';
      ctx.textBaseline = 'middle';
      const first = Math.floor(offset / ROW);
      const shift = offset % ROW;
      const repeat = Math.ceil(w / 1000) + 1;
      for (let r = 0; r <= Math.ceil(h / ROW) + 1; r += 1) {
        const y = r * ROW - shift;
        const row = rowText(first + r);
        // rows fade in from the bottom and out under the headline
        const fade =
          Math.min(1, Math.max(0, (y - h * 0.18) / (h * 0.3))) *
          Math.min(1, Math.max(0, (h * 0.9 - y) / (h * 0.25)));
        if (row.hot) {
          ctx.fillStyle = mint;
          ctx.globalAlpha = 0.9 * fade;
          ctx.fillRect(0, y + 2, w, ROW - 4);
        }
        for (let k = 0; k < repeat; k += 1) {
          row.cells.forEach((cell, c) => {
            ctx.fillStyle = row.hot && c === 3 ? deep : ink;
            ctx.globalAlpha = (row.hot ? 0.55 : 0.16) * fade;
            ctx.fillText(cell, 24 + k * 1040 + COLS[c], y + ROW / 2);
          });
        }
      }
      ctx.globalAlpha = 1;
    };

    const tick = (now) => {
      const dt = last ? now - last : 0;
      last = now;
      played = Math.min(PLAY_MS, played + dt);
      // Full speed, then an ease to zero over the last SETTLE_MS.
      const speed = Math.min(1, Math.max(0, (PLAY_MS - played) / SETTLE_MS));
      offset += (dt / 1000) * 16 * speed * speed;
      setStatus(Math.min(STATUS.length - 1, Math.floor(played / STEP_MS)));
      draw();
      if (visible && !still && played < PLAY_MS) raf = requestAnimationFrame(tick);
    };

    resize();
    draw();
    const ro = new ResizeObserver(() => {
      resize();
      draw();
    });
    ro.observe(wrap);
    const io = new IntersectionObserver(([entry]) => {
      visible = entry.isIntersecting;
      cancelAnimationFrame(raf);
      last = 0;
      if (visible && !still && played < PLAY_MS) raf = requestAnimationFrame(tick);
    });
    io.observe(wrap);

    return () => {
      cancelAnimationFrame(raf);
      ro.disconnect();
      io.disconnect();
    };
  }, []);

  return (
    <div className="relative size-full overflow-hidden bg-[var(--af-off)]" ref={wrapRef} aria-hidden="true" data-cms-skip>
      <canvas className="absolute inset-0 size-full" ref={canvasRef} />
      <div className="absolute top-[52%] left-[34%] flex h-12 items-center gap-3 border border-[var(--af-line)] bg-[var(--af-paper)] px-4 font-mono text-[15px] text-[var(--af-ink)] md:left-5">
        <span className="grid size-4 place-items-center bg-[var(--af-green)]">
          <svg width="10" height="10" viewBox="0 0 10 10">
            <path d="M2 5.2L4.1 7.2L8 3" stroke="#fff" strokeWidth="1.6" fill="none" />
          </svg>
        </span>
        <span key={status} className="animate-[af-fade_400ms_ease-out]">
          {STATUS[status]}
        </span>
      </div>
    </div>
  );
};

export default CtaScene;
