'use client';

import { useEffect, useState } from 'react';
import useInView from '@/hooks/use-in-view';

import { C, MONO, SANS, reducedMotion } from '@/components/home/af-anim/clock';

/*
 * The twin architecture: a pull request becomes a twin, the twin's database is
 * branched from a masked and attested golden, its network has no route out,
 * and everything it creates is journaled so teardown leaves nothing behind.
 * Packets run along the edges while the callouts step through the four
 * guarantees, once. On the last one the packets stop and the scene rests.
 * Both used to repeat for as long as the diagram was on screen.
 */

const STEP_MS = 3200;
const PACKET_S = 2.4;
const W = 1184;
const H = 529;

const CALLOUTS = [
  { key: 'pr', title: 'ONE TWIN PER PR', lines: ['Built from the branch', 'Destroyed after the verdict'], x: 40, y: 130 },
  { key: 'golden', title: 'MASKED, THEN PROVED', lines: ['Rules compiled to SQL', 'Scanner signs the result'], x: 914, y: 0 },
  { key: 'net', title: 'NO ROUTE OUT', lines: ['Sidecar owns DNS', 'Live keys refused'], x: 40, y: 318 },
  { key: 'journal', title: 'JOURNALED TEARDOWN', lines: ['Written before creation', 'Leaks fail the build'], x: 40, y: 412 },
];

// As many packet trips as fit in the one pass through the callouts.
const PACKET_TRIPS = Math.floor(((CALLOUTS.length - 1) * STEP_MS) / 1000 / PACKET_S);

const EDGES = [
  { id: 'build', d: 'M214 264 H 300', key: 'pr' },
  { id: 'restore', d: 'M760 170 H 640', key: 'golden' },
  { id: 'scan', d: 'M952 222 V 260', key: 'golden' },
  { id: 'egress', d: 'M640 380 H 700', key: 'net' },
  { id: 'journal', d: 'M640 430 C 700 430, 700 455, 760 455', key: 'journal' },
];

const Box = ({ x, y, w, h, title, sub, active, tone = 'paper' }) => (
  <g>
    <rect
      x={x + 0.5}
      y={y + 0.5}
      width={w}
      height={h}
      style={{
        fill: tone === 'mint' ? '#cfe6db' : C.paper,
        stroke: active ? C.deep : '#9fb5ab',
        transition: 'stroke 300ms',
      }}
      strokeWidth={active ? 1.6 : 1}
    />
    <text x={x + w / 2} y={y + h / 2 - (sub ? 4 : -6)} textAnchor="middle" style={{ fill: C.ink, fontFamily: SANS, fontSize: 17 }}>
      {title}
    </text>
    {sub && (
      <text x={x + w / 2} y={y + h / 2 + 18} textAnchor="middle" style={{ fill: '#61646b', fontFamily: MONO, fontSize: 13 }}>
        {sub}
      </text>
    )}
  </g>
);

const Frame = ({ x, y, w, h, label }) => (
  <g>
    <rect x={x + 0.5} y={y + 0.5} width={w} height={h} style={{ fill: 'rgba(255,255,255,0.55)', stroke: '#9fb5ab' }} strokeDasharray="5 4" />
    <text x={x + 18} y={y + 30} style={{ fill: C.ink, fontFamily: SANS, fontSize: 17 }}>
      {label}
    </text>
  </g>
);

const Packet = ({ d, delay, run }) => (
  <rect width={8} height={8} x={-4} y={-4} style={{ fill: C.deep, opacity: run ? 1 : 0 }}>
    {run && (
      <animateMotion
        dur={`${PACKET_S}s`}
        begin={`${delay}s`}
        repeatCount={PACKET_TRIPS}
        path={d}
      />
    )}
  </rect>
);

