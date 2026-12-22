import { SiteLayout } from "@/components/layout/SiteLayout";
import AgentPlatform from "@/components/home/agent-platform";
import Architecture from "@/components/home/architecture";
import Autoscaling from "@/components/home/autoscaling";
import BuiltBy from "@/components/home/built-by";
import Cta from "@/components/home/cta";
import Hero from "@/components/home/hero";
import OperateWithAgents from "@/components/home/operate-with-agents";
import ScaleYourApp from "@/components/home/scale-your-app";
import UITesting from "@/components/home/ui-testing";
import { HomeSections } from "./HomeSections";
import type { SourceSection } from "./SectionGroup";

/**
 * The home page's sections, named for the website editor.
 *
 * The ids are the sections' own anchors, which the table of contents and the
 * hero's links already scroll to, so an editor move and an in-page link agree
 * on what a section is called. The labels are what the editor lists.
 */
const SOURCE_SECTIONS: SourceSection[] = [
  { id: "hero", label: "Hero", group: "page", content: <Hero /> },
  { id: "operate-with-agents", label: "Operate it with agents", group: "page", content: <OperateWithAgents /> },
  { id: "scale-your-app", label: "Check every app and agent", group: "page", content: <ScaleYourApp /> },
  { id: "ui-testing", label: "Interface checks", group: "page", content: <UITesting /> },
  { id: "architecture", label: "Twin Architecture", group: "page", inToc: true, content: <Architecture /> },
  { id: "autoscaling", label: "Production's Shape", group: "page", inToc: true, content: <Autoscaling /> },
  { id: "built-by", label: "Built in the Open", group: "page", inToc: true, content: <BuiltBy /> },
  { id: "agent-platform", label: "Pricing", group: "page", content: <AgentPlatform /> },
  { id: "cta", label: "Closing call to action", group: "page", content: <Cta /> },
];

export function HomePage() {
  return (
    <SiteLayout overlay>
      <HomeSections source={SOURCE_SECTIONS} />
    </SiteLayout>
  );
}
