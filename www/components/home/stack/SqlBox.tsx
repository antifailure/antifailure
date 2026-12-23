"use client";

import { useEffect, useRef } from "react";

/** The SQL box. It fills its own frame, so it is there wherever and whenever the frame is. */
export function SqlBox() {
  const box = useRef<HTMLDivElement>(null);
  useEffect(() => {
    const el = box.current!;
    const stop = new AbortController();
    void import("./sql-box.js").then(({ mount }) => {
      if (stop.signal.aborted) return;
      el.replaceChildren();
      mount(el, stop.signal);
    });
    return () => {
      stop.abort();
      el.replaceChildren();
    };
  }, []);
  // ph-no-capture keeps the reader's own SQL out of session recordings
  return <div ref={box} className="ph-no-capture sql-frame" data-box data-cms-skip data-label="Paste yours, or edit this one" />;
}
