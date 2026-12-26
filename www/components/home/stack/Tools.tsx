"use client";

import { type CSSProperties, useEffect, useRef, useState } from "react";
import "./tools.css";

const TOOLS: [string, string][] = [
  ["Cypress", "cypress.svg"],
  ["Greptile", "greptile.webp"],
  ["Momentic", "momentic.webp"],
  ["Snyk", "snyk.svg"],
  ["Playwright", "playwright.webp"],
  ["CodeRabbit", "coderabbit.svg"],
  ["Signadot", "signadot.webp"],
  ["Selenium", "selenium.svg"],
  ["QA Wolf", "qawolf.webp"],
  ["k6", "k6.svg"],
  ["Autosana", "autosana.webp"],
  ["Tonic", "tonic.webp"],
  ["mabl", "mabl.webp"],
  ["LocalStack", "localstack.webp"],
  ["Puppeteer", "puppeteer.svg"],
  ["Meticulous", "meticulous.webp"],
  ["GitGuardian", "gitguardian.webp"],
  ["Testcontainers", "testcontainers.webp"],
];

/** A tool's own mark, in the page's ink. The file is black, so the color comes from a mask. */
export function Mark({ file }: { file: string }) {
  const url = `url(/home/tools/${file})`;
  return <i className="tl-mark" style={{ maskImage: url, WebkitMaskImage: url }} aria-hidden="true" />;
}

/**
 * The tools make way for one name at the visitor's own speed: scrolling moves it, forwards and backwards. Somebody who
 * stops to read keeps the list for as long as it takes to read, less if they came down the page quickly.
 */
export function Tools() {
  const wall = useRef<HTMLDivElement>(null);
  const chosen = useRef<number | null>(null);
  const wake = useRef(() => {});
  const [one, setOne] = useState(false);
  useEffect(() => {
    const el = wall.current!;
    const still = matchMedia("(prefers-reduced-motion: reduce)").matches;
    let raf = 0;
    let last = 0;
    let w = 0;
    let waited = 0;
    let coming = 0; // seconds between seeing the first edge of it and seeing all of it
    let done = false;
    const tick = (now: number) => {
      raf = 0;
      const dt = Math.min(0.05, (now - last) / 1000);
      last = now;
      const box = el.getBoundingClientRect();
      const high = innerHeight;
      if (box.top > high || box.bottom < 0) return;
      const whole = box.top >= 0 && box.bottom <= high + 40;
      if (!whole && waited === 0) coming += dt;
      const read = 5 * Math.min(1.4, Math.max(0.8, coming / 1.6));
      if (whole && !document.hidden) waited += dt;
      if (waited > read) done = true;
      const middle = (box.top + box.bottom) / 2 / high;
      const scrolled = Math.min(1, Math.max(0, (0.6 - middle) / 0.3));
      const to = chosen.current ?? (done ? 1 : scrolled);
      w = still ? Math.round(to) : w + (to - w) * (1 - Math.exp(-dt * (chosen.current === null ? 4.5 : 8)));
      if (Math.abs(to - w) < 0.002) w = to;
      el.style.setProperty("--w", w.toFixed(3));
      setOne(w > 0.5);
      if (w !== to || (whole && !done && chosen.current === null)) raf = requestAnimationFrame(tick);
    };
    const go = () => {
      if (raf) return;
      last = performance.now();
      raf = requestAnimationFrame(tick);
    };
    wake.current = go;
    go();
    let from = scrollY;
    const scroll = () => {
      // the clock runs only while the visitor stands still, and scrolling back up brings the tools back
      waited = Math.min(waited, 0.01);
      if (scrollY > from) from = scrollY;
      else if (from - scrollY > 60) {
        done = false;
        chosen.current = null;
        from = scrollY;
      }
      go();
    };
    addEventListener("scroll", scroll, { passive: true });
    addEventListener("resize", go);
    return () => {
      cancelAnimationFrame(raf);
      removeEventListener("scroll", scroll);
      removeEventListener("resize", go);
    };
  }, []);
  const show = (to: number) => {
    chosen.current = to;
    wake.current();
  };
  return (
    <div className="tl-wall" ref={wall}>
      <div className="tl-switch" role="group" aria-label="Compare">
        <button type="button" aria-pressed={!one} onClick={() => show(0)}>
          Your tools today
        </button>
        <button type="button" aria-pressed={one} onClick={() => show(1)}>
          With Antifailure
        </button>
        <p>{one ? "Nothing else to connect." : "Each one to set up, pay for or host."}</p>
      </div>
      <div className="tl-wall-in">
        <ul>
          {TOOLS.map(([name, file], i) => (
            <li key={name} style={{ "--i": (i * 7) % TOOLS.length } as CSSProperties}>
              <Mark file={file} />
              {name}
            </li>
          ))}
        </ul>
        <div className="tl-one" aria-hidden={!one}>
          <p className="tl-logo">
            <svg viewBox="0 0 18 18" aria-hidden="true">
              <path d="M1.8 6.4V1.8H6.4M11.6 1.8H16.2V6.4M16.2 11.6V16.2H11.6M6.4 16.2H1.8V11.6" />
            </svg>
            Antifailure
          </p>
          <span>One setup. One bill. One answer.</span>
        </div>
      </div>
    </div>
  );
}
