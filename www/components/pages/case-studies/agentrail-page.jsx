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
import { Go, Points, Section, StackPage, Top } from '@/components/stack/kit';

const FACTS = [
  ['Industry', PROFILE.industry],
  ['Focus', PROFILE.focus],
  ['Customer since', PROFILE.customerSince],
];

const points = (items) => items.map(({ title, body }) => ({ title, text: body }));

const AgentrailPage = () => (
  <StackPage>
    <Top
      title="How Agentrail ran Antifailure across about 7,000 commits in four weeks"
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
      title="The starting point"
      lead="Two codebases share one set of migrations, and nothing in a normal test run puts them together."
    >
      <Points items={points(STARTING_POINT)} />
    </Section>
    <Section
      tint
      id="why-antifailure-worked"
      title="Why Antifailure worked"
      lead="Antifailure builds a temporary copy of the app for each change and runs the migrations there."
    >
      <Points items={points(WHY_IT_WORKED)} />
    </Section>
    <Section
      className="ask-us"
      id="how-the-rollout-went"
      title="How the rollout went"
    >
      <div>
        <p className="part-lead">From first pilot to paying customer in 54 days.</p>
        <ol className="story-steps">
          {ROLLOUT.map((step) => (
            <li key={step}>
              <span>{step}</span>
            </li>
          ))}
        </ol>
        <p className="part-note">Agentrail said the first setup took longer than it should.</p>
      </div>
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
