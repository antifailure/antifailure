import { drawing } from '@/lib/compare';

/** What the other tool does beside what Antifailure does. The drawings are written into the page and stand still. */
const Half = ({ name, says, slug, side, back = undefined, dark = false, children }) => (
  <div className={dark ? 'vs-half dark' : 'vs-half'} style={{ background: back }}>
    <p className="vs-who">
      {children}
      {name}
    </p>
    <p className="vs-does">{says}</p>
    <div className="vs-art" data-cms-skip aria-hidden dangerouslySetInnerHTML={{ __html: drawing(slug, side) }} />
  </div>
);

const Versus = ({ slug, name, icon = '', back, dark = false, them, us }) => (
  <div className="pane vs">
    <Half name={name} says={them} slug={slug} side="them" back={back} dark={dark}>
      {/* eslint-disable-next-line @next/next/no-img-element */}
      {icon && <img src={`/home/tools/${icon}`} width="28" height="28" alt="" />}
    </Half>
    <Half name="Antifailure" says={us} slug={slug} side="us">
      <svg viewBox="0 0 7 7" width="28" height="28" fill="#268a02" aria-hidden>
        <path d="M0 0h3v1H1v2H0zM4 0h3v3H6V1H4zM0 4h1v2h2v1H0zM6 4h1v3H4V6h2z" />
      </svg>
    </Half>
  </div>
);

export default Versus;
