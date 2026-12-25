import LINKS from "@/constants/links";
import { pageMetadata } from "@/lib/seo";
import { PageJsonLd } from "@/lib/jsonld";
import { REPO_URL } from "@/lib/site";
import { SiteLayout } from "@/components/layout/SiteLayout";
import { NextStep } from "@/components/home/stack/sections";
import { STATS } from "@/components/pages/case-studies/agentrail-facts";
import { Board, Fit, Go, Points, Section, StackPage, Top } from "@/components/stack/kit";

export const metadata = pageMetadata("/about");

// Agentrail's own figure, read from the case study's facts file so it cannot
// drift from the page that publishes it. It is the only number here.
const [COMMITS] = STATS;

export default function Page() {
  return (
    <SiteLayout overlay={false}>
      <PageJsonLd path="/about" />
      <StackPage>
        <Top
          title="We find the bug before your customers do."
          lead="Software breaks in ways nobody planned for. Antifailure tries every change on a copy of your app, so it breaks there and not in front of people."
          actions={
            <>
              <Go to={LINKS.requestDemo}>Book a demo</Go>
              <Go line to="/product">
                See how it works
              </Go>
            </>
          }
        >
          <Board>
            <div className="two">
              <Fit
                first
                title="Why it exists."
                text="A change can pass every test and still fail when real people, real data and real traffic meet it."
                shot="aboutBridge"
                alt="An agent stops a crowd in front of a bridge with a hole in the middle."
              />
              <Fit
                first
                title="Who uses it."
                text={`Agentrail ran it on ${COMMITS.value.replace("~", "about ")} code changes in four weeks. It caught mistakes before they shipped.`}
                shot="aboutTrain"
                alt="A green train pulls wagons of code changes. One of them is marked with a cross."
                more="Read their story"
                href={LINKS.agentrailCaseStudy}
              />
            </div>
          </Board>
        </Top>
        <Section
          tint
          id="open"
          title="You do not have to take our word for it."
          lead="A tool that touches your data should be easy to check."
        >
          <Board>
            <div className="two">
              <Fit
                title="Read the code."
                text="All of it is public. You can see how names are replaced, how calls are blocked and how the copy is deleted."
                shot="aboutBox"
                alt="An open box, so everybody can see what is inside."
                more="See it on GitHub"
                href={REPO_URL}
              />
              <Fit
                title="See what we missed."
                text="Every report lists what was tested and what was not. We publish what works today and what does not yet."
                shot="aboutFloor"
                alt="A floor of green tiles. The few that were not checked are white and have a flag."
                more="See what works today"
                href={`${REPO_URL}/blob/main/docs/plan/STATUS.md`}
              />
            </div>
          </Board>
          <Points
            items={[
              {
                title: "Free to use",
                text: (
                  <>
                    The main product is open source under the MIT license. The features for large companies have{" "}
                    <a href={`${REPO_URL}/blob/main/ee/LICENSE.md`}>their own license</a>.
                  </>
                ),
              },
              {
                title: "Talk to us",
                text: (
                  <>
                    Ask a question or tell us what is missing. <a href="/contact">Contact us</a>
                  </>
                ),
              },
              {
                title: "Work with us",
                text: (
                  <>
                    We are looking for two people to build this with us. <a href="/careers">See the roles</a>
                  </>
                ),
              },
            ]}
          />
        </Section>
        <NextStep />
      </StackPage>
    </SiteLayout>
  );
}
