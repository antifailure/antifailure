'use client';

import { useEffect, useRef } from 'react';

/** Questions that open in place. The answers are in the HTML whether or not they are open, and a link to one opens it. */
const Questions = ({ items }) => {
  const list = useRef(null);
  useEffect(() => {
    const show = () => {
      const id = decodeURIComponent(window.location.hash.slice(1));
      const target = id && list.current ? [...list.current.children].find((item) => item.id === id) : null;
      if (!target) return;
      target.querySelector('details').open = true;
      target.scrollIntoView({ block: 'start' });
    };
    show();
    window.addEventListener('hashchange', show);
    return () => window.removeEventListener('hashchange', show);
  }, []);
  return (
    <ul className="qa" ref={list}>
      {items.map(({ question, answer, html, id, open = false }) => (
        <li id={id} key={question}>
          <details open={open}>
            <summary>
              <h3>{question}</h3>
            </summary>
            {html ? <div className="qa-answer" dangerouslySetInnerHTML={{ __html: html }} /> : <p className="qa-answer">{answer}</p>}
          </details>
        </li>
      ))}
    </ul>
  );
};

export default Questions;
