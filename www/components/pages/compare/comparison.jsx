import LINKS from '@/constants/links';
import { NextStep } from '@/components/home/stack/sections';
import { Board, Go, Section, StackPage } from '@/components/stack/kit';
import Versus from './versus';
import './compare.css';

/** The few marks that the texts in content/compare use: links and code. */
const Words = ({ children }) =>
  children.split(/(\[[^\]]+\]\([^)]+\)|`[^`]+`)/).map((part, i) => {
    const link = part.match(/^\[([^\]]+)\]\(([^)]+)\)$/);
    if (link)
      return (
        <a key={i} href={link[2]} {...(link[2].startsWith('http') && { target: '_blank', rel: 'noopener noreferrer' })}>
          {link[1]}
        </a>
      );
    return part.startsWith('`') ? <code key={i}>{part.slice(1, -1)}</code> : part;
  });

const slugOf = (title) => title.toLowerCase().replace(/[^a-z0-9]+/g, '-');

const Table = ({ rows: [head, ...rows] }) => (
  <Board>
    <div className="scroller">
      <table className="compare vs-table">
        <thead>
          <tr>
            <td />
            {head.slice(1).map((name) => (
              <th key={name} scope="col">
                {name}
              </th>
            ))}
          </tr>
        </thead>
        <tbody>
          {rows.map(([name, ...values]) => (
            <tr key={name}>
              <th scope="row">{name}</th>
              {values.map((value, i) => (
                <td key={i} data-name={head[i + 1]}>
                  <Words>{value}</Words>
                </td>
              ))}
            </tr>
          ))}
        </tbody>
      </table>
    </div>
  </Board>
);

const ComparisonPage = ({ tool, comparison: { title, lead, parts, checked } }) => {
  const table = parts.find((part) => part.title === 'Side by side');
  const choices = parts.filter((part) => part.title.startsWith('Choose '));
  const rest = parts.filter((part) => part !== table && !choices.includes(part));
  return (
    <StackPage>
      <section className="ptop vs-top">
        <h1>{title}</h1>
        <Versus {...tool} />
        <div className="say">
          <p>{lead}</p>
          <div className="acts">
            <Go to={LINKS.requestDemo}>Book a demo</Go>
            <Go line to={LINKS.quickstart}>
              Get started
            </Go>
          </div>
        </div>
      </section>
      <Section
        id="side-by-side"
        title="Side by side"
        lead={`We make Antifailure, so check what matters to you. What we say about ${tool.name} comes from its own pages, checked on ${checked}. They are listed below.`}
      >
        <Table rows={table.blocks[0].table} />
      </Section>
      <Section tint id="which-one" title="Which one fits you?">
        <Board>
          <div className="two">
            {choices.map(({ title: name, blocks }) => (
              <article className="cell" key={name}>
                <h3>{name}</h3>
                <ul className="vs-list">
                  {blocks[0].list.map((item) => (
                    <li key={item}>
                      <Words>{item}</Words>
                    </li>
                  ))}
                </ul>
              </article>
            ))}
          </div>
        </Board>
      </Section>
      {rest.map(({ title: name, blocks }) => (
        <Section className="ask-us" key={name} id={slugOf(name)} title={name}>
          <div className="vs-text">
            {blocks.map(({ p }) => (
              <p key={p}>
                <Words>{p}</Words>
              </p>
            ))}
            {name === 'Where this comes from' && (
              <p>
                <a href="/compare">See all comparisons</a>
              </p>
            )}
          </div>
        </Section>
      ))}
      <NextStep />
    </StackPage>
  );
};

export default ComparisonPage;
