import type { Metadata } from "next";

/** One organization, not a section in the rail. Its heading is the
 *  organization's name, and a tenant's name does not belong in a tab, history
 *  or the static HTML. See app/admin/layout.tsx. */
export const metadata: Metadata = { title: "Organization" };

export default function CustomersOrganizationLayout({ children }: { children: React.ReactNode }) {
  return children;
}
