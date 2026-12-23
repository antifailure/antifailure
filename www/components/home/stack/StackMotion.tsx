"use client";

import { useEffect } from "react";
import { useCms } from "@/components/cms/CmsProvider";

/**
 * Loads the drawings of the home page after the page itself is there.
 *
 * The model needs three.js, which is far larger than everything else on this
 * page together, so it is a chunk of its own that nothing waits for: the words,
 * the links and the SQL box are in the HTML or in the small chunk, and a visitor
 * whose browser cannot draw it keeps a complete page.
 *
 * It starts anew when the website editor hides a section or shows one again: a
 * section that comes back is new HTML, with empty frames and an empty SQL box.
 * A moved section keeps its HTML, so a move restarts nothing.
 */
export function StackMotion() {
  const hidden = [...useCms().document.sections.hidden].sort().join(" ");
  useEffect(() => {
    const boxes = new AbortController();
    if (document.querySelector(".hm [data-box]")) void import("./boxes").then(({ mountBoxes }) => {
      if (!boxes.signal.aborted) mountBoxes(boxes.signal);
    });

    const narrow = window.matchMedia("(max-width: 860px)");
    let stop: (() => void) | undefined;
    let turn = 0;
    // A page in this style that draws nothing does not load the code that draws.
    const draws = document.querySelector(".hm [data-pic]") !== null;
    // A phone shows other pictures than a wide screen, so crossing the line starts them anew.
    const start = async () => {
      const mine = ++turn;
      stop?.();
      stop = undefined;
      try {
        const { mount } = await import("./motion");
        if (mine === turn) stop = mount();
      } catch {
        document.documentElement.classList.add("hm-failed");
      }
    };
    if (draws) void start();
    if (draws) narrow.addEventListener("change", start);
    return () => {
      turn += 1;
      boxes.abort();
      narrow.removeEventListener("change", start);
      stop?.();
      document.documentElement.classList.remove("hm-failed");
    };
  }, [hidden]);
  return null;
}
