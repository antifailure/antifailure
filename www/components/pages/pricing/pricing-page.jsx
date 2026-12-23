import { NextStep } from '@/components/home/stack/sections';
import { FAQ, FREE_PLAN, PLANS, TABLE, VALUE_METRICS } from '@/components/pages/pricing/data';
import { Go, Points, Section, StackPage, Top } from '@/components/stack/kit';
import Questions from '@/components/stack/questions';

const COLUMNS = ['community', 'team', 'enterprise'];

const Plan = ({ planId, type, badge, title, period, secondary, subtitle, features, button, highlighted }) => (
  <article className="cell plan">
    <h3>
      {type}
      {badge && <small> ({badge.toLowerCase()})</small>}
    </h3>
    <p className="price">{title}</p>
    <p className="per">{period}</p>
    <p className="about-plan">{subtitle}</p>
    {secondary && (
      <p className="yearly">
        {secondary.label}: <b>{secondary.value}</b>. {secondary.hint}.
      </p>
    )}
    <Go line={!highlighted} to={button.url} data-test={`pricing-${planId}-cta`}>
      {button.text}
    </Go>
    {features.map((group) => (
      <div key={group.title}>
        <p className="group">{group.title}</p>
        <ul>
          {group.features.map((feature) => (
            <li dangerouslySetInnerHTML={{ __html: feature }} key={feature} />
          ))}
        </ul>
      </div>
    ))}
  </article>
);

const Value = ({ value }) => {
  if (value === true) return 'Included';
  if (value === false) return <span className="no">Not included</span>;
  return <div dangerouslySetInnerHTML={{ __html: value }} />;
};

/* Rows whose notes the plan cards above already give. A phone leaves these notes out, because three columns squeeze them. */
const NOTED_ABOVE = ['Price', 'Annual contract', 'Usage'];

const Compare = () => (
  <div className="pane">
    <div className="scroller" role="region" aria-label="Compare plans" tabIndex={0}>
      <table className="compare">
        <thead>
          <tr>
            <td />
            {COLUMNS.map((key) => (
              <th key={key} scope="col">
                {TABLE.headings[key].label}
              </th>
            ))}
          </tr>
        </thead>
        <tbody>
          {TABLE.cols.map((row) =>
            typeof row.feature === 'string' ? (
              <tr className="group-row" key={row.feature}>
                <th scope="rowgroup">{row.feature}</th>
                <th colSpan={3} aria-hidden="true" />
              </tr>
            ) : (
              <tr key={row.feature.title} className={NOTED_ABOVE.includes(row.feature.title) ? 'noted-above' : undefined}>
                <th scope="row">
                  {row.feature.title}
                  {row.feature.subtitle && (
                    <small>
                      {row.feature.subtitle.href ? (
                        <a href={row.feature.subtitle.href}>{row.feature.subtitle.text}</a>
                      ) : (
                        row.feature.subtitle
                      )}
                    </small>
                  )}
                </th>
                {COLUMNS.map((key) => (
                  <td key={key}>
                    <Value value={row[key]} />
                  </td>
                ))}
              </tr>
            )
          )}
        </tbody>
      </table>
    </div>
  </div>
);

const PricingPage = () => (
  <StackPage>
    <Top
      title="Antifailure pricing"
      lead="Run the open-source engine for free, or add hosted reporting and coordination for your team."
    >
      <div className="pane">
        <h2 className="sr-only">Antifailure pricing plans</h2>
        <div className="three">
          {PLANS.map((plan) => (
            <Plan {...plan} key={plan.planId} />
          ))}
        </div>
      </div>
      <p className="part-note">
        Community runs on your own compute. Team is billed per organization plus usage. Enterprise pricing is
        indicative; contact us for a quote.
      </p>
    </Top>
    <Section tint id="plans" title="Compare plans">
      <Compare />
    </Section>
    <Section
      id="free-plan"
      title="Included in the free hosted plan"
      lead="The local engine has no quota. These limits apply to free organizations on the control plane, hosted or self-hosted."
    >
      <Points
        items={FREE_PLAN.map(({ label, value, unit, body }) => ({
          title: label,
          text: (
            <>
              <span className="num">
                {value} <small>{unit}</small>
              </span>
              <br />
              {body}
            </>
          ),
        }))}
      />
      <p className="part-note">
        At a limit you cannot create a new environment until capacity is available. Existing environments keep running.
      </p>
    </Section>
    <Section
      tint
      id="usage"
      title="Usage follows your test environments"
      lead="Team is a flat fee per organization plus usage, measured on these dimensions."
    >
      <Points items={VALUE_METRICS.map(([title, text]) => ({ title: title.replace(/\.$/, ''), text }))} />
    </Section>
    <Section className="ask-us" id="faq" title="Your questions, answered">
      <Questions
        items={FAQ.map(({ question, answer, id, initialState }) => ({
          question,
          id,
          html: answer,
          open: initialState === 'open',
        }))}
      />
    </Section>
    <NextStep />
  </StackPage>
);

export default PricingPage;
