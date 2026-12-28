import type { Metadata } from "next";

/** One twin, not a section in the rail, so it is named as its heading is when
 *  it loads: the environment's own id is not for a tab. See
 *  app/admin/layout.tsx. */
export const metadata: Metadata = { title: "App copy" };

export default function ProductTwinDetailLayout({ children }: { children: React.ReactNode }) {
  return children;
}
