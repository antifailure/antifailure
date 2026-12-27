import { NextStep } from '@/components/home/stack/sections';
import {
  INTRO,
  NEXT_REQUESTS,
  PROFILE,
  QUOTE,
  ROLLOUT,
  SOURCE_NOTE,
  STARTING_POINT,
  WHY_IT_WORKED,
} from '@/components/pages/case-studies/agentrail-facts';
import { Figures, Said } from '@/components/pages/case-studies/case-studies-page';
import { Shot } from '@/components/home/stack/Shot';
import { Board, Cell, Go, Points, Section, StackPage, Top } from '@/components/stack/kit';

const FACTS = [
  ['Industry', PROFILE.industry],
  ['Focus', PROFILE.focus],
  ['Customer since', PROFILE.customerSince],
];

/** A part of the story: what happened on one side, a drawing of it on the other. */
const Told = ({ items, shot, alt }) => (
  <Board>
    <div className="two told">
      <Cell>
        <dl className="tools">
          {items.map(({ title, body }) => (
            <div key={title}>
              <dt>{title}</dt>
              <dd>{body}</dd>
            </div>
          ))}
        </dl>
      </Cell>
      <Cell>
        <Shot name={shot} alt={alt} sizes="(max-width: 860px) 88vw, 700px" />
      </Cell>
    </div>
  </Board>
);

const AgentrailPage = () => (
  <StackPage>
    <Top
      title="How Agentrail tested about 7,000 code changes in four weeks"
      lead={INTRO}
      actions={
        <Go line to="/case-studies">
          All case studies
        </Go>
      }
    >
      <dl className="facts">
        {FACTS.map(([term, value]) => (
          <div key={term}>
            <dt>{term}</dt>
            <dd>{value}</dd>
          </div>
        ))}
        <div>
          <dt>Website</dt>
          <dd>
            <a href={PROFILE.site} target="_blank" rel="noopener">
              {PROFILE.siteLabel}
            </a>
          </dd>
        </div>
      </dl>
    </Top>
    <Said quote={QUOTE} />
    <Section tint id="numbers" title="In numbers">
      <Figures />
    </Section>
    <Section
      id="the-starting-point"
      title="The problem"
      lead="They have two versions of one product that share the same database changes. No test ran the two together."
    >
      <Told items={STARTING_POINT} shot="caseTwo" alt="Two versions of a product, one open and one closed, share the same database." />
    </Section>
    <Section
      tint
      id="why-antifailure-worked"
      title="What Antifailure did"
      lead="It made a copy of the app for each change and tried the database changes there."
    >
      <Told items={WHY_IT_WORKED} shot="caseFound" alt="An agent takes one bad block out of a wall of good ones." />
    </Section>
    <Section
      id="how-the-rollout-went"
      title="How it went"
      lead="From first pilot to paying customer in 54 days."
    >
      <Board>
        <div className="two told">
          <Cell>
            <ol className="story-steps">
              {ROLLOUT.map((step) => (
                <li key={step}>
                  <span>{step}</span>
                </li>
              ))}
            </ol>
            <p className="cell-text">Agentrail said the first setup took longer than it should.</p>
          </Cell>
          <Cell>
            <Shot name="caseRoad" alt="A path with a flag at each step, ending at a check mark." sizes="(max-width: 860px) 88vw, 700px" />
          </Cell>
        </div>
      </Board>
    </Section>
    <Section
      tint
      id="what-agentrail-asked-for-next"
      title="What Agentrail asked for next"
      lead="Agentrail became a paying Antifailure customer on December 14, 2026."
    >
      <Points items={NEXT_REQUESTS.map(([title, text]) => ({ title, text }))} />
      <p className="part-note">{SOURCE_NOTE}</p>
    </Section>
    <NextStep />
  </StackPage>
);

export default AgentrailPage;
