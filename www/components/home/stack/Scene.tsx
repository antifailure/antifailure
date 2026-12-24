"use client";

import { useEffect, useRef } from "react";
import "./small-motion.css";

const SCENES = {
  pile: 853, // blocks fall on a heap beside a small stack of money
  line: 623, // customers walk up to a door that comes down
  pages: 986, // a pointer presses the Buy button
  code: 986, // a light goes down the lines and finds a key
  speed: 997, // a crowd arrives, and one tower gets too tall
  data: 777, // a new column goes into a table
  github: 917, // a change goes through the gate and joins the line
  agent: 1138, // the robot at its desk writes code
  database: 927, // blocks move from one database into its copy
  machines: 1065, // servers stack up beside a laptop
};
export type SceneName = keyof typeof SCENES;

const LATE = 800; // how long a drawing that is on the screen already may wait for its file

/**
 * A drawing whose parts can move. The server sends a plain image. When somebody comes near it, the same file goes into
 * the page itself, and small-motion.css moves its groups: it is marked "wait" until most of it has been on the screen,
 * then "go" for good. The drawings of one board start at the same moment on a wide screen, so that they can take turns,
 * and only when all of them are there; on a slow connection they simply stand there finished. So they do without a
 * script and with reduced motion. A picture that the website editor changed or hid stays as the editor left it.
 */
export function Scene({ name, alt }: { name: SceneName; alt: string }) {
  const frame = useRef<HTMLSpanElement>(null);
  const src = `/home/scenes/${name}.svg`;
  useEffect(() => {
    if (matchMedia("(prefers-reduced-motion: reduce)").matches) return;
    const el = frame.current!;
    const img = el.querySelector("img")!;
    const board = matchMedia("(min-width: 861px)").matches && el.closest(".fit") ? el.closest(".board") : null;
    const group = board ?? el;
    const stop = new AbortController();
    const { signal } = stop;
    let svg: Element | null = null;
    let late: ReturnType<typeof setTimeout> | undefined;

    // data-live: "yes" while the drawing covers the image, "no" when the image is what counts
    const settle = () => {
      const ours = !img.hidden && new URL(img.src, location.href).pathname === src;
      if (!ours) svg?.remove();
      else if (svg && !svg.isConnected) el.append(svg);
      el.dataset.live = svg && ours ? "yes" : "no";
      group.dispatchEvent(new Event("scene"));
    };
    const edited = new MutationObserver(settle);
    const near = new IntersectionObserver(
      ([entry]) => {
        if (!entry!.isIntersecting) return;
        near.disconnect();
        fetch(src, { signal })
          .then((answer) => (answer.ok ? answer.text() : Promise.reject()))
          .then((text) => {
            const root = new DOMParser().parseFromString(text, "image/svg+xml").documentElement;
            if (root.nodeName !== "svg") return;
            root.setAttribute("aria-hidden", "true");
            svg = document.importNode(root, true);
          })
          .catch(() => {}) // the image is still there
          .finally(() => {
            if (signal.aborted) return;
            settle();
            edited.observe(img, { attributeFilter: ["src", "hidden"] });
          });
      },
      { rootMargin: "100% 0px" },
    );
    near.observe(el);

    const start = () => {
      const scenes = board ? [...board.querySelectorAll<HTMLElement>(".scene")] : [el];
      if (late === undefined || scenes.some((scene) => !scene.dataset.live)) return;
      clearTimeout(late);
      group.removeEventListener("scene", start);
      el.dataset.play = "go";
    };
    const seen = new IntersectionObserver(
      ([entry]) => {
        const { boundingClientRect: box, intersectionRect, rootBounds } = entry!;
        // a board can be taller than the window, so what counts is the smaller of the two
        const enough = 0.55 * Math.min(box.height, rootBounds?.height ?? box.height);
        const there = entry!.isIntersecting && intersectionRect.height >= enough;
        if (there || box.top > 0) el.dataset.play = "wait";
        if (!there) return;
        seen.disconnect();
        late = setTimeout(() => {
          group.removeEventListener("scene", start);
          delete el.dataset.play;
        }, LATE);
        start();
      },
      { threshold: Array.from({ length: 41 }, (_, i) => i / 40), rootMargin: "0px 0px -12% 0px" },
    );
    group.addEventListener("scene", start);
    seen.observe(group);
    return () => {
      stop.abort();
      near.disconnect();
      seen.disconnect();
      edited.disconnect();
      clearTimeout(late);
      group.removeEventListener("scene", start);
      svg?.remove();
      delete el.dataset.live;
      delete el.dataset.play;
    };
  }, [src]);
  return (
    <span className="shot scene" ref={frame} data-move={name} data-cms-skip>
      <img src={src} width={1400} height={SCENES[name]} alt={alt} loading="lazy" decoding="async" />
    </span>
  );
}
