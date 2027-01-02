import { NextStep } from '@/components/home/stack/sections';
import { NEXT_REQUESTS, QUOTE, SPOKESPERSON, STATS } from '@/components/pages/case-studies/agentrail-facts';
import AgentrailWordmark from '@/components/pages/case-studies/agentrail-wordmark';
import { Board, Fit, Points, Section, StackPage, Top } from '@/components/stack/kit';

const STORY = '/case-studies/agentrail';

/** The founder's words beside the photo, as on the home page. */
export const Said = ({ title = null, quote, children = null }) => (
  <section className="sec said" id="in-their-words">
    <div className="pane face">
      <span>
        <img src={SPOKESPERSON.photo} width={720} height={720} alt={SPOKESPERSON.name} loading="lazy" />
      </span>
    </div>
    <div>
      {title && <h2 className="kicker">{title}</h2>}
      <figure>
        <blockquote>“{quote}”</blockquote>
        <figcaption>
          {SPOKESPERSON.name}, {SPOKESPERSON.role}
        </figcaption>
      </figure>
      {children}
    </div>
  </section>
);

export const Figures = () => (
  <dl className="points">
    {STATS.map(({ value, label }) => (
      <div key={label}>
        <dt>
          <span className="num">{value}</span>
        </dt>
        <dd>{label}</dd>
      </div>
    ))}
  </dl>
);

const CaseStudiesPage = () => (
  <StackPage>
    <Top
      title="What did Antifailure catch?"
      lead="Read what happened at Agentrail, or try a checkout bug on your own computer."
    >
      <Board>
        <div className="two">
          <Fit
            first
            title="Agentrail"
            text="They try their changes on Antifailure first. It caught mistakes between two versions of their product before they shipped."
            shot="caseFound"
            alt="An agent takes one bad block out of a wall of good ones."
            more="Read their story"
            href={STORY}
          />
          <Fit
            first
            title="One click, two orders"
            text="In this local demo, the page says “Order confirmed” either way. Counting the orders reveals the mistake."
            shot="caseShelf"
            alt="An agent beside a shelf of folders. One of them is green."
            more="Try the checkout example"
            href="/case-studies/checkout"
          />
        </div>
      </Board>
    </Top>
    <Said title="Agentrail" quote={QUOTE}>
      <div className="who">
        <p>
          <a href={STORY}>Read their story</a>
        </p>
        <AgentrailWordmark className="h-[22px] w-auto" />
      </div>
    </Said>
    <Section tint id="numbers" title="Agentrail in numbers">
      <Figures />
    </Section>
    <Section
      id="next-requests"
      title="What they asked for next"
      lead="Three requests that are still open."
    >
      <Points items={NEXT_REQUESTS.map(([title, text]) => ({ title, text }))} />
    </Section>
    <NextStep />
  </StackPage>
);

export default CaseStudiesPage;
