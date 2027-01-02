import { pageMetadata } from "@/lib/seo";
import { PageJsonLd } from "@/lib/jsonld";
import { REPO_URL } from "@/lib/site";
import { SiteLayout } from "@/components/layout/SiteLayout";
import ApplicationForm from "@/components/pages/careers/application-form";
import { ApplicationRemoval } from "@/components/pages/careers/application-removal";
import { Ask, Board, Cell, Go, Section, StackPage, Top } from "@/components/stack/kit";
import { Shot } from "@/components/home/stack/Shot";

export const metadata = pageMetadata("/careers");

/**
 * The hiring page, and the reason the compensation is above the roles.
 *
 * A careers page that describes the work first and the terms last wastes the
 * time of everybody it does not suit, and this one has terms that decide it for
 * most readers: there is no salary for either role currently. Somebody who
 * needs a salary should be able to learn that in the first screen and close the
 * tab, without reading two role descriptions to find out. So the terms band
 * sits directly under the hero, before either role, and the acknowledgment on
 * the form repeats the same two numbers rather than a summary of them.
 *
 * WHAT THIS PAGE MAY NOT SAY. The equity ranges and the absence of salary are
 * the whole of the offer that exists. There is deliberately no date when salary
 * begins, no vesting schedule, no funding claim, no location, no benefit list
 * and no traction number anywhere on it, because none of those has been
 * decided, and a careers page is the worst place to imply one that has not: a
 * candidate reads an implication as an offer and arrives believing it.
 *
 * THE TWO ROLE ANCHORS ARE REAL CONTROLS. "Apply for this role" points at
 * `#apply-founding_engineer` or `#apply-founding_growth`, which is the id of
 * that role's radio inside the form below. The fragment scrolls the form into
 * view AND moves focus onto the control the link named, and ApplicationForm
 * reads the same fragment to select it, so following the link leaves the reader
 * with the role chosen rather than at a form that has forgotten which link they
 * clicked. That is why those two ids are fixed strings rather than `useId`
 * values: they are addressed from another component, which a generated id
 * cannot be.
 */

const ROLES = [
  {
    id: "founding_engineer",
    title: "Founding engineer",
    equity: "0.5% to 2%",
    shot: "carBuild",
    work: "Build the product that copies an app and tries a change on it. You own a part of it, from the first idea to the customer using it.",
    proof:
      "Show us something you built, a hard problem you solved, or something you made reliable. Public code is welcome and not required.",
  },
  {
    id: "founding_growth",
    title: "Founding growth",
    equity: "0.25% to 2%",
    shot: "carGrow",
    work: "Help people find Antifailure, understand it and get something useful out of it. You own what we try, and you talk to the people behind the numbers.",
    proof:
      "Show us something you helped people discover or use. Say what you tried, what changed, and what you learned when it did not work.",
  },
] as const;

export default function Page() {
  return (
    <SiteLayout overlay={false}>
      <PageJsonLd path="/careers" />
      <StackPage>
        <Top
          title="Help teams ship without fear."
          lead="We are looking for two people to build Antifailure with us. Both roles offer equity. Neither pays a salary right now."
          actions={
            <>
              <Go to="#apply">Apply to join</Go>
              <Go line to={REPO_URL}>
                Read our code first
              </Go>
            </>
          }
        >
          {/* Above both roles, deliberately. See the note above. */}
          <Board>
            <div className="three">
              {ROLES.map(({ id, title, equity }) => (
                <Cell key={id} mode={title} title={`${equity} equity`} text="No salary right now." />
              ))}
              <Cell
                mode="Not decided yet"
                title="We will talk first"
                text="When salary starts, how equity is earned over time, where you work, and benefits. We go through these before you decide."
              />
            </div>
          </Board>
        </Top>
        <Section
          tint
          id="roles"
          title="Two roles. Room to own your work."
          lead="Your equity will be agreed within the range shown for the role."
        >
          <Board>
            <div className="two roles">
              {ROLES.map(({ id, title, shot, work, proof }) => (
                <Cell key={id} title={title} text={work}>
                  <p className="cell-text">{proof}</p>
                  <Shot name={shot} sizes="(max-width: 860px) 88vw, 520px" />
                  {/* Points at the role's own radio in the form below, which the form then selects from the fragment. */}
                  <p className="acts">
                    <Go to={`#apply-${id}`}>Apply for this role</Go>
                  </p>
                </Cell>
              ))}
            </div>
          </Board>
        </Section>
        <Ask
          id="apply"
          title="Show us your work."
          lead="A few sentences are enough. You don’t need an account or a resume. Leave out passwords, confidential work and private details we haven’t asked for."
          form={<ApplicationForm />}
        >
          <dl className="ask-list">
            <div>
              <dt>Who can read my application?</dt>
              <dd>Only staff with permission to read applications. We can’t promise to review every application.</dd>
            </div>
            <div>
              <dt>When do you delete it?</dt>
              <dd>
                We delete it during the next cleanup after 180 days, even if it’s unread. <ApplicationRemoval />{" "}
                See our <a href="/privacy">privacy policy</a> for details about backups.
              </dd>
            </div>
            <div>
              <dt>How it is built</dt>
              <dd>
                Curious first? <a href="/product">See how the parts fit together</a>.
              </dd>
            </div>
          </dl>
          <Shot name="secLetter" className="ask-shot" sizes="(max-width: 860px) 1px, 460px" />
        </Ask>
      </StackPage>
    </SiteLayout>
  );
}
