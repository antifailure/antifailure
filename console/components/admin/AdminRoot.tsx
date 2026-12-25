"use client";

import { AdminContext, useAdminMe } from "@/lib/admin";
import { AdminShell } from "@/components/AdminShell";

/**
 * The operator portal's chrome and its one resolved operator, mounted once by
 * app/admin/layout.tsx for every page under it.
 *
 * The operator is resolved ONCE here rather than per page, for the reason the
 * console's own layout gives: a layout survives a client-side navigation and a
 * page does not, so resolving it in the pages would refetch and blank the whole
 * window, rail included, on every click.
 *
 * A component rather than the layout itself only because the layout has to
 * stay a server component to export the portal's title template, and this
 * needs hooks.
 */
export function AdminRoot({ children }: { children: React.ReactNode }) {
  const state = useAdminMe();
  return (
    <AdminContext.Provider
      value={{ me: state.data, status: state.status, error: state.error, reload: state.reload }}
    >
      <AdminShell>{children}</AdminShell>
    </AdminContext.Provider>
  );
}
