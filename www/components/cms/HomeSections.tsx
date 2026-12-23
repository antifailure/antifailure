"use client";

import { Fragment, type ReactNode } from "react";
import TocWrapper from "@/components/home/toc-wrapper/toc-wrapper";
import { useCms } from "./CmsProvider";
import { useOrderedSections, type SourceSection } from "./SectionGroup";

/**
 * The home page's sections, in the order the website editor says.
 *
 * The editor lists the home page's sections, lets the owner move or hide them
 * and add a block between two of them, and previews the result at
 * /cms-preview. All of that reaches the page only through useOrderedSections,
 * and when the home page was replaced nothing called it any more: a block the
 * owner added to the home page was saved, listed in the editor and rendered
 * nowhere, and SitewideSections skips "/" because it expects this component to
 * do the work. This is that component again, for the new sections.
 *
 * Consecutive sections marked `inToc` share one TocWrapper, so moving a block
 * between two of them splits the table of contents rather than leaving it
 * pointing at sections it no longer sits beside.
 */
export function HomeSections({ source }: { source: readonly SourceSection[] }) {
  const cms = useCms();
  const { sections, hidden } = useOrderedSections("page", source);
  const output: ReactNode[] = [];
  const wrap = (section: SourceSection) => (
    <div key={section.id} data-cms-section={section.id} data-cms-contents="true" style={{ display: "contents" }}>
      {section.content}
    </div>
  );

  let index = 0;
  while (index < sections.length) {
    const current = sections[index];
    if (!current.inToc) {
      output.push(wrap(current));
      index += 1;
      continue;
    }
    const run: SourceSection[] = [];
    while (index < sections.length && sections[index].inToc) {
      run.push(sections[index]);
      index += 1;
    }
    const links = run.map((section) => {
      const label = cms.document.fields[`${section.id}.heading.label`];
      return { id: section.id, title: typeof label === "string" ? label : section.label };
    });
    output.push(
      <TocWrapper key={`toc-${run[0].id}`} sections={links}>
        {run.map(wrap)}
      </TocWrapper>,
    );
  }

  return (
    <>
      {output}
      {hidden.map((section) => (
        <Fragment key={section.id}>
          <div hidden>{section.content}</div>
        </Fragment>
      ))}
    </>
  );
}
