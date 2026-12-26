import type { Metadata } from "next";

/** Not the heading, which changes with each step: the tab names the screen,
 *  so it stays put while somebody walks through it. Why a layout: the page
 *  under it is a client component and cannot export metadata. See
 *  app/layout.tsx. */
export const metadata: Metadata = { title: "Get started" };

export default function StartLayout({ children }: { children: React.ReactNode }) {
  return children;
}
