'use client';

import { C, MONO, SANS, span, useClock } from '@/components/home/af-anim/clock';
import { STATS } from '@/components/pages/case-studies/agentrail-facts';

// "4 of 4", and the 4 on its own for the side that shipped them, both read
// from the case study's facts rather than typed into the drawing.
const PROBLEMS = STATS[1].value;
const PROBLEM_COUNT = PROBLEMS.split(' of ')[1];

/*
 * Production's shape, two ways. Left, the seeded fixtures a test suite runs
 * against; right, the twin. Tab 0 follows a lock wait as load climbs; tab 1
 * follows the four problems Agentrail's first run found.
 */

const W = 1378;
const H = 300;
const HALF = W / 2;
const BASE = 296;
const LOAD = [
  18, 22, 20, 30, 26, 24, 36, 58, 34, 30, 44, 40, 32, 38, 50, 46, 40, 52, 70, 120, 150, 118, 72, 56, 48,
  60, 54, 44, 50, 66, 88, 62, 50, 42, 56, 48, 40, 46, 38, 34,
];
const LIMIT = 138;

const toPath = (x0, w, values, close) => {
  const step = w / (values.length - 1);
  const pts = values.map((v, i) => `${(x0 + i * step).toFixed(1)} ${(BASE - v).toFixed(1)}`);
  return `M${pts.join(' L')}${close ? ` L${x0 + w} ${BASE} L${x0} ${BASE} Z` : ''}`;
};
const envelope = (values) =>
  values.map((v, i) => {
    const window = values.slice(Math.max(0, i - 1), i + 2);
    return Math.ceil((Math.max(...window) + 14) / 16) * 16;
  });

const Popup = ({ x, y, ok, title, rows, opacity }) => (
  <g transform={`translate(${x} ${y})`} style={{ opacity }}>
    <rect width={262} height={92} style={{ fill: C.paper, stroke: C.line }} />
    <rect x={14} y={16} width={14} height={14} style={{ fill: ok ? C.green : C.red }} />
    {ok ? (
      <path d="M17.4 23.3L20 25.8L24.9 20.5" style={{ stroke: '#fff', fill: 'none' }} strokeWidth={2} />
    ) : (
      <path d="M18 20L24 26M24 20L18 26" style={{ stroke: '#fff' }} strokeWidth={2} />
    )}
    <text x={38} y={28} style={{ fill: C.ink, fontFamily: MONO, fontSize: 14 }}>
      {title}
    </text>
    {rows.map(([k, v, tone], i) => (
      <g key={k}>
        <text x={14} y={58 + i * 22} style={{ fill: C.mute, fontFamily: MONO, fontSize: 13 }}>
          {k}
        </text>
        <text x={248} y={58 + i * 22} textAnchor="end" style={{ fill: tone, fontFamily: MONO, fontSize: 13 }}>
          {v}
        </text>
      </g>
    ))}
  </g>
);

const Caption = ({ x, children }) => (
  <text x={x + 16} y={34} style={{ fill: C.mute, fontFamily: SANS, fontSize: 15 }}>
    {children}
  </text>
);

const INCIDENTS = [6, 15, 24, 33];

