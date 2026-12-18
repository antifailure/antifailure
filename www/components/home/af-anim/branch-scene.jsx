'use client';

import { useEffect, useRef, useState } from 'react';

import { C, MONO, reducedMotion, span } from '@/components/home/af-anim/clock';

/*
 * Section 01, drawn beside the agent chat. The chat drives `state`:
 * 0 main only, 1 two twins branch off, 2 workflows run on both, 3 the failing
 * twin is destroyed and the passing one is pushed to main.
 */

const W = 704;
const H = 878;
const MX = 352;
const LX = 176;
const RX = 528;

const useStateClock = (state) => {
  const [t, setT] = useState(10);
  const startRef = useRef(0);
  useEffect(() => {
    if (reducedMotion()) {
      setT(10);
      return undefined;
    }
    startRef.current = performance.now();
    let raf = 0;
    const tick = (now) => {
      const s = (now - startRef.current) / 1000;
      setT(s);
      if (s < 4) raf = requestAnimationFrame(tick);
    };
    raf = requestAnimationFrame(tick);
    return () => cancelAnimationFrame(raf);
  }, [state]);
  return t;
};

const Label = ({ x, y, text, tone = 'deep', icon = 'db', opacity = 1 }) => {
  const w = text.length * 10.6 + (icon === 'none' ? 32 : 46);
  const tones = {
    deep: [C.mint, C.deep],
    ink: [C.paper, C.ink],
    red: [C.redSoft, C.red],
    mute: [C.paper, C.mute],
  };
  const [bg, fg] = tones[tone];
  return (
    <g transform={`translate(${x - w / 2} ${y - 18})`} style={{ opacity }}>
      <rect width={w} height={36} rx={18} style={{ fill: bg, stroke: fg }} strokeWidth={1.2} />
      {icon === 'db' && (
        <g transform="translate(16 11)" style={{ fill: fg }}>
          <rect width={12} height={3.5} rx={1} />
          <rect y={5} width={12} height={3.5} rx={1} />
          <rect y={10} width={12} height={3.5} rx={1} />
        </g>
      )}
      {icon === 'pass' && (
        <g transform="translate(15 11)">
          <rect width={14} height={14} style={{ fill: fg }} />
          <path d="M3.4 7.3L6 9.8L10.9 4.5" style={{ stroke: bg === C.paper ? '#fff' : C.paper, fill: 'none' }} strokeWidth={2} />
        </g>
      )}
      {icon === 'fail' && (
        <g transform="translate(15 11)">
          <rect width={14} height={14} style={{ fill: fg }} />
          <path d="M4 4L10 10M10 4L4 10" style={{ stroke: '#fff' }} strokeWidth={2} />
        </g>
      )}
      <text x={icon === 'none' ? 16 : 36} y={23.5} style={{ fill: fg, fontFamily: MONO, fontSize: 17 }}>
        {text}
      </text>
    </g>
  );
};

const Stack = ({ x, y, k, dim = 0 }) => (
  <g style={{ opacity: k * (1 - dim * 0.75) }}>
    {['users', 'sessions', 'auth config'].map((name, i) => (
      <g key={name} transform={`translate(${x - 90} ${y + i * 40 + (1 - k) * 8})`}>
        <rect width={180} height={32} style={{ fill: C.paper, stroke: C.line }} />
        <rect x={10} y={12} width={8} height={8} style={{ fill: C.deep }} />
        <text x={28} y={21} style={{ fill: C.ink, fontFamily: MONO, fontSize: 14 }}>
          {name}
        </text>
        <text x={172} y={21} textAnchor="end" style={{ fill: C.mute, fontFamily: MONO, fontSize: 11 }}>
          masked
        </text>
      </g>
    ))}
  </g>
);

const Progress = ({ x, y, k, tone }) => (
  <g transform={`translate(${x - 74} ${y})`}>
    {Array.from({ length: 12 }).map((_, i) => (
      <rect key={i} x={i * 12.5} width={9} height={9} style={{ fill: i < Math.round(k * 12) ? tone : C.line }} />
    ))}
  </g>
);

const BranchScene = ({ state, isMobile }) => {
  const t = useStateClock(state);
  const at = (s, start, len) => (state > s ? 1 : state === s ? span(t, start, len) : 0);

  const split = at(1, 0.1, 1.1);
  const stacks = at(1, 1.1, 0.8);
  const run = at(2, 0, 1.6);
  const results = state > 2 || (state === 2 && t > 1.7);
  const drop = at(3, 0, 0.6);
  const merge = at(3, 0.5, 1);
  const pushed = at(3, 1.4, 0.4);

  const curve = (x) => `M${MX} 190 C ${MX} 250, ${x} 230, ${x} 300`;
  const sceneHeight = isMobile ? 680 : H;
  return (
    <svg className="size-full" viewBox={`0 0 ${W} ${sceneHeight}`} aria-hidden="true" data-cms-skip>
      {Array.from({ length: 17 }).map((_, i) => (
        <rect key={i} x={i * 44} y={0} width={1} height={sceneHeight} style={{ fill: C.line, opacity: 0.7 }} />
      ))}
      <rect x={MX - 1} y={150} width={2} height={sceneHeight - 150} style={{ fill: C.strong }} />
      <Label x={MX} y={120} text="main" />

      {[LX, RX].map((x, i) => {
        const failed = i === 1;
        const dim = failed ? drop : 0;
        return (
          <g key={x}>
            <path
              d={curve(x)}
              style={{ fill: 'none', stroke: C.deep, opacity: 1 - dim * 0.75, strokeDasharray: 260, strokeDashoffset: 260 * (1 - split) }}
              strokeWidth={2}
            />
            <rect
              x={x - 1}
              y={318}
              width={2}
              height={split * (failed ? 380 : 380 - merge * 40)}
              style={{ fill: C.deep, opacity: 1 - dim * 0.75 }}
            />
            <Label x={x} y={318} text={failed ? 'test-social' : 'test-email'} opacity={split * (1 - dim * 0.75)} />
            <Stack x={x} y={372} k={stacks} dim={dim} />
            <g style={{ opacity: run > 0 ? 1 - dim * 0.75 : 0 }}>
              <text x={x} y={530} textAnchor="middle" style={{ fill: C.mute, fontFamily: MONO, fontSize: 13 }}>
                {results ? 'auth workflows' : 'tests running'}
              </text>
              <Progress x={x} y={546} k={run} tone={results && failed ? C.red : C.deep} />
            </g>
            {results && (
              <Label
                x={x}
                y={600}
                text={failed ? 'tests failed' : 'tests passed'}
                tone={failed ? 'red' : 'deep'}
                icon={failed ? 'fail' : 'pass'}
                opacity={failed ? 1 - drop * 0.75 : 1}
              />
            )}
            {failed && drop > 0 && (
              <Label x={x} y={660} text="twin deleted" tone="mute" icon="none" opacity={drop} />
            )}
          </g>
        );
      })}

      <path
        d={`M${LX} 660 C ${LX} 720, ${MX} 700, ${MX} 770`}
        style={{ fill: 'none', stroke: C.deep, strokeDasharray: 240, strokeDashoffset: 240 * (1 - merge) }}
        strokeWidth={2}
      />
      <Label x={MX} y={800} text="pushed to main" tone="ink" icon="pass" opacity={pushed} />
    </svg>
  );
};

export default BranchScene;
