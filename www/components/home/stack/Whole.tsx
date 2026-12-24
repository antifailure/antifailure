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

const REST = 2200; // how long each tool stays where the section cannot hold still
const TURN = 0.18; // the share of the scrolling that belongs to each tool; Antifailure gets what is left

/** Where the section stands while it holds still, how much scrolling it takes, and how much of that is behind. */
function hold(section: HTMLElement) {
  const style = getComputedStyle(section);
  const around = section.parentElement!.getBoundingClientRect();
  const length = around.height - section.offsetHeight;
  if (style.position !== "sticky" || length < 200) return null;
  const top = parseFloat(style.top) || 0;
  return { length, start: around.top - top, done: (top - around.top) / length };
}

/**
 * The stack on one side, the app on the other: what the chosen tool checks is in color. The section holds still while
 * scrolling goes through the tools one by one and back again (.stay in whole.css), so nobody scrolls past the answer:
 * they check a part, Antifailure checks all of it. A press on a tool goes to its place in the scrolling. A window too
 * small to hold it plays the tools at reading speed, and with reduced motion only a press changes it.
 */
export function Whole() {
  const [shown, setAt] = useState(US);
  const board = useRef<HTMLDivElement>(null);
  const still = useRef(false);
  const held = useRef(false);
  const now = useRef(US);
  useEffect(() => {
    if (matchMedia("(prefers-reduced-motion: reduce)").matches) {
      still.current = true;
      return;
    }
    const el = board.current!;
    const section = el.closest("section")!;
    let changed = 0;
    let raf = 0;
    const show = (next: number, time: number) => {
      if (next === now.current) return;
      now.current = next;
      changed = time;
      setAt(next);
    };
    const tick = (time: number) => {
      raf = 0;
      const at = hold(section);
      if (at) return show(at.done >= TURN * US ? US : Math.max(0, Math.floor(at.done / TURN)), time);
      const box = el.getBoundingClientRect();
      if (box.top > innerHeight || box.bottom < 0) held.current = false; // a press counts until the board is out of sight
      if (held.current) return;
      if (box.top > innerHeight) return show(0, time);
      if (box.bottom < 0 || now.current === US) return;
      if (box.top < innerHeight * 0.6 && time - changed > REST && !document.hidden) show(now.current + 1, time);
      wake();
    };
    const wake = () => {
      raf ||= requestAnimationFrame(tick);
    };
    const measure = () => {
      const box = el.getBoundingClientRect();
      const from = section.getBoundingClientRect().top;
      section.style.setProperty("--wh-top", `${Math.round(box.top - from)}px`);
      section.style.setProperty("--wh-end", `${Math.round(box.bottom - from)}px`);
      wake();
    };
    const size = new ResizeObserver(measure);
    size.observe(section);
    addEventListener("scroll", wake, { passive: true });
    addEventListener("resize", wake);
    return () => {
      cancelAnimationFrame(raf);
      size.disconnect();
      removeEventListener("scroll", wake);
      removeEventListener("resize", wake);
    };
  }, []);
  const press = (i: number) => {
    const at = still.current ? null : hold(board.current!.closest("section")!);
    if (!at) {
      held.current = true;
      now.current = i;
      setAt(i);
      return;
    }
    const share = i === US ? (1 + TURN * US) / 2 : TURN * (i + 0.5);
    // while it holds still nothing on the screen moves, so there is nothing to scroll smoothly
    const inside = at.done >= 0 && at.done <= 1;
    scrollTo({ top: scrollY + at.start + share * at.length, behavior: inside ? "instant" : "smooth" });
  };
  const { name, does, checks } = TOOLS[shown]!;
  return (
    <div className="wh" ref={board}>
      <div className="wh-list" role="group" aria-label="What each tool checks">
        {TOOLS.map((tool, i) => (
          <button
            key={tool.name}
            type="button"
            className={i === US ? "us" : undefined}
            aria-pressed={i === shown}
            onClick={() => press(i)}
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
            <span className="wh-say">{tool.does}</span>
          </button>
        ))}
      </div>
      <figure>
        <figcaption data-cms-skip>
          <b>{name}</b> {name.endsWith("s") ? "check" : "checks"}{" "}
          <em>{shown === US ? "all 4 parts, together" : `${checks.length} of 4 parts`}</em>
        </figcaption>
        <p className="wh-does" data-cms-skip>
          {does}
        </p>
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
                <path d={checks.includes(part) ? "M3 8.5l3.3 3.3L13 4.8" : "M4.5 4.5l7 7M11.5 4.5l-7 7"} />
              </svg>
              {part}
            </li>
          ))}
        </ul>
      </figure>
    </div>
  );
}
