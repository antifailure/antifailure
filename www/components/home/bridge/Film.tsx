"use client";

import { type ReactNode, useEffect, useRef, useState } from "react";

/** What stands beside the bridge, and from where to where in the scroll it stands there. */
type Beat = { from: number; to: number; title: string; text: string };

/** The story, for somebody who has never written a line of code, and from where to where it stands beside the bridge. */
const BEATS: Beat[] = [
  { from: 0, to: 0.15, title: "Robots are building a bridge.", text: "They are very fast. That is what AI does when it writes the code for your app." },
  { from: 0.17, to: 0.285, title: "It looks finished!", text: "But nobody has walked on it yet." },
  { from: 0.3, to: 0.405, title: "Here come the people.", text: "They are your customers." },
  { from: 0.42, to: 0.505, title: "Uh oh. One bad piece.", text: "It looked just like the others. The people found it first." },
  { from: 0.535, to: 0.63, title: "Let’s try again.", text: "This time Antifailure builds a pretend bridge, just like the real one." },
  { from: 0.64, to: 0.725, title: "Pretend people go first.", text: "The pretend bridge breaks. Nobody real is on it." },
  { from: 0.735, to: 0.865, title: "Found it!", text: "Now we know which piece is bad. The robots put in a good one." },
  { from: 0.89, to: 1.01, title: "Now everyone can cross.", text: "That is Antifailure. It finds the bad piece before your customers do." },
];
const FILM = 40; // seconds the picture itself needs, at a pace of 1

/** How long a scene stays: the time it takes to read it, and a moment to look. */
const reading = ({ title, text }: Beat) => 1.3 + `${title} ${text}`.split(/\s+/).length * 0.27;
/** Where a scene stops and waits, just before the next one would begin. */
const rest = (b: Beat) => Math.min(1, b.to - 0.006);

/**
 * The story as a film. It goes at the visitor's pace: every scene stays as long as its words take to read, somebody who
 * presses Next early gets shorter scenes from then on, and going back or pausing makes them longer. With reduced motion
 * it goes from picture to picture, and only when it is told to.
 */
