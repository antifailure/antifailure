"use client";

import { useEffect, useState } from "react";

/**
 * The origin this console is served from, once there is a window to ask.
 *
 * In an effect rather than at first render, because the console is a static
 * export: the HTML is built with no window at all, and reading one during the
 * first client render would make the markup React hydrated disagree with the
 * markup it was given. The wait is one frame and the command's place is held
 * rather than left empty, so nothing moves when it arrives.
 */
export function useOrigin(): string | null {
  const [origin, setOrigin] = useState<string | null>(null);
  useEffect(() => setOrigin(window.location.origin), []);
  return origin;
}
