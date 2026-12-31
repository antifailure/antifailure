"use client";

import { type CSSProperties, useEffect, useRef } from "react";
import "./twice.css";

/** From the recorded run on the demo app, which the SQL box shows too (AF.run). The lock is a lower bound. */
const HELD = 9.5;
const LIMIT = 2;

/**
 * One line of SQL, tried twice: it passes on a test database, and on a copy with real amounts of data everybody waits.
 * The bar grows once, by itself, when it is on the screen. Without a script or with less motion it stands there full.
 */
export function Twice() {
  const box = useRef<HTMLDivElement>(null);
  useEffect(() => {
    const el = box.current!;
    if (matchMedia("(prefers-reduced-motion: reduce)").matches) return;
    el.dataset.play = "wait";
    const seen = new IntersectionObserver(
      ([entry]) => {
        if (!entry!.isIntersecting) return;
        seen.disconnect();
        el.dataset.play = "go";
      },
      { threshold: 0.7 },
    );
    seen.observe(el);
    return () => {
      seen.disconnect();
      delete el.dataset.play;
    };
  }, []);
  return (
    <div className="twice" ref={box} style={{ "--limit": `${(LIMIT / HELD) * 100}%` } as CSSProperties}>
      <p className="twice-top">
        <b>One line, tried twice.</b> <code>ALTER TABLE orders ALTER COLUMN total_cents TYPE bigint;</code>
      </p>
      <dl>
        <div>
          <dt>
            With the usual tests <span>5 orders</span>
          </dt>
          <dd className="twice-fine">
            <svg viewBox="0 0 18 18" aria-hidden="true">
              <path d="M4.5 9.4l3 3 6-6.6" />
            </svg>
            Every test passes
          </dd>
        </div>
        <div>
          <dt>
            On a copy <span>6 million orders</span>
          </dt>
          <dd>
            <span className="twice-bar" aria-hidden="true">
              <i />
            </span>
            <span className="twice-words">
              <b>Customers wait at least {HELD} seconds</b>
              <span>Allowed: {LIMIT} seconds</span>
            </span>
          </dd>
        </div>
      </dl>
      <p className="twice-note">A recorded run on our demo app.</p>
    </div>
  );
}
