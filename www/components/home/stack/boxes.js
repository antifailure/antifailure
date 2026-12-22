import { mount } from "./sql-box.js";

/** Fills every SQL box on the page. Apart from the drawings, so it works before they arrive and without them. */
export function mountBoxes(signal) {
  for (const el of document.querySelectorAll(".hm [data-box]")) mount(el, signal);
}
