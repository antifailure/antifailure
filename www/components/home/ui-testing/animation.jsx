'use client';

import { memo, useEffect, useMemo, useRef, useState } from 'react';

import { clamp, ease, reducedMotion } from '@/components/home/af-anim/clock';

import Drum from './drum';
import { along, board, cable, DEPTH, LINKS, path, PEOPLE, PH, PW } from './scene';
import { PAGES } from './screens';
import './ui-testing.css';

// Where each part of the picture comes to rest, on one line of time.
const RESTS = [2.75, 6.4, 8.6];
const END = 8.6;

// Most of what is drawn, and each changes a few times in ten seconds. Kept
// apart, the pages cost nothing on the frames in between.
const Page = memo(function Page({ id, x, y, out, reached, first }) {
  const { path: url, View, lie, honest } = PAGES[id];
  return (
    <div className={`pg-win ${reached ? 'is-reached' : ''} ${first ? 'is-first' : ''} ${out ? 'is-out' : ''} ${honest ? 'is-honest' : ''}`} style={{ left: x, top: y }}>
      <div className="pg-title">
        <span>{url}</span>
        <i />
      </div>
      <div className="pg-face">
        <View out={out} />
      </div>
      <p className="pg-tag">{out ? lie : first ? 'You changed this' : ''}</p>
    </div>
  );
});
const Database = memo(Drum);

