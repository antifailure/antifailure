"use client";

import { safeHref } from "@antifailure/website";
import { useCmsCollection, useCmsCollectionsBatch, useCmsString } from "@/components/cms/CmsProvider";
import { FOOTER_MENUS, GITHUB_URL, HEADER_MENUS, LEGAL_LINKS, type FooterItem, type HeaderMenu, type NavItem, type NavSection } from "@/lib/nav";

/**
 * The header and footer read their links through the CMS, so an edit made in
 * the website editor reaches every page. Each nested list is resolved by its
 * own stable key and keeps its own source defaults, so adding a link here in
 * code does not replace a menu somebody has edited, and an edited menu does
 * not freeze the code's later additions out.
 */

const HEADER_ACTIONS = [
  { id: "signin", text: "Log in", href: "/signin" },
  { id: "signup", text: "Sign up", href: "/signup" },
  { id: "demo", text: "Book a demo", href: "/request-demo" },
];

type ResolvedMenu = HeaderMenu & { sections: NavSection[] };

export function useHeaderMenus(): ResolvedMenu[] {
  const menus = useCmsCollection("header.menus", "Main navigation", "header", HEADER_MENUS)
    .filter((menu) => typeof menu.text === "string" && menu.text.trim())
    .map((menu) => ({
      ...menu,
      href: safeHref(menu.href) ? menu.href : undefined,
      sections: Array.isArray(menu.sections) ? menu.sections : [],
    }));
  // Discovery includes hidden source parents. Resolved edits are only used
  // for custom parents, never as the source defaults of an existing menu.
  const sourceMenus = [
    ...HEADER_MENUS,
    ...menus.filter((menu) => !HEADER_MENUS.some((source) => source.id === menu.id)),
  ];
  const sections = useCmsCollectionsBatch(sourceMenus.map((menu) => ({
    key: `header.menus.${menu.id}.sections`,
    label: `${menu.text} groups`,
    sectionId: "header",
    defaults: menu.sections ?? [],
  })));
  const items = useCmsCollectionsBatch(sourceMenus.flatMap((menu) => [
    ...(menu.sections ?? []),
    ...((sections[`header.menus.${menu.id}.sections`] ?? []) as NavSection[])
      .filter((section) => !(menu.sections ?? []).some((source) => source.id === section.id)),
  ]
    .filter((section) => typeof section.title === "string")
    .map((section) => ({
      key: `header.menus.${menu.id}.sections.${section.id}.items`,
      label: `${menu.text}: ${section.title} links`,
      sectionId: "header",
      defaults: Array.isArray(section.items) ? section.items : [],
    }))));
  return menus.map((menu) => ({
    ...menu,
    sections: ((sections[`header.menus.${menu.id}.sections`] ?? []) as NavSection[])
      .filter((section) => typeof section.title === "string")
      .map((section) => ({
        ...section,
        items: ((items[`header.menus.${menu.id}.sections.${section.id}.items`] ?? []) as NavItem[])
          .filter((item) => typeof item.title === "string" && safeHref(item.href))
          .map((item) => ({ ...item, description: typeof item.description === "string" ? item.description : "" })),
      }))
      .filter((section) => section.items.length > 0),
  })).filter((menu) => menu.href || menu.sections.length);
}

export function useHeaderActions() {
  const actions = useCmsCollection("header.actions", "Header buttons", "header", HEADER_ACTIONS)
    .filter((action) => typeof action.text === "string" && safeHref(action.href));
  const githubHref = useCmsString("header.github.href", GITHUB_URL, { label: "GitHub destination", sectionId: "header", kind: "url" });
  const githubLabel = useCmsString("header.github.text", "GitHub", { label: "GitHub label", sectionId: "header" });
  return { actions, github: { href: safeHref(githubHref) ? githubHref : GITHUB_URL, label: githubLabel } };
}

export function useFooterMenus() {
  const columns = useCmsCollection("footer.columns", "Footer columns", "footer", FOOTER_MENUS)
    .filter((column) => typeof column.heading === "string");
  // Hidden columns still contribute their current code defaults to the editor.
  const sourceColumns = [
    ...FOOTER_MENUS,
    ...columns.filter((column) => !FOOTER_MENUS.some((source) => source.id === column.id)),
  ];
  const links = useCmsCollectionsBatch(sourceColumns.map((column) => ({
    key: `footer.columns.${column.id}.items`,
    label: `${column.heading} links`,
    sectionId: "footer",
    defaults: Array.isArray(column.items) ? column.items : [],
  })));
  const legal = useCmsCollection("footer.legal", "Legal links", "footer", LEGAL_LINKS)
    .filter((item) => typeof item.text === "string" && safeHref(item.href));
  return {
    columns: columns.map((column) => ({
      ...column,
      items: ((links[`footer.columns.${column.id}.items`] ?? []) as FooterItem[])
        .filter((item) => typeof item.text === "string" && safeHref(item.href)),
    })),
    legal,
  };
}
