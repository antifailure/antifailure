"use client";

import { useEffect, useRef } from "react";

/*
 * Eighteen tools become one. Every tool is a key on a floor, seen from above. They jump into the green key in the
 * middle, one after the other, and a number counts them down. The key lifts the frog, which then answers.
 *
 * It plays once, by itself, when it comes on the screen. It has nothing to do with the scroll: the page never waits.
 *
 * x runs to the right, y up and z to the front. Everything is drawn once; playing only moves the parts.
 */
const TURN = (30 * Math.PI) / 180;
const TILT = (40 * Math.PI) / 180;
const [CT, ST, CE, SE] = [Math.cos(TURN), Math.sin(TURN), Math.cos(TILT), Math.sin(TILT)];
type V = [number, number, number];
const flat = ([x, y, z]: V): [number, number] => [x * CT + z * ST, -y * CE + (z * CT - x * ST) * SE];
const n = (v: number) => Math.round(v * 100) / 100;
const face = (...points: V[]) => `M${points.map((p) => flat(p).map(n).join(" ")).join("L")}z`;
const matrix = (a: V, b: V, at: V) => `matrix(${[...flat(a), ...flat(b), ...flat(at)].map((v) => Math.round(v * 1e4) / 1e4).join(" ")})`;
/** What lies on a top face, and what stands on a front face. */
const lying = (at: V) => matrix([1, 0, 0], [0, 0, 1], at);
const standing = (at: V) => matrix([1, 0, 0], [0, -1, 0], at);

/** A box around the point `0, 0`, which is the middle of its foot. */
function Box({ w, h, d, colors: [top, front, side] }: { w: number; h: number; d: number; colors: [string, string, string] }) {
  const [x, z] = [w / 2, d / 2];
  return (
    <g stroke="#0c1a12" strokeOpacity=".6" strokeLinejoin="round">
      <path fill={side} d={face([-x, 0, -z], [-x, h, -z], [-x, h, z], [-x, 0, z])} />
      <path fill={front} d={face([-x, 0, z], [-x, h, z], [x, h, z], [x, 0, z])} />
      <path fill={top} d={face([-x, h, -z], [x, h, -z], [x, h, z], [-x, h, z])} />
    </g>
  );
}

const STEP = 4.75;
const KEY = 4;
const HIGH = 1.1;
/** Five in a row, four rows, and the green key grows in the two places that stay free in the middle. */
const PLACES = Array.from({ length: 20 }, (_, i): [number, number] => [(i % 5) - 2, Math.floor(i / 5) - 1.5])
  .filter(([x, z]) => x !== 0 || Math.abs(z) > 1)
  .map(([x, z]): [number, number] => [x * STEP, z * STEP]);
const BIG = { w: 14, h: 3.6, d: 9.5 };
/** Those beside the middle go first, so that nobody jumps over a neighbour that is still there. */
const TURNS = PLACES.map(([x, z], i) => ({ i, far: Math.hypot(x, z) + (i % 2) * 0.01 }))
  .sort((a, b) => a.far - b.far)
  .map(({ i }) => i);
/** From the back to the front, as they have to be painted. */
const PAINT = PLACES.map((_, i) => i).sort((a, b) => PLACES[a]![1] - PLACES[b]![1] || PLACES[b]![0] - PLACES[a]![0]);

const part = (p: number, from: number, to: number) => Math.min(1, Math.max(0, (p - from) / (to - from)));
const soft = (t: number) => t * t * (3 - 2 * t);
/** How long all of it takes, and how long the eighteen are left alone before that, in milliseconds. */
const LASTS = 1700;
const REST = 350;
const FIRST = 0.05;
const EACH = 0.036;
const LONG = 0.11;

/** The frog waits in the free place between the tools, and grows with the key under it. */
const [SMALL, TALL] = [0.22, 0.46];
const WAITS = 2.3; // so far to the front, where it hides nobody

