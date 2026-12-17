"use client";

import { pageContentKey, sitePageSlug } from "@antifailure/website";
import { useCmsString } from "./CmsProvider";

// Short and fixed to UTC, the way the blog cards print a date ("Aug 29, 2026"),
// so the server and the browser agree and a post reads the same as its card.
const formatted = (value: string) => new Date(value).toLocaleDateString("en-US", { month: "short", day: "2-digit", year: "numeric", timeZone: "UTC" });

/**
 * A post's byline row: who wrote it and its topics on the left, when on the
 * right. Every value in it is a CMS field, read here through useCmsString, so
 * an edit to the date or the topics in the editor shows in this row at once.
 */
export function BlogMeta({ slug, published, updated, tags, summary }: { slug: string; published: string; updated?: string; tags: string[]; summary: string }) {
  const path = `/blog/${slug}`;
  const sectionId = `page-${sitePageSlug(path)}`;
  const date = useCmsString(pageContentKey(path, "published"), published, { label: "Publication date", sectionId });
  const changed = useCmsString(pageContentKey(path, "updated"), updated ?? "", { label: "Updated date", sectionId });
  const topics = useCmsString(pageContentKey(path, "tags"), tags.join(", "), { label: "Topics", sectionId });
  // The summary is machine-facing, so it has no visible DOM node to select.
  // Register its actual source default for the article inspector instead.
  useCmsString(pageContentKey(path, "summary"), summary, { label: "Search and AI summary", sectionId });
  return <div className="mt-4 flex items-center justify-between gap-x-4 border-t border-gray-new-90 py-4 sm:flex-col sm:items-start sm:gap-y-3">
    <span className="min-w-0 text-[15px] leading-dense font-medium tracking-extra-tight text-[#0c0d0d]">
      Antifailure
      <span className="ml-1.5 font-normal text-gray-new-50">{topics}</span>
    </span>
    <span className="shrink-0 font-mono text-[13px] leading-none font-medium tracking-extra-tight text-gray-new-50 uppercase">
      <time dateTime={date}>{formatted(date)}</time>
      {changed && <span>{" · Updated "}<time dateTime={changed}>{formatted(changed)}</time></span>}
    </span>
  </div>;
}
