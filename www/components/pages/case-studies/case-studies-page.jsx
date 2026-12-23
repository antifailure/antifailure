import { NextStep } from '@/components/home/stack/sections';
import { NEXT_REQUESTS, QUOTE, SPOKESPERSON, STATS } from '@/components/pages/case-studies/agentrail-facts';
import AgentrailWordmark from '@/components/pages/case-studies/agentrail-wordmark';
import { Points, Section, StackPage, Top } from '@/components/stack/kit';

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
      title="Teams that test the change before it ships"
      lead="How engineering teams use Antifailure on their own repositories, with the numbers they gave us and the problems they ran into along the way."
    />
    <Said title="Why Agentrail tests its migrations before they ship" quote={QUOTE}>
      <div className="who">
        <p>
          <a href={STORY}>Read the Agentrail case study</a>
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
      lead="Databases inside a VPC, GDPR and on-premises deployment. Three open requests, each in the case study."
    >
      <Points items={NEXT_REQUESTS.map(([title, text]) => ({ title, text }))} />
    </Section>
    <NextStep />
  </StackPage>
);

export default CaseStudiesPage;
