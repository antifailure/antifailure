'use client';

import { useEffect, useRef, useState } from 'react';

export const reducedMotion = () =>
  typeof window !== 'undefined' && window.matchMedia('(prefers-reduced-motion: reduce)').matches;

export const clamp = (v, a = 0, b = 1) => Math.min(b, Math.max(a, v));
export const ease = (v) => {
  const x = clamp(v);
  return x < 0.5 ? 4 * x * x * x : 1 - (-2 * x + 2) ** 3 / 2;
};
// progress of a window [start, start + length] on the clock, eased
export const span = (t, start, length) => ease((t - start) / length);

// Palette as CSS variables so the saved dark design recolors everything.
export const C = {
  ink: 'var(--af-ink)',
  paper: 'var(--af-paper)',
  off: 'var(--af-off)',
  line: 'var(--af-line)',
  strong: 'var(--af-line-strong)',
  mint: 'var(--af-mint)',
  green: 'var(--af-green)',
  deep: 'var(--af-deep)',
  mute: '#5b5f68',
  red: '#d4442f',
  redSoft: 'rgba(212, 68, 47, 0.12)',
};
export const MONO = 'var(--font-geist-mono), ui-monospace, monospace';
export const SANS = 'var(--font-inter), system-ui, sans-serif';

/*
 * A clock in seconds that runs while `active`, stops at `duration` and reports
 * it. It never loops: a scene plays once and rests. Inactive, it rests on
 * `restAt` (the finished frame by default) so a still card still explains
 * itself.
 */
export const useClock = ({ active, duration, onEnd, restAt = duration }) => {
  const [t, setT] = useState(restAt);
  const endRef = useRef(onEnd);
  endRef.current = onEnd;

  useEffect(() => {
    if (!active) {
      setT(restAt);
      return undefined;
    }
    if (reducedMotion()) {
      setT(duration);
      const id = setTimeout(() => endRef.current?.(), 2500);
      return () => clearTimeout(id);
    }
    let raf = 0;
    const start = performance.now();
    let ended = false;
    const tick = (now) => {
      const s = (now - start) / 1000;
      if (s >= duration) {
        if (!ended) {
          ended = true;
          endRef.current?.();
        }
        setT(duration);
        return;
      }
      setT(s);
      raf = requestAnimationFrame(tick);
    };
    setT(0);
    raf = requestAnimationFrame(tick);
    return () => cancelAnimationFrame(raf);
  }, [active, duration, restAt]);

  return t;
};
