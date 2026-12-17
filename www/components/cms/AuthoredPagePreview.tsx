"use client";

import { useEffect, useState } from "react";
import { authoredPage, isAuthoredPagePath } from "@antifailure/website";
import { useCms } from "./CmsProvider";
import { AuthoredPageContent } from "./AuthoredPage";

export function AuthoredPagePreview() {
  const cms = useCms();
  const [path, setPath] = useState("");
  useEffect(() => {
    const value = new URLSearchParams(window.location.search).get("path");
    if (isAuthoredPagePath(value)) setPath(value);
  }, []);
  const page = authoredPage(cms.document, path);
  if (!page) return <div role="status" className="safe-paddings py-40 text-center text-lg tracking-extra-tight text-gray-new-40 xl:py-28 md:py-16">Loading this page’s draft…</div>;
  return <AuthoredPageContent page={page} />;
}
