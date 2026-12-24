import type { Metadata } from "next";
import { sectionTitle } from "@/lib/admin-nav";

/** The section's own label, as the rail and the heading read it. See app/admin/layout.tsx. */
export const metadata: Metadata = { title: sectionTitle("/admin/administration/configuration") };

export default function AdministrationConfigurationLayout({ children }: { children: React.ReactNode }) {
  return children;
}
