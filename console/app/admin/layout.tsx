import type { Metadata } from "next";
import { AdminRoot } from "@/components/admin/AdminRoot";
import { ADMIN_TITLE_TEMPLATE } from "@/lib/admin-nav";

/**
 * The operator portal's own route group.
 *
 * Its own group rather than a section inside (app), and that is not filing:
 * (app) mounts SessionProvider and Shell, which resolve the CUSTOMER session
 * and render a customer's navigation. An operator page underneath that would
 * fetch the wrong identity, show the wrong chrome, and refuse for reasons about
 * the wrong account. The chrome and the operator are in AdminRoot.
 *
 * A server component, so that it can carry the portal's title: every tab
 * under it ends in "Operator portal" rather than the root's "Antifailure",
 * for the reason ADMIN_TITLE_TEMPLATE gives. The overview, which has no layout
 * of its own, takes the default, through the root's template. Each section
 * names itself in a layout.tsx beside its page; see console/app/admin/README.md.
 */
export const metadata: Metadata = {
  title: {
    default: "Operator portal",
    template: ADMIN_TITLE_TEMPLATE,
  },
};

export default function AdminLayout({ children }: { children: React.ReactNode }) {
  return <AdminRoot>{children}</AdminRoot>;
}
