import Link from 'next/link';

import { StackMotion } from '@/components/home/stack/StackMotion';
import '@/components/home/stack/stack.css';
import '@/components/stack/kit.css';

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
export const Top = ({ title, lead, actions = null, id = undefined, children = null }) => (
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

/** One cell of a board. An article, because a drawing looks there for the bar it moves. */
export const Cell = ({ mode = '', good = false, title = '', text = '', children = /** @type {import('react').ReactNode} */ (null), ...props }) => (
  <article className="cell" {...props}>
    {mode && <p className={good ? 'mode with' : 'mode'}>{mode}</p>}
    {title && <h3>{title}</h3>}
    {text && <p className="cell-text">{text}</p>}
    {children}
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