const ArchitectureScene = () => {
  const { ref, inView } = useInView({ threshold: 0.2 });
  const [step, setStep] = useState(0);
  const still = typeof window !== 'undefined' && reducedMotion();

  useEffect(() => {
    if (!inView || still || step >= CALLOUTS.length - 1) return undefined;
    const id = setTimeout(() => setStep((s) => s + 1), STEP_MS);
    return () => clearTimeout(id);
  }, [inView, still, step]);

  const active = CALLOUTS[step];
  const run = inView && !still && step < CALLOUTS.length - 1;

  return (
    <div ref={ref} className="relative aspect-[1184/529] w-full" data-cms-skip>
      <svg className="absolute inset-0 size-full" viewBox={`0 0 ${W} ${H}`} aria-hidden="true">
        {Array.from({ length: 74 }).map((_, i) => (
          <rect key={i} x={i * 16} y={0} width={1} height={H} style={{ fill: '#cfe0d8', opacity: 0.6 }} />
        ))}

        <Box x={40} y={240} w={174} h={48} title="Your pull request" active={active.key === 'pr'} />

        <Frame x={300} y={86} w={340} h={410} label="Twin" />
        <Box x={324} y={136} w={292} h={110} title="Postgres" sub="branched, masked" tone="mint" active={active.key === 'golden'} />
        <Box x={324} y={262} w={292} h={84} title="Services" sub="built from the PR" tone="mint" active={active.key === 'pr'} />
        <Box x={324} y={360} w={292} h={56} title="Network" sub="" tone="mint" active={active.key === 'net'} />
        <text x={470} y={446} textAnchor="middle" style={{ fill: '#61646b', fontFamily: MONO, fontSize: 13 }}>
          sealed, egress per host
        </text>

        <Frame x={760} y={86} w={384} h={300} label="Golden" />
        <Box x={784} y={136} w={336} h={86} title="Masking" sub="rules compiled to SQL" tone="mint" active={active.key === 'golden'} />
        <Box x={784} y={262} w={336} h={96} title="Scanner" sub="attestation, signed" tone="mint" active={active.key === 'golden'} />
        <Box x={760} y={420} w={384} h={76} title="Journal" sub="teardown log" active={active.key === 'journal'} />

        <g transform="translate(700 362)">
          <rect width={44} height={36} style={{ fill: C.paper, stroke: C.red }} />
          <path d="M14 10L30 26M30 10L14 26" style={{ stroke: C.red }} strokeWidth={2} />
        </g>
        <text x={722} y={414} textAnchor="middle" style={{ fill: C.red, fontFamily: MONO, fontSize: 12 }}>
          vendors
        </text>

        {EDGES.map((e, i) => (
          <g key={e.id}>
            <path d={e.d} style={{ fill: 'none', stroke: active.key === e.key ? C.deep : C.ink }} strokeWidth={1.2} />
            {e.id !== 'egress' && <Packet d={e.d} delay={i * 0.45} run={run} />}
          </g>
        ))}
        <text x={242} y={254} style={{ fill: '#61646b', fontFamily: MONO, fontSize: 12 }}>
          build
        </text>
        <text x={668} y={160} style={{ fill: '#61646b', fontFamily: MONO, fontSize: 12 }}>
          branch
        </text>

        {CALLOUTS.map((c) => (
          <g key={c.key} style={{ opacity: c.key === active.key ? 1 : 0, transition: 'opacity 400ms' }}>
            <rect x={c.x} y={c.y} width={230} height={80} style={{ fill: C.ink }} />
            <text x={c.x + 14} y={c.y + 26} style={{ fill: '#fff', fontFamily: MONO, fontSize: 14 }}>
              {c.title}
            </text>
            {c.lines.map((line, i) => (
              <text key={line} x={c.x + 14} y={c.y + 50 + i * 20} style={{ fill: '#c9cbcf', fontFamily: MONO, fontSize: 13 }}>
                {line}
              </text>
            ))}
          </g>
        ))}
      </svg>
    </div>
  );
};

export default ArchitectureScene;
