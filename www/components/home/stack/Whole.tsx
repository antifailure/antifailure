"use client";

import { useEffect, useRef, useState } from "react";
import { Shot, type ShotName } from "./Shot";
import { Mark } from "./Tools";
import "./whole.css";

const PARTS = ["Pages", "Code", "Data", "Traffic"];

/** The kinds of tools a team has: what each does, what it leaves out, and the parts of the app it looks at. */
const TOOLS: { name: string; does: string; by: [string, string][]; checks: string[]; shot: ShotName }[] = [
  {
    name: "Code review",
    does: "Reads your code. Does not use your app.",
    by: [["Greptile", "greptile.webp"], ["CodeRabbit", "coderabbit.svg"]],
    checks: ["Code"],
    shot: "partsCode",
  },
  {
    name: "Browser tests",
    does: "Click the steps you wrote, on made-up data.",
    by: [["Cypress", "cypress.svg"], ["Playwright", "playwright.webp"], ["Selenium", "selenium.svg"]],
    checks: ["Pages"],
    shot: "partsPages",
  },
  {
    name: "Load tests",
    does: "Send traffic. Do not notice what looks broken.",
    by: [["k6", "k6.svg"], ["Gatling", "gatling.svg"], ["Locust", "locust.svg"]],
    checks: ["Traffic"],
    shot: "partsTraffic",
  },
  {
    name: "Preview environments",
    does: "Give you a copy. You bring the checks.",
    by: [["Signadot", "signadot.webp"], ["Vercel", "vercel.svg"]],
    checks: [],
    shot: "partsNone",
  },
  {
    name: "Antifailure",
    does: "Runs all of it together, with realistic data, on every change.",
    by: [],
    checks: PARTS,
    shot: "partsAll",
  },
];
const US = TOOLS.length - 1;

const REST = 1300; // how long each tool stays for somebody who has stopped scrolling

/**
 * The stack on one side, the app on the other: what the chosen tool checks is in color. Scrolling goes through the
 * tools one by one and back again, and ends with the one that checks everything. Somebody who stops gets the rest at
 * reading speed, and a press on a tool holds it until the next scroll. With reduced motion only a press changes it.
 */
export function Whole() {
  const [shown, setAt] = useState(US);
  const figure = useRef<HTMLElement>(null);
  const held = useRef(false);
  useEffect(() => {
    if (matchMedia("(prefers-reduced-motion: reduce)").matches) return;
    const el = figure.current!;
    let now = US;
    let at = US; // where it is between two tools: it follows the scroll with the ease of the tools section below
    let went = 0; // how far standing still has taken it
    let changed = 0;
    let scrolled = performance.now();
    let turn = scrollY; // where the scroll last turned round
    let raf = 0;
    let last = 0;
    const tick = (time: number) => {
      raf = 0;
      const dt = Math.min(0.05, (time - last) / 1000);
      last = time;
      if (held.current) return;
      const box = el.getBoundingClientRect();
      const middle = (box.top + box.bottom) / 2 / innerHeight;
      const byScroll = Math.min(US, Math.max(0, Math.floor(((0.8 - middle) / 0.36) * TOOLS.length)));
      const whole = box.top >= 0 && box.bottom <= innerHeight + 20;
      if (whole && !document.hidden && time - scrolled > REST && time - changed > REST) went = Math.min(US, now + 1);
      const to = Math.max(byScroll, went);
      // out of sight below it starts over; near the top it is already with the last one, however fast somebody came
      if (box.top > innerHeight) at = went = 0;
      else if (middle < 0.3) at = US;
      else at += (to - at) * (1 - Math.exp(-dt * 7));
      if (Math.abs(to - at) < 0.02) at = to;
      const next = Math.round(at);
      if (next !== now) {
        now = next;
        changed = time;
        setAt(next);
      }
      if (box.top <= innerHeight && box.bottom > 0 && (at !== to || (whole && now < US))) raf = requestAnimationFrame(tick);
    };
    const wake = () => {
      if (raf) return;
      last = performance.now();
      raf = requestAnimationFrame(tick);
    };
    const scroll = () => {
      scrolled = performance.now();
      held.current = false;
      if (scrollY > turn) turn = scrollY;
      else if (turn - scrollY > 60) {
        went = 0;
        turn = scrollY;
      }
      wake();
    };
    wake();
    addEventListener("scroll", scroll, { passive: true });
    addEventListener("resize", wake);
    return () => {
      cancelAnimationFrame(raf);
      removeEventListener("scroll", scroll);
      removeEventListener("resize", wake);
    };
  }, []);
  const { name, checks } = TOOLS[shown]!;
  return (
    <div className="wh">
      <div className="wh-list" role="group" aria-label="What each tool checks">
        {TOOLS.map((tool, i) => (
          <button
            key={tool.name}
            type="button"
            className={i === US ? "us" : undefined}
            aria-pressed={i === shown}
            onClick={() => {
              held.current = true;
              setAt(i);
            }}
          >
            <span className="wh-top">
              <b>{tool.name}</b>
              {tool.by.length > 0 && (
                <span className="wh-by" data-done={i < shown || undefined}>
                  {tool.by.map(([company, file]) => (
                    <i key={company}>
                      <Mark file={file} />
                      {company}
                    </i>
                  ))}
                </span>
              )}
            </span>
            <span>{tool.does}</span>
          </button>
        ))}
      </div>
      <figure ref={figure}>
        <figcaption data-cms-skip>
          What <b>{shown === US ? name : name.toLowerCase()}</b> {shown === US ? "checks, all together" : name.endsWith("s") ? "check" : "checks"}
        </figcaption>
        <div className="wh-app">
          {TOOLS.map((tool, i) => (
            <div key={tool.name} data-on={i === shown || undefined}>
              <Shot name={tool.shot} sizes="(max-width: 860px) 92vw, 800px" />
            </div>
          ))}
        </div>
        <ul data-all={shown === US || undefined}>
          {PARTS.map((part) => (
            <li key={part} data-on={checks.includes(part) || undefined}>
              <svg className="tried" viewBox="0 0 16 16" role="img" aria-label={checks.includes(part) ? "Checked" : "Not checked"}>
                <path d={checks.includes(part) ? "M3 8.5l3.3 3.3L13 4.8" : "M4 8h8"} />
              </svg>
              {part}
            </li>
          ))}
        </ul>
      </figure>
    </div>
  );
}