export default function Animation({ part }) {
  const box = useRef(null);
  const [[w, room], setSize] = useState([1096, 720]);
  // The drawn pages say things like "Wrong password". They join once a script
  // runs, so search engines and the plain text copy of this page read only what
  // the section says.
  const [drawn, setDrawn] = useState(false);
  useEffect(() => setDrawn(true), []);
  const [t, setT] = useState(END);
  const at = useRef(null);

  useEffect(() => {
    const read = () => setSize([box.current.clientWidth, box.current.clientHeight]);
    const ro = new ResizeObserver(read);
    ro.observe(box.current);
    return () => ro.disconnect();
  }, []);

  // Scrolling says which part to be at, and the picture goes there at its own
  // pace. Nothing moves in the steps a wheel makes, and a reader who scrolls
  // past two parts sees both, faster.
  useEffect(() => {
    if (part === null) {
      at.current = 0;
      setT(0);
      return undefined;
    }
    const to = RESTS[part];
    if (reducedMotion()) {
      at.current = to;
      setT(to);
      return undefined;
    }
    let raf = 0;
    let last = 0;
    const step = (now) => {
      const dt = Math.min(0.05, last ? (now - last) / 1000 : 0.016);
      last = now;
      const far = to - at.current;
      // The last part never waits for the first two to finish.
      const speed = far < 0 ? 9 : part === 2 && at.current < RESTS[1] ? 22 : far > 4.2 ? 5 : part === 2 ? 3 : 2.3;
      at.current = Math.abs(far) <= dt * speed ? to : at.current + Math.sign(far) * dt * speed;
      setT(at.current);
      if (at.current !== to) raf = requestAnimationFrame(step);
    };
    at.current ??= 0;
    raf = requestAnimationFrame(step);
    return () => cancelAnimationFrame(raf);
  }, [part]);

  const b = board(w < 640 && room > w);
  const wires = useMemo(() => LINKS.map(([from, to]) => ({ from, to, c: cable(b, from, to) })), [b]);
  const wire = (from, to) => {
    const one = wires.find((x) => (x.from === from && x.to === to) || (x.from === to && x.to === from));
    return one.from === from ? one.c : [...one.c].reverse();
  };

  const reach = clamp((t - 0.7) / 2) * 4;
  const people = clamp((t - 2.8) / 3.2);
  const gap = ease((t - 6.4) / 0.6);
  const out = t > 6.7;
  const spread = clamp((t - 6.7) / 1.7);
  // The pages nearest the database go first.
  const dark = (id) => {
    const [x, y] = b.at[id];
    return out && spread > (Math.hypot(b.socket[0] - x - PW / 2, b.socket[1] - y - PH / 2) / Math.hypot(b.w, b.h)) * 0.95;
  };

  const [fx, fy] = b.feed;
  const [sx, sy] = b.socket;
  const px = sx - gap * 210;
  const py = sy + gap * 74;
  const trunk = b.w < 2000 ? `M${fx} ${fy}C${fx} ${fy + 420} ${px - 360} ${py} ${px - 84} ${py}` : `M${fx} ${fy}C${fx + 380} ${fy + 130 + gap * 90} ${px - 420} ${py + 50 + gap * 70} ${px - 84} ${py}`;
  const pad = b.w * 0.03;
  const zoom = Math.min(w / (b.w + pad * 2), room / (b.h + pad * 2));

  return (
    <div className="ut-room" ref={box}>
    <div className={`ut ${out ? 'is-dark' : ''} ${b.w < 2000 ? 'is-tall' : ''}`} style={{ width: (b.w + pad * 2) * zoom, height: (b.h + pad * 2) * zoom }} role="img" aria-label="Ten pages of one app joined to a Postgres database. People move through the pages and four of them get stuck. Then the database is unplugged. Nine pages show something false or nothing at all, and one says it could not load.">
      <div className="ut-board" style={{ width: b.w, height: b.h, transform: `scale(${zoom}) translate(${pad}px, ${pad}px)` }} aria-hidden="true">
        <svg className="ut-wires" width={b.w} height={b.h}>
          {wires.map(({ from, to, c }) => {
            const k = clamp(reach - Math.min(DEPTH[from], DEPTH[to]));
            return (
              <g key={from + to} className={dark(from) && dark(to) ? 'is-dead' : ''}>
                <path className="wr-case" d={path(c)} />
                <path className="wr-core" d={path(c)} />
                <path className="wr-live" d={path(DEPTH[to] < DEPTH[from] ? [...c].reverse() : c)} pathLength="1" style={{ strokeDasharray: `${k} 2`, opacity: k > 0 ? 1 : 0 }} />
              </g>
            );
          })}
          <g className={out ? 'is-dead' : ''}>
            <path className="wr-case is-thick" d={trunk} />
            <path className="wr-core is-thick" d={trunk} />
          </g>
        </svg>

        {drawn && Object.keys(PAGES).map((id) => (
          <Page key={id} id={id} x={b.at[id][0]} y={b.at[id][1]} out={dark(id)} reached={reach > DEPTH[id]} first={id === 'team' && t < 2.8} />
        ))}

        <div className="ut-drum" style={{ left: b.drum[0], top: b.drum[1] }}>
          <Database />
        </div>
        <svg className="ut-plug" width={b.w} height={b.h}>
          <g transform={`translate(${sx} ${sy})`}>
            <path className="so-arm" d="M150 0H300" />
            <rect className="so-box" x="0" y="-92" width="168" height="184" />
            <rect className="so-face" x="14" y="-78" width="140" height="156" />
            <path className="so-hole" d="M0 -34H56M0 34H56" />
          </g>
          <g transform={`translate(${px} ${py})`}>
            <path className="pl-pin" d={gap > 0.02 ? 'M-6 -34H62M-6 34H62' : 'M-6 -34H0M-6 34H0'} />
            <path className="pl-body" d="M-6 -70H-62L-104 -30V30L-62 70H-6Z" />
            <path className="pl-grip" d="M-24 -46V46M-40 -46V46M-56 -46V46" />
          </g>
        </svg>

        {people > 0 && !out && (
          <svg className="ut-people" width={b.w} height={b.h}>
            {PEOPLE.map((one, i) => {
              const legs = one.way.slice(1).map((to, k) => wire(one.way[k], to));
              const at = clamp(people * 1.25 - (i % 4) * 0.06) * legs.length;
              const k = Math.min(legs.length - 1, Math.floor(at));
              const end = at >= legs.length;
              const last = b.at[one.way.at(-1)];
              // Whoever has arrived stands inside the page.
              const [x, y] = end ? [last[0] + 150 + ((i * 173) % (b.w < 2000 ? 260 : 480)), last[1] + 170 + ((i * 97) % 200)] : along(legs[k], ease(at - k));
              const stuck = end && one.stuck;
              return (
                <g key={i} className={`pe ${stuck ? 'is-stuck' : ''}`} style={{ transform: `translate(${x}px, ${y}px)` }}>
                  <path d="M0 0L0 74L20 57L34 90L51 82L37 51L63 50Z" />
                  {stuck && (
                    <foreignObject x="70" y="34" width="700" height="170">
                      <p>{one.stuck}</p>
                    </foreignObject>
                  )}
                </g>
              );
            })}
          </svg>
        )}
      </div>
    </div>
    </div>
  );
}