export function Merge({ tools }: { tools: readonly (readonly [string, string])[] }) {
  const scene = useRef<HTMLDivElement>(null);
  const count = useRef<HTMLElement>(null);
  useEffect(() => {
    const el = scene.current!;
    const calm = matchMedia("(prefers-reduced-motion: reduce)");
    const get = <T extends Element>(name: string) => [...el.querySelectorAll<T>(`[data-m="${name}"]`)];
    const byPlace = (name: string) => get<SVGGElement>(name).sort((a, b) => Number(a.dataset.i) - Number(b.dataset.i));
    const [ground, air] = [byPlace("ground"), byPlace("air")];
    const [[key], [frog], [says]] = [get<SVGGElement>("key"), get<SVGGElement>("frog"), get<SVGGElement>("says")];
    const words = get<HTMLElement>("words");
    const move = (g: Element | undefined, [x, y]: [number, number], scale = 1) => g?.setAttribute("transform", `translate(${n(x)} ${n(y)}) scale(${Math.round(scale * 1e3) / 1e3})`);
    let raf = 0;
    let began = 0;
    let p = 0;
    let shown = -1;
    const draw = () => {
      let grown = 0;
      let landed = 0;
      TURNS.forEach((i, turn) => {
        const t = part(p, FIRST + turn * EACH, FIRST + turn * EACH + LONG);
        grown += soft(part(t, 0.7, 1));
        if (t >= 0.9) landed += 1;
      });
      const big = p <= FIRST * 0.4 ? 0 : 0.3 * soft(part(p, FIRST * 0.4, FIRST + LONG * 0.7)) + (0.7 * grown) / TURNS.length;
      TURNS.forEach((i, turn) => {
        const t = part(p, FIRST + turn * EACH, FIRST + turn * EACH + LONG);
        const [x, z] = PLACES[i]!;
        const flies = t > 0 && t < 1;
        ground[i]!.style.display = t > 0 ? "none" : "";
        air[i]!.style.display = flies ? "" : "none";
        if (!flies) return;
        const go = soft(t);
        move(air[i], flat([x * (1 - go), BIG.h * big * go + 7 * 4 * t * (1 - t) * 0.5, z * (1 - go)]), 1 - 0.75 * part(t, 0.6, 1));
      });
      key!.style.display = big ? "" : "none";
      move(key, flat([0, 0, 0]), big);
      const up = BIG.h * big;
      move(frog, flat([0, up, 0.4 + (WAITS - 0.4) * (1 - Math.min(1, big / 0.3))]), SMALL + (TALL - SMALL) * big);
      const pop = part(p, 0.86, 0.93);
      says!.style.display = pop ? "" : "none";
      move(says, flat([0, BIG.h + 7, 0.4]), pop < 1 ? soft(pop) * (1.12 - 0.12 * pop) : 1);
      const left = landed ? tools.length + 1 - landed : tools.length;
      if (left !== shown) {
        shown = left;
        count.current!.textContent = `${left}`;
        for (const w of words) w.toggleAttribute("data-on", (w.dataset.when === "one") === (left === 1));
      }
    };
    const tick = (time: number) => {
      began ||= time;
      p = Math.min(1, Math.max(0, (time - began - REST) / LASTS));
      draw();
      raf = p < 1 ? requestAnimationFrame(tick) : 0;
    };
    const play = () => {
      if (!calm.matches) raf ||= requestAnimationFrame(tick);
      else {
        p = 1;
        draw();
      }
    };
    const seen = new IntersectionObserver(
      ([entry]) => {
        if (!entry!.isIntersecting) return;
        seen.disconnect();
        play();
      },
      { threshold: 0.6 },
    );
    seen.observe(el.querySelector("svg")!);
    return () => {
      cancelAnimationFrame(raf);
      seen.disconnect();
    };
  }, [tools]);
  const tile = (i: number) => (
    <>
      <Box w={KEY} h={HIGH} d={KEY} colors={["#ffffff", "#e6ece8", "#c3cec7"]} />
      <image href={`/home/tools/${tools[i]![1]}`} width="2.5" height="2.5" transform={lying([-1.25, HIGH, -1.25])} />
    </>
  );
  const [fw, fd] = [5 * STEP + 1.4, 4 * STEP + 1.4];
  return (
    <div className="mg" ref={scene} data-cms-skip>
      <div className="mg-words">
        <p className="mg-count">
          <b ref={count}>{tools.length}</b>{" "}
          <span>
            <i data-m="words" data-when="many" data-on="">
              tools
            </i>
            <i data-m="words" data-when="one">
              tool
            </i>
          </span>
        </p>
        <p className="mg-say">
          <span data-m="words" data-when="many" data-on="">
            Each one needs its own setup.
          </span>
          <span data-m="words" data-when="one">
            One setup. One answer.
          </span>
        </p>
        <p className="more">
          <a href="/docs/compare">See how each one compares</a>
        </p>
      </div>
      <svg viewBox="-16.5 -15.6 33 26.4" aria-hidden="true">
        <g transform={`translate(0 ${n(0.6 * CE)})`}>
          <Box w={fw} h={0.6} d={fd} colors={["#ffffff", "#dfe9e2", "#b9c9bf"]} />
        </g>
        <path
          fill="none"
          stroke="#c9d6ce"
          d={[
            ...Array.from({ length: 11 }, (_, i) => [[-fw / 2 + ((i + 1) * fw) / 12, 0, -fd / 2], [-fw / 2 + ((i + 1) * fw) / 12, 0, fd / 2]] as [V, V]),
            ...Array.from({ length: 9 }, (_, i) => [[-fw / 2, 0, -fd / 2 + ((i + 1) * fd) / 10], [fw / 2, 0, -fd / 2 + ((i + 1) * fd) / 10]] as [V, V]),
          ]
            .map(([a, b]) => `M${flat(a).map(n).join(" ")}L${flat(b).map(n).join(" ")}`)
            .join("")}
        />
        {PAINT.map((i) => (
          <g key={i} data-m="ground" data-i={i} transform={`translate(${flat([PLACES[i]![0], 0, PLACES[i]![1]]).map(n).join(" ")})`}>
            {tile(i)}
          </g>
        ))}
        <g data-m="key" style={{ display: "none" }}>
          <Box w={BIG.w} h={BIG.h} d={BIG.d} colors={["#5fd02c", "#3fb50c", "#2f8a0a"]} />
          <g transform={standing([-BIG.w / 2, 0, BIG.d / 2])}>
            <path transform="translate(1.1 -2.75) scale(.108)" fill="none" stroke="#0c110d" strokeWidth="2.1" style={{ vectorEffect: "none", strokeWidth: 2.1 }} strokeLinecap="square" d="M1.8 6.4V1.8H6.4M11.6 1.8H16.2V6.4M16.2 11.6V16.2H11.6M6.4 16.2H1.8V11.6" />
            <text x="3.7" y="-1.08" fontSize="2.05" fill="#0c110d">
              Antifailure
            </text>
          </g>
        </g>
        {PAINT.map((i) => (
          <g key={i} data-m="air" data-i={i} style={{ display: "none" }}>
            {tile(i)}
          </g>
        ))}
        <g data-m="frog" transform={`translate(${flat([0, 0, WAITS]).map(n).join(" ")}) scale(${SMALL})`}>
          <image href="/home/frog-sits.webp" x="-11" y="-16" width="22" height="23" />
        </g>
        <g data-m="says" style={{ display: "none" }}>
          <g transform={standing([0, 0, 0])}>
            <path fill="#fff" stroke="#0c1a12" d="M-8.3-5.6h15.4a1 1 0 0 1 1 1v2.8a1 1 0 0 1-1 1H1.6L.2.9-.5-.8h-7.8a1 1 0 0 1-1-1v-2.8a1 1 0 0 1 1-1z" />
            <circle cx="-6.6" cy="-3.2" r="1.25" fill="#3fb50c" />
            <path d="M-7.2-3.15l.45.5.85-1" fill="none" stroke="#0c110d" strokeLinecap="round" strokeLinejoin="round" style={{ vectorEffect: "none", strokeWidth: 0.36 }} />
            <text x="-4.7" y="-2.5" fontSize="2">
              Safe to ship.
            </text>
          </g>
        </g>
      </svg>
    </div>
  );
}
