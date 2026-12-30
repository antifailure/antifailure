import { NextStep } from '@/components/home/stack/sections';
import { PROFILE, QUOTE, SOURCE_NOTE } from '@/components/pages/case-studies/agentrail-facts';
import { Figures, Said } from '@/components/pages/case-studies/case-studies-page';
import { Board, Cell, Go, Section, StackPage, Top } from '@/components/stack/kit';
import LINKS from '@/constants/links';
import './customers.css';

/** The companies under "Trusted by" on the home page. */
const CUSTOMERS = [
  {
    name: 'Agentrail',
    logo: '/customers/agentrail-logo.svg',
    size: [197, 32],
    mark: '/customers/agentrail-mark.svg',
    text: 'Finds where AI agents fail to use a product.',
    more: 'Read their story',
    href: LINKS.agentrailCaseStudy,
  },
  {
    name: 'Heedeo',
    logo: '/customers/heedeo-logo.png',
    size: [124, 38],
    mark: '/customers/heedeo-mark.svg',
    text: 'Stops people and AI agents from abusing free trials.',
    more: 'See their website',
    href: 'https://heedeo.com',
  },
];

// One approved quote of three sentences. Each is shown whole, in the order it was said.
const [CAUGHT, ...MORE] = QUOTE.split(/(?<=\.) /);

const CustomersPage = () => (
  <StackPage>
    <Top
      title="Who uses Antifailure."
      lead="The companies that trust it with their changes, and what they say about it."
      actions={
        <>
          <Go to={LINKS.requestDemo}>Book a demo</Go>
          <Go line to={LINKS.agentrailCaseStudy}>
            Read the case study
          </Go>
        </>
      }
    >
      <h2 className="names-head">Trusted by</h2>
      <div className="names">
        {CUSTOMERS.map(({ name, logo, size: [width, height], mark, text, more, href }) => (
          <Board key={name}>
            <img className="peek" src={mark} alt="" />
            <Cell title={<img src={logo} width={width} height={height} alt={name} />} text={text}>
              <p className="more">
                <a href={href}>{more}</a>
              </p>
            </Cell>
          </Board>
        ))}
      </div>
    </Top>
    <Said title="In their own words" quote={CAUGHT}>
      <div className="more-words">
        {MORE.map((words) => (
          <blockquote key={words}>“{words}”</blockquote>
        ))}
      </div>
    </Said>
    <Section tint id="numbers" title="Agentrail in numbers">
      <div className="with-frog">
        <img src="/home/frog-side.svg" width="120" height="92" alt="" />
        <Figures />
      </div>
      <p className="part-note">{SOURCE_NOTE}</p>
    </Section>
    <NextStep />
  </StackPage>
);

export default CustomersPage;
