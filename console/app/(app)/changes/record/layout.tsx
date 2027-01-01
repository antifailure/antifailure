import type { Metadata } from "next";

export const metadata: Metadata = { title: "Change record" };

export default function Layout({ children }: { children: React.ReactNode }) {
  return children;
}
