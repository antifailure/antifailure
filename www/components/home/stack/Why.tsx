"use client";

import { type CSSProperties, useEffect, useRef } from "react";
import ToolMark from "@/components/shared/header/tool-mark";
import { Shot, type ShotName, wide } from "./Shot";
import "./why.css";

/**
 * One bug and what it gets past. The words are those of each tool's page under /docs/compare.
 *
 * A picture is a drawing of the place with layers on it: more drawings of the same size, and the bug, whose place is given
 * as left, top and width in percent of the picture. `move` is how far a layer is from its place at first, in percent of
 * its own size, and `when` the part of the scene in which it gets there.
 */
type Layer = { move?: [number, number]; when?: [number, number]; fade?: boolean } & ({ shot: ShotName } | { bug: "side" | "front"; at: [number, number, number] });
type Asked = { name: string; file?: string; why: string; bug: string; more: string; href: string; shot: ShotName; layers: Layer[]; alt: string };
const ASKED: Asked[] = [
  {
    name: "CodeRabbit",
    file: "coderabbit.svg",
    why: "Because it reads your code.",
    bug: "This bug only shows up with your real data.",
    more: "Compare with CodeRabbit",
    href: "/docs/compare/coderabbit",
    shot: "whyCode",
    layers: [
      { bug: "front", at: [21.13, 0, 41.6], move: [12.22, 100.95] },
      { shot: "whyCodeFront" },
    ],
    alt: "A magnifying glass over a page of code. A ladybug has climbed up behind the page and looks over it.",
  },
  {
    name: "Cypress",
    file: "cypress.svg",
    why: "Because it tries the steps you wrote.",
    bug: "This bug is one step to the side.",
    more: "Compare with Cypress",
    href: "/docs/compare/cypress",
    shot: "whySteps",
    layers: [
      { bug: "front", at: [22.77, 53.37, 35.8], move: [-37.62, -44.38] },
    ],
    alt: "Green steps lead to a flag. A ladybug has left the steps and stands beside them.",
  },
  {
    name: "k6",
    file: "k6.svg",
    why: "Because it looks for what is slow.",
    bug: "This bug is fast, and still wrong.",
    more: "Compare with k6",
    href: "/docs/compare/k6",
    shot: "whySpeed",
    layers: [
      { bug: "side", at: [37.77, 29.45, 41.16], move: [-72.07, 23.51] },
      { shot: "whySpeedFront" },
    ],
    alt: "A ladybug runs through a gate with a clock on it.",
  },
  {
    name: "Neon",
    file: "neon.svg",
    why: "Because it copies your database.",
    bug: "This bug gets copied too.",
    more: "Compare with Neon",
    href: "/docs/compare/neon",
    shot: "whyCopy",
    layers: [
      { bug: "side", at: [13.2, 48.72, 33.48] },
      { bug: "side", at: [53.41, 34, 33.48] },
      { shot: "whyCopyFront" },
      { shot: "whyCopyLid", move: [0, 29.94], when: [0.3, 0.58] },
      { shot: "whyCopyLidB", move: [0, 29.94], when: [0.62, 0.94] },
    ],
    alt: "A white database and its green copy, both open. The same ladybug sits inside each of them.",
  },
  {
    name: "Antifailure",
    why: "Because it tries your change on a copy of your whole app.",
    bug: "This bug gets caught.",
    more: "See how it works",
    href: "/product",
    shot: "whyUs",
    layers: [
      { bug: "side", at: [27.24, 17.69, 43.9], move: [-46.92, 15.3], when: [0, 0.6] },
      { shot: "whyUsFront", move: [0, -100], when: [0.6, 1], fade: true },
    ],
    alt: "The green corners of the Antifailure logo come down around the ladybug.",
  },
];
/** How often a bug puts its other feet forward on its way, and how long that way takes, in milliseconds. */
const STEPS = 13;
const LASTS = 1200;
const US = ASKED.length - 1;

const SIZES = "(max-width: 860px) 84vw, 460px";
const HIGH = { side: 490, front: 345 };
const moves = ({ move: [x, y] = [0, 0], when: [from, to] = [0, 1] }: Layer) => ({ "--x": `${x}%`, "--y": `${y}%`, "--from": from, "--to": to }) as CSSProperties;

/**
 * "Why not this tool?", and why not: a plain list. The bug in a card moves once, by itself, when its picture is on the
 * screen, and then a line goes through the name of the tool that it got past. Without a script, or for somebody who
 * wants less motion, every card just stands there as it ends (--p is 1).
 */
export function Why() {
  const list = useRef<HTMLOListElement>(null);
  useEffect(() => {
    if (matchMedia("(prefers-reduced-motion: reduce)").matches) return;
    const cards = [...list.current!.children] as HTMLElement[];
    const frames = new Map<HTMLElement, number>();
    const show = (card: HTMLElement, p: number) => {
      card.style.setProperty("--p", p.toFixed(4));
      card.toggleAttribute("data-step", p < 1 && Math.floor(p * STEPS) % 2 === 1);
      card.toggleAttribute("data-open", p < 1);
    };
    const play = (card: HTMLElement) => {
      let began = 0;
      const tick = (time: number) => {
        began ||= time;
        const p = Math.min(1, (time - began) / LASTS);
        show(card, p);
        if (p < 1) frames.set(card, requestAnimationFrame(tick));
      };
      frames.set(card, requestAnimationFrame(tick));
    };
    const seen = new IntersectionObserver(
      (entries) => {
        for (const { isIntersecting, target } of entries) {
          if (!isIntersecting) continue;
          seen.unobserve(target);
          play(target.closest("li")!);
        }
      },
      { threshold: 0.6 },
    );
    for (const card of cards) {
      show(card, 0);
      seen.observe(card.querySelector(".why-pic")!);
    }
    return () => {
      seen.disconnect();
      for (const frame of frames.values()) cancelAnimationFrame(frame);
    };
  }, []);

  return (
    <ol className="why" ref={list}>
      {ASKED.map(({ name, file, why, bug, more, href, shot, layers, alt }, i) => (
        <li key={name}>
          <div className="why-say">
            <h3>
              {i === US ? "So why" : "Why not"}{" "}
              <span className="why-name">
                <span className={i === US ? undefined : "out"}>
                  {file && <ToolMark file={file} className="why-mark" />}
                  {name}
                </span>
                ?
              </span>
            </h3>
            <p className="why-so">
              {why} <b>{bug}</b>
            </p>
            <p className="more">
              <a href={href}>{more}</a>
            </p>
          </div>
          <div className="why-pic" role="img" aria-label={alt} style={{ "--wide": wide(shot) } as CSSProperties}>
            <Shot name={shot} sizes={SIZES} />
            {layers.map((layer) =>
              "shot" in layer ? (
                <Shot key={layer.shot} name={layer.shot} sizes={SIZES} className={layer.fade ? "fades" : undefined} style={moves(layer)} />
              ) : (
                <span
                  key={layer.at.join()}
                  className={layer.move ? "why-bugs walks" : "why-bugs"}
                  style={{ left: `${layer.at[0]}%`, top: `${layer.at[1]}%`, width: `${layer.at[2]}%`, ...moves(layer) }}
                >
                  {["a", "b"].slice(0, layer.move ? 2 : 1).map((feet) => (
                    <img key={feet} src={`/home/drawings/whyBug-${layer.bug}-${feet}.webp`} width={560} height={HIGH[layer.bug]} alt="" loading="lazy" decoding="async" />
                  ))}
                </span>
              ),
            )}
          </div>
        </li>
      ))}
    </ol>
  );
}
