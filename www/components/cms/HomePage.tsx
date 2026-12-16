"use client";

import { SiteLayout } from "@/components/layout/SiteLayout";
import Landing from "@/components/landing/Landing";
import "@/components/landing/landing.css";

export function HomePage() {
  return <SiteLayout overlay><Landing /></SiteLayout>;
}