export default function Film({ actions }: { actions: ReactNode }) {
  const root = useRef<HTMLElement>(null);
  const canvas = useRef<HTMLCanvasElement>(null);
  const [paused, setPaused] = useState(false);
  const held = useRef(false);
  const clock = useRef(0);
  const scene = useRef(0);
  const spent = useRef(0);
  const pace = useRef(1);
  const turned = useRef(0);
  const [beat, setBeat] = useState(0);

  useEffect(() => {
    held.current = paused;
    window.dispatchEvent(new Event("br-wake"));
  }, [paused]);

  useEffect(() => {
    const host = root.current!;
    const c = canvas.current!;
    const still = matchMedia("(prefers-reduced-motion: reduce)").matches;
    const beats = [...host.querySelectorAll<HTMLElement>("[data-beat]")];
    let world: { frame: (p: number, t: number, lean: [number, number]) => number; end: () => void } | null = null;
    let raf = 0;
    let gone = false;
    let time = 0;
    let last = 0;
    let quiet = 0;
    let sharp = Math.min(devicePixelRatio || 1, 2);
    let p = -1;
    const lean: [number, number] = [0, 0];
    const want: [number, number] = [0, 0];
    const slow: number[] = [];

    const size = () => {
      const w = Math.round(c.clientWidth * sharp);
      const h = Math.round(c.clientHeight * sharp);
      if (c.width !== w || c.height !== h) {
        c.width = w;
        c.height = h;
      }
    };
    let shown = -1;
    const words = (at: number) => {
      const now = scene.current;
      if (now !== shown) setBeat((shown = now));
      // the words answer a press at once, and the picture glides after them
      beats.forEach((b, i) => b.toggleAttribute("data-on", i === now));
      host.toggleAttribute("data-day", at > 0.89);
    };
    const tick = (now: number) => {
      raf = 0;
      if (gone || !world) return;
      const gap = now - last;
      const dt = Math.min(0.05, gap / 1000);
      last = now;
      const r = host.getBoundingClientRect();
      const seen = r.bottom > 0 && r.top < innerHeight;
      if (!seen || document.hidden) return;
      if (!held.current) {
        time += dt;
        if (!still) {
          const b = BEATS[scene.current]!;
          const stay = reading(b) * pace.current;
          clock.current = Math.min(rest(b), clock.current + dt / (FILM * pace.current));
          spent.current += dt;
          const over = scene.current === BEATS.length - 1;
          host.style.setProperty("--wait", over ? "0" : Math.min(1, spent.current / Math.max(stay, 0.1)).toFixed(3));
          if (!over && spent.current >= stay && clock.current >= rest(b)) {
            scene.current += 1;
            spent.current = 0;
            turned.current = now;
            clock.current = Math.max(clock.current, BEATS[scene.current]!.from);
          }
        }
      }
      quiet += dt;
      const target = clock.current;
      // the scroll wheel moves in steps; the picture glides after it
      p = p < 0 || held.current ? target : p + (target - p) * (1 - Math.exp(-dt * 9));
      if (Math.abs(target - p) < 0.0002) p = target;
      for (const i of [0, 1] as const) lean[i] += (want[i] - lean[i]) * (1 - Math.exp(-dt * 4));
      size();
      words(p);
      world.frame(p, time, lean);
      if (gap < 500) slow.push(gap);
      if (slow.length === 24) {
        // a slow computer draws fewer points before it draws fewer pictures
        if (slow.sort((a, b) => a - b)[12]! > 26 && sharp > 0.75) sharp = Math.max(0.75, sharp * 0.7);
        slow.length = 0;
      }
      // nothing moves for nobody: it rests once it is built and the visitor has been still for a while
      const settled = p === target && (held.current || still || (scene.current === BEATS.length - 1 && clock.current >= rest(BEATS[scene.current]!) && quiet > 8));
      if (!settled) raf = requestAnimationFrame(tick);
    };
    const wake = () => {
      quiet = 0;
      if (!raf && world) {
        last = performance.now();
        raf = requestAnimationFrame(tick);
      }
    };
    const move = (e: PointerEvent) => {
      if (e.pointerType !== "mouse") return;
      want[0] = (e.clientX / innerWidth - 0.5) * 2;
      want[1] = (e.clientY / innerHeight - 0.5) * 2;
      wake();
    };

    void import("./world").then(({ bridge }) => {
      if (gone) return;
      try {
        world = bridge(c);
      } catch {
        world = null;
      }
      if (!world) return host.setAttribute("data-flat", "");
      if (still) time = 99;
      host.setAttribute("data-live", "");
      words(clock.current);
      wake();
    });
    addEventListener("br-wake", wake);
    addEventListener("resize", wake);
    addEventListener("pointermove", move, { passive: true });
    document.addEventListener("visibilitychange", wake);
    return () => {
      gone = true;
      cancelAnimationFrame(raf);
      removeEventListener("br-wake", wake);
      removeEventListener("resize", wake);
      removeEventListener("pointermove", move);
      document.removeEventListener("visibilitychange", wake);
      world?.end();
    };
  }, []);

  const go = (to: number) => {
    if (to < 0 || to >= BEATS.length) return;
    // the scene ended by itself just before the press landed: that was the scene the visitor asked for
    if (to > scene.current && performance.now() - turned.current < 450) {
      turned.current = 0;
      return;
    }
    const b = BEATS[to]!;
    if (to > scene.current) {
      // pressed before the scene was over: this visitor is quicker than we thought
      const full = Math.max(reading(BEATS[scene.current]!), (rest(BEATS[scene.current]!) - BEATS[scene.current]!.from) * FILM) * pace.current;
      pace.current = Math.max(0.4, pace.current * (0.45 + 0.55 * Math.min(1, spent.current / full)));
    } else pace.current = Math.min(1.8, Math.max(1, pace.current) * 1.2);
    scene.current = to;
    spent.current = 0;
    const still = matchMedia("(prefers-reduced-motion: reduce)").matches;
    clock.current = still ? b.from + (rest(b) - b.from) * 0.6 : b.from;
    setPaused(false);
    window.dispatchEvent(new Event("br-wake"));
  };
  const hold = () => {
    if (!paused) pace.current = Math.min(1.8, pace.current * 1.1);
    setPaused(!paused);
  };
  const keys = useRef({ go, hold });
  keys.current = { go, hold };
  useEffect(() => {
    const press = (e: KeyboardEvent) => {
      if (e.key === "ArrowRight") keys.current.go(scene.current + 1);
      else if (e.key === "ArrowLeft") keys.current.go(scene.current - 1);
      else if (e.key === " " && !(e.target instanceof HTMLButtonElement) && !(e.target instanceof HTMLAnchorElement)) keys.current.hold();
      else return;
      e.preventDefault();
    };
    addEventListener("keydown", press);
    return () => removeEventListener("keydown", press);
  }, []);

  return (
    <section className="br-run" ref={root}>
      <div className="br-stage">
        <canvas ref={canvas} aria-hidden="true" />
        <i className="br-shade" aria-hidden="true" />
        {BEATS.map(({ title, text }, i) => {
          return (
            <div className="br-beat" data-beat data-on={i === 0 ? "" : undefined} key={title}>
              <h2>{title}</h2>
              <p>{text}</p>
              {i === BEATS.length - 1 && actions}
            </div>
          );
        })}
          <div className="br-keys">
            <button type="button" disabled={beat <= 0} onClick={() => go(beat - 1)}>
              Back
            </button>
            {beat < BEATS.length - 1 ? (
              <>
                <button type="button" className="br-next" onClick={() => go(beat + 1)}>
                  Next
                </button>
                <button type="button" aria-pressed={paused} onClick={hold}>
                  {paused ? "Play" : "Pause"}
                </button>
              </>
            ) : (
              <button type="button" onClick={() => go(0)}>
                Play again
              </button>
            )}
          </div>
      </div>
    </section>
  );
}
