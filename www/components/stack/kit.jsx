import Link from 'next/link';

import { Shot } from '@/components/home/stack/Shot';
import { StackMotion } from '@/components/home/stack/StackMotion';
import '@/components/home/stack/stack.css';
import '@/components/stack/kit.css';
import '@/components/pages/request-demo/demo.css';

/*
 * The home page's look for the other pages. Colors, type, panes, buttons and
 * the band between two sections come from the home page's own stylesheet, so
 * a change there changes these pages too. kit.css adds only what the home page
 * has no use for: tables, questions, steps and long text.
 */

export const StackPage = ({ children }) => (
  <div className="hm in">
    {children}
    <StackMotion />
  </div>
);

export const Go = ({ to, line = false, children, ...props }) =>
  to.startsWith('/') && !to.startsWith('/docs') ? (
    <Link className={line ? 'go line' : 'go'} prefetch={false} href={to} {...props}>
      {children}
    </Link>
  ) : (
    <a className={line ? 'go line' : 'go'} href={to} {...props}>
      {children}
    </a>
  );

/** The first screen of a page: what it is about, one sentence and what to do. */
export const Top = ({ title, lead, actions = /** @type {import('react').ReactNode} */ (null), id = /** @type {string | undefined} */ (undefined), children = /** @type {import('react').ReactNode} */ (null) }) => (
  <section className="ptop">
    <div className="ptop-head">
      <h1 id={id}>{title}</h1>
      <div className="say">
        <p>{lead}</p>
        {actions && <div className="acts">{actions}</div>}
      </div>
    </div>
    {children}
  </section>
);

export const Section = ({ id, title, lead = /** @type {import('react').ReactNode} */ (null), tint = false, className = '', children, ...props }) => (
  <section className={`sec part ${tint ? 'tint ' : ''}${className}`} id={id} {...props}>
    <div className="part-head">
      <h2>{title}</h2>
      {lead && <p>{lead}</p>}
    </div>
    {children}
  </section>
);

export const Board = ({ children }) => <div className="pane board">{children}</div>;

/** One cell of a board. An article, because a drawing looks there for the bar it moves. `tone` colors the bar: with, stop or open. */
export const Cell = ({ mode = '', tone = '', title = '', text = '', children = /** @type {import('react').ReactNode} */ (null), ...props }) => (
  <article className="cell" {...props}>
    {mode && <p className={tone ? `mode ${tone}` : 'mode'}>{mode}</p>}
    {title && <h3>{title}</h3>}
    {text && <p className="cell-text">{text}</p>}
    {children}
  </article>
);

/** One cell of a board with its drawing beside the text, as on the home page. */
export const Fit = ({ id = /** @type {string | undefined} */ (undefined), title, text, shot, alt = '', more = '', href = '', first = false }) => (
  <article className="cell fit" id={id}>
    <div>
      <h3>{title}</h3>
      <p className="cell-text">{text}</p>
      {more && (
        <p className="more">
          <a href={href}>{more}</a>
        </p>
      )}
    </div>
    <Shot name={shot} alt={alt} first={first} sizes="(max-width: 860px) 88vw, 460px" />
  </article>
);

/** Rows of a name and what it is. */
export const Spec = ({ rows }) => (
  <ul className="spec">
    {rows.map(([name, value]) => (
      <li key={name}>
        <b>{name}</b>
        <span>{value}</span>
      </li>
    ))}
  </ul>
);

/** A drawing of the app and its copy; motion.js fills it. */
export const Picture = ({ name }) => <div className="fig" data-pic={name} data-cms-skip aria-hidden="true" />;

export const PauseMotion = () => (
  <button className="calm" type="button" data-calm-toggle data-cms-skip>
    Pause motion
  </button>
);

export const Points = ({ items }) => (
  <dl className="points">
    {items.map(({ title, text }) => (
      <div key={title}>
        <dt>{title}</dt>
        <dd>{text}</dd>
      </div>
    ))}
  </dl>
);

/** Words on one side and a form on the other, as on the demo page. The form brings its own fields. */
export const Ask = ({ id = /** @type {string | undefined} */ (undefined), first = false, title, lead, children, form }) => {
  const Heading = first ? 'h1' : 'h2';
  return (
    <section className="demo ask" id={id}>
      <div className="demo-words">
        <Heading>{title}</Heading>
        <p className="lead">{lead}</p>
        {children}
      </div>
      <div className="demo-form">{form}</div>
    </section>
  );
};
