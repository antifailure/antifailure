import type { Metadata } from "next";

/** One run, not a section in the rail, so it is named as its heading is when
 *  it loads: a run's own id or environment is not for a tab. See
 *  app/admin/layout.tsx. */
export const metadata: Metadata = { title: "Run" };

export default function ProductRunDetailLayout({ children }: { children: React.ReactNode }) {
  return children;
}
