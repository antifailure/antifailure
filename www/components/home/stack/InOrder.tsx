"use client";

import { type ReactNode, useEffect, useRef } from "react";

const EACH = 2000; // how long one step is in front; small-motion.css draws the line above it in the same time

/**
 * A list of steps that is shown in order, once: the first is bold, then the second, and so on, and at the end all of
 * them are equal again. On a phone, where one step fills the screen, the step in the middle of the screen is the one.
 * With reduced motion, or without a script, all of them are always equal.
 */
export function InOrder({ className, label, children }: { className: string; label: string; children: ReactNode }) {
  const list = useRef<HTMLOListElement>(null);
  useEffect(() => {
    if (matchMedia("(prefers-reduced-motion: reduce)").matches) return;
    const el = list.current!;
    const steps = [...el.children] as HTMLElement[];
    const show = (at: number) => {
      if (at < 0) delete el.dataset.order;
      else el.dataset.order = "";
      steps.forEach((step, i) => step.toggleAttribute("data-now", i === at));
    };
    let timer = 0;
    let look: IntersectionObserver;
    if (matchMedia("(max-width: 599px)").matches) {
      const middle = new Set<number>();
      look = new IntersectionObserver(
        (entries) => {
          for (const { target, isIntersecting } of entries) {
            const i = steps.indexOf(target as HTMLElement);
            if (isIntersecting) middle.add(i);
            else middle.delete(i);
          }
          show(middle.size ? Math.max(...middle) : -1);
        },
        { rootMargin: "-50% 0px -50% 0px" },
      );
      for (const step of steps) look.observe(step);
    } else {
      look = new IntersectionObserver(
        ([entry]) => {
          if (!entry!.isIntersecting) return;
          look.disconnect();
          const next = (at: number) => {
            show(at < steps.length ? at : -1);
            if (at < steps.length) timer = window.setTimeout(next, EACH, at + 1);
          };
          next(0);
        },
        { threshold: 0.5 },
      );
      look.observe(el);
    }
    return () => {
      clearTimeout(timer);
      look.disconnect();
      show(-1);
    };
  }, []);
  return (
    <ol className={className} aria-label={label} ref={list}>
      {children}
    </ol>
  );
}
