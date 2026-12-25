import type { Metadata } from "next";

/** Not the heading, which names the organization the export is of. A title is
 *  in the static HTML, in history and in tab search, and a tenant's name does
 *  not belong in any of them, so this is the word the heading starts with. Why
 *  a layout: the page under it is a client component and cannot export
 *  metadata. See app/layout.tsx. */
export const metadata: Metadata = { title: "Export" };

export default function ExportLayout({ children }: { children: React.ReactNode }) {
  return children;
}
