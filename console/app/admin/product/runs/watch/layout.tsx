import type { Metadata } from "next";

/** The heading of this page, which is not a section in the rail. See
 *  app/admin/layout.tsx. */
export const metadata: Metadata = { title: "Watch" };

export default function ProductRunWatchLayout({ children }: { children: React.ReactNode }) {
  return children;
}