const Animation = ({ className, state = 0, half = null }) => {
  const t = useClock({ active: true, duration: 3.2 });
  const draw = span(t, 0, 2.2);
  const pop = span(t, 2.2, 0.5);
  const env = envelope(LOAD);
  const fixture = 70;
  const step = HALF / (LOAD.length - 1);

  return (
    <div className={className} data-cms-skip>
      <svg
        className="size-full"
        viewBox={half === null ? `0 0 ${W} ${H}` : `${half * HALF} 0 ${HALF} ${H}`}
        aria-hidden="true"
      >
        <defs>
          <clipPath id={`af-draw-${half}`}>
            <rect x={0} y={0} width={W * draw} height={H} />
          </clipPath>
          <pattern id={`af-dots-${half}`} width={8} height={8} patternUnits="userSpaceOnUse">
            <rect width={2} height={2} style={{ fill: C.ink, opacity: 0.18 }} />
          </pattern>
        </defs>
        {Array.from({ length: 172 }).map((_, i) => (
          <rect key={i} x={i * 8} y={60} width={1} height={H - 60} style={{ fill: C.line, opacity: 0.8 }} />
        ))}
        <rect x={HALF} y={0} width={1} height={H} style={{ fill: C.strong }} />
        <Caption x={0}>Seeded fixtures</Caption>
        <Caption x={HALF}>Antifailure twin</Caption>

        <g clipPath={`url(#af-draw-${half})`}>
          {state === 0 ? (
            <>
              {/* fixtures: a flat, small database that never sees the spike */}
              <path d={toPath(0, HALF, LOAD, true)} style={{ fill: `url(#af-dots-${half})` }} />
              <path d={toPath(0, HALF, LOAD, false)} style={{ fill: 'none', stroke: C.mute }} strokeWidth={1.4} />
              <rect x={0} y={BASE - fixture} width={HALF} height={1.4} style={{ fill: C.ink }} />
              <clipPath id={`af-over-${half}`}>
                <rect x={0} y={0} width={HALF} height={BASE - LIMIT} />
              </clipPath>
              <path d={toPath(0, HALF, LOAD, true)} clipPath={`url(#af-over-${half})`} style={{ fill: C.red }} />
              <rect x={0} y={BASE - LIMIT} width={HALF} height={1} style={{ fill: C.red, opacity: 0.6 }} />

              {/* twin: production's shape, rehearsed, with headroom */}
              <path d={toPath(HALF, HALF, env, true)} style={{ fill: C.mint }} />
              <path d={toPath(HALF, HALF, env, false)} style={{ fill: 'none', stroke: C.deep }} strokeWidth={1.4} />
              <path d={toPath(HALF, HALF, LOAD, true)} style={{ fill: C.deep, opacity: 0.85 }} />
              <rect x={HALF} y={BASE - LIMIT} width={HALF} height={1} style={{ fill: C.red, opacity: 0.6 }} />
            </>
          ) : (
            <>
              <path d={toPath(0, HALF, LOAD, true)} style={{ fill: `url(#af-dots-${half})` }} />
              <path d={toPath(HALF, HALF, LOAD, true)} style={{ fill: C.mint }} />
              {INCIDENTS.map((i) => (
                <g key={i}>
                  <rect x={i * step - 7} y={BASE - LOAD[i] - 30} width={14} height={14} style={{ fill: C.red }} />
                  <path
                    d={`M${i * step - 3} ${BASE - LOAD[i] - 26}L${i * step + 3} ${BASE - LOAD[i] - 20}M${i * step + 3} ${BASE - LOAD[i] - 26}L${i * step - 3} ${BASE - LOAD[i] - 20}`}
                    style={{ stroke: '#fff' }}
                    strokeWidth={1.8}
                  />
                  <rect x={HALF + i * step - 7} y={BASE - LOAD[i] - 30} width={14} height={14} style={{ fill: C.green }} />
                  <path
                    d={`M${HALF + i * step - 3.6} ${BASE - LOAD[i] - 23}L${HALF + i * step - 1} ${BASE - LOAD[i] - 20.5}L${HALF + i * step + 3.9} ${BASE - LOAD[i] - 25.8}`}
                    style={{ stroke: '#fff', fill: 'none' }}
                    strokeWidth={1.8}
                  />
                </g>
              ))}
            </>
          )}
        </g>

        {state === 0 ? (
          <>
            <Popup
              x={22 * step + 14}
              y={46}
              ok={false}
              title="Lock limit reached"
              rows={[
                ['Lock wait:', '90 s', C.red],
                ['Found:', 'in production', C.ink],
              ]}
              opacity={pop}
            />
            <Popup
              x={HALF + 22 * step + 14}
              y={46}
              ok
              title="Rehearsal passed"
              rows={[
                ['Caught on:', 'the twin', C.deep],
                ['Rows:', "production's", C.ink],
              ]}
              opacity={pop}
            />
          </>
        ) : (
          <>
            <Popup
              x={HALF - 300}
              y={46}
              ok={false}
              title="Shipped to customers"
              rows={[
                ['Problems:', PROBLEM_COUNT, C.red],
                ['Found by:', 'customers', C.ink],
              ]}
              opacity={pop}
            />
            <Popup
              x={W - 300}
              y={46}
              ok
              title="Caught before merge"
              rows={[
                ['Problems:', PROBLEMS, C.deep],
                ['Fixed:', 'the same day', C.ink],
              ]}
              opacity={pop}
            />
          </>
        )}
      </svg>
    </div>
  );
};

export default Animation;
