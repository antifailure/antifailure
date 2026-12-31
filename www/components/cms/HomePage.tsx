import { SiteLayout } from "@/components/layout/SiteLayout";
import {
  Agents,
  Cost,
  FirstScreen,
  NextStep,
  OneTool,
  Parts,
  TryIt,
  WhyNow,
  WorksWith,
} from "@/components/home/stack/sections";
import { StackMotion } from "@/components/home/stack/StackMotion";
import { HomeSections } from "./HomeSections";
import type { SourceSection } from "./SectionGroup";

/**
 * The home page's sections, named for the website editor.
 *
 * The ids are the sections' own anchors, which the page's links already scroll
 * to, so an editor move and an in-page link agree on what a section is called.
 * They are all new: an edit saved for the page before this one is stored under
 * its section's id and its place in the old markup, and reusing an id would
 * drop old words into whatever stands there now.
 */
const SOURCE_SECTIONS: SourceSection[] = [
  { id: "top", label: "First screen", group: "page", content: <FirstScreen /> },
  { id: "why", label: "Why Antifailure", group: "page", content: <WhyNow /> },
  { id: "tools", label: "One tool", group: "page", content: <OneTool /> },
  { id: "parts", label: "What gets tested", group: "page", content: <Parts /> },
  { id: "agents", label: "Agents", group: "page", content: <Agents /> },
  { id: "fits", label: "Works with what you have", group: "page", content: <WorksWith /> },
  { id: "check", label: "Check a migration", group: "page", content: <TryIt /> },
  { id: "cost", label: "Plans", group: "page", content: <Cost /> },
  { id: "next", label: "Closing call to action", group: "page", content: <NextStep frog /> },
];

export function HomePage() {
  return (
    <SiteLayout overlay={false}>
      <HomeSections source={SOURCE_SECTIONS} />
      <StackMotion />
    </SiteLayout>
  );
}
