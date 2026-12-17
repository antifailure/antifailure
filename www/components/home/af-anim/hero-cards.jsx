'use client';

import { C, MONO, SANS, clamp, span, useClock } from '@/components/home/af-anim/clock';

/*
 * The five hero cards, drawn live instead of Neon's product footage. Each one
 * is a short story told on its own clock: it plays while its card is active,
 * reports the end so the row can advance, and rests on its finished frame.
 */

const Check = ({ x, y, size = 14, color = C.green }) => (
  <g transform={`translate(${x} ${y})`}>
    <rect width={size} height={size} style={{ fill: color }} />
    <path
      d={`M${size * 0.24} ${size * 0.52}L${size * 0.43} ${size * 0.7}L${size * 0.78} ${size * 0.32}`}
      style={{ stroke: '#fff', fill: 'none' }}
      strokeWidth={size * 0.14}
    />
  </g>
);

const Box = ({ x, y, checked, size = 14 }) =>
  checked ? (
    <Check x={x} y={y} size={size} color={C.ink} />
  ) : (
    <rect x={x + 0.5} y={y + 0.5} width={size - 1} height={size - 1} style={{ fill: 'none', stroke: C.strong }} />
  );

const Text = ({ children, mono = true, size = 16, color = C.ink, weight = 400, ...rest }) => (
  <text style={{ fill: color, fontFamily: mono ? MONO : SANS, fontSize: size, fontWeight: weight }} {...rest}>
    {children}
  </text>
);

/* Database: a migration rehearsed statement by statement, lock wait per column */
const LOCKS = [2, 3, 2, 4, 3, 5, 4, 3, 4, 6, 5, 4, 3, 4, 5, 7, 9, 12, 15, 16, 15, 13, 8, 5];
const Database = ({ t }) => {
  const cols = LOCKS.length;
  const rows = 16;
  const pitch = 22;
  const cell = 18;
  const x0 = 30;
  const y0 = 96;
  const reveal = span(t, 0.3, 4.2) * cols;
  const limit = 10;
  const found = t > 4.6;
  return (
    <>
      <Check x={30} y={34} size={16} color={found ? C.red : C.green} />
      <Text x={56} y={47} size={20}>
        {found ? 'Lock limit exceeded' : 'Rehearsing migration'}
      </Text>
      <Text x={558} y={47} size={16} color={C.mute} textAnchor="end">
        {`stmt ${Math.min(5, 1 + Math.floor(clamp(t / 4.4) * 5))}/5`}
      </Text>
      {Array.from({ length: cols }).map((_, c) =>
        Array.from({ length: rows }).map((__, r) => {
          const level = rows - r;
          const shown = c < reveal;
          const on = shown && level <= LOCKS[c];
          const over = level > limit;
          let fill = C.off;
          if (on) fill = over ? C.red : C.green;
          return (
            <rect
              key={`${c}-${r}`}
              x={x0 + c * pitch}
              y={y0 + r * pitch}
              width={cell}
              height={cell}
              style={{ fill, opacity: on && !over ? 0.55 + (level / rows) * 0.45 : 1 }}
            />
          );
        })
      )}
      <line
        x1={x0 - 6}
        x2={x0 + cols * pitch}
        y1={y0 + (rows - limit) * pitch - 2}
        y2={y0 + (rows - limit) * pitch - 2}
        style={{ stroke: C.red }}
        strokeDasharray="4 4"
      />
      <rect x={x0} y={y0 + (rows - limit) * pitch - 24} width={118} height={18} style={{ fill: C.paper }} />
      <Text x={x0 + 4} y={y0 + (rows - limit) * pitch - 10} size={13} color={C.red}>
        lock limit 2 s
      </Text>
      <rect x={30} y={474} width={528} height={1} style={{ fill: C.line }} />
      <Text x={30} y={506} size={15} color={C.mute}>
        ALTER TABLE orders ALTER total TYPE bigint
      </Text>
      <g style={{ opacity: span(t, 4.6, 0.4) }}>
        <Text x={30} y={538} size={15} color={C.red}>
          rewrites 6.2M rows, holds the lock 91 s
        </Text>
      </g>
    </>
  );
};

/* Agents: an agent signs up the way a person does, then a verdict */
const EMAIL = 'maya@acme.test';
const Agents = ({ t }) => {
  const typed = EMAIL.slice(0, Math.floor(clamp((t - 0.7) / 1.1) * EMAIL.length));
  const dots = Math.floor(clamp((t - 2.2) / 0.5) * 10);
  const path = [
    [470, 380, 0],
    [150, 166, 0.6],
    [150, 166, 2.0],
    [150, 246, 2.2],
    [150, 246, 2.8],
    [300, 318, 3.2],
  ];
  let cx = path[0][0];
  let cy = path[0][1];
  for (let i = 1; i < path.length; i += 1) {
    const [x, y, at] = path[i];
    const [px, py, pat] = path[i - 1];
    const k = span(t, pat, Math.max(0.01, at - pat));
    if (t >= pat) {
      cx = px + (x - px) * k;
      cy = py + (y - py) * k;
    }
  }
  const pressed = t > 3.25 && t < 3.45;
  const done = t > 3.5;
  return (
    <>
      <rect x={20.5} y={20.5} width={549} height={345} style={{ fill: C.paper, stroke: C.line }} />
      <rect x={21} y={21} width={548} height={34} style={{ fill: C.off }} />
      {[0, 1, 2].map((i) => (
        <rect key={i} x={34 + i * 14} y={34} width={8} height={8} style={{ fill: C.strong }} />
      ))}
      <Text x={295} y={43} size={13} color={C.mute} textAnchor="middle">
        twin-pr-1418.local/signup
      </Text>
      {done ? (
        <g style={{ opacity: span(t, 3.5, 0.3) }}>
          <Check x={60} y={118} size={22} />
          <Text x={94} y={136} mono={false} size={24}>
            Welcome, Maya
          </Text>
          <Text x={60} y={176} mono={false} size={16} color={C.mute}>
            Account created on the twin. No email left the network.
          </Text>
        </g>
      ) : (
        <>
          <Text x={60} y={108} mono={false} size={24}>
            Create your account
          </Text>
          <Text x={60} y={146} mono={false} size={14} color={C.mute}>
            Email
          </Text>
          <rect x={60.5} y={154.5} width={470} height={38} style={{ fill: C.paper, stroke: t > 0.6 && t < 2.1 ? C.ink : C.line }} />
          <Text x={72} y={179} size={15}>
            {typed}
          </Text>
          <Text x={60} y={226} mono={false} size={14} color={C.mute}>
            Password
          </Text>
          <rect x={60.5} y={234.5} width={470} height={38} style={{ fill: C.paper, stroke: t > 2.1 && t < 3.0 ? C.ink : C.line }} />
          <Text x={72} y={259} size={15}>
            {'•'.repeat(dots)}
          </Text>
          <rect x={60} y={298} width={470} height={40} style={{ fill: pressed ? C.deep : C.ink }} />
          <Text x={295} y={323} mono={false} size={15} color="#fff" textAnchor="middle">
            Create account
          </Text>
        </>
      )}
      <path
        transform={`translate(${cx} ${cy})`}
        d="M0 0L0 18L5 13.5L8.5 21L11.5 19.6L8 12.4L14.5 12.4Z"
        style={{ fill: C.ink, stroke: C.paper, opacity: done ? 0 : 1 }}
        strokeWidth={1.2}
      />
      <rect x={20} y={384} width={550} height={40} style={{ fill: C.off }} />
      <Text x={36} y={409} size={15}>
        signup.workflow
      </Text>
      <g style={{ opacity: span(t, 3.6, 0.3) }}>
        <Check x={430} y={397} size={14} />
        <Text x={452} y={409} size={15} color={C.deep}>
          pass
        </Text>
        <Text x={554} y={409} size={15} color={C.mute} textAnchor="end">
          3.4 s
        </Text>
      </g>
    </>
  );
};

/* Masking: chunks of the golden rewritten, then the scanner signs it */
const Masking = ({ t }) => {
  const total = 48;
  const done = Math.floor(span(t, 0.4, 3.4) * total);
  const sealed = t > 4.1;
  return (
    <>
      <rect x={30} y={26} width={sealed ? 104 : 96} height={26} style={{ fill: sealed ? C.mint : C.off }} />
      <rect x={40} y={35} width={8} height={8} style={{ fill: sealed ? C.green : C.ink }} />
      <Text x={56} y={44} size={15} color={sealed ? C.deep : C.ink}>
        {sealed ? 'Verified' : 'Masking'}
      </Text>
      <Text x={560} y={44} size={15} color={C.mute} textAnchor="end">
        {`${done}/${total} chunks`}
      </Text>
      {Array.from({ length: total }).map((_, i) => (
        <rect
          key={i}
          x={30 + i * 11}
          y={70}
          width={9}
          height={26}
          style={{ fill: i < done ? C.ink : C.line, opacity: i < done ? 0.35 + 0.65 * ((i % 6) / 6 + 0.4) : 1 }}
        />
      ))}
      <Box x={30} y={124} checked={t > 0.8} />
      <Text x={54} y={136} size={15} color={t > 0.8 ? C.ink : C.mute}>
        Reading the golden...
      </Text>
      <Box x={30} y={158} checked={t > 3.8} />
      <Text x={54} y={170} size={15} color={t > 0.8 ? C.ink : C.mute}>
        Writing masked rows...
      </Text>
      <Text x={30} y={214} size={15} color={C.mute}>
        {t > 2 ? 'user_4821@mask.test' : 'jane.doe@corp.test'}
      </Text>
      <Text x={290} y={214} size={15} color={C.mute}>
        {t > 2.4 ? 'Customer 4821' : 'Jane Doe'}
      </Text>
      <g style={{ opacity: span(t, 4.1, 0.4) }}>
        <rect x={30} y={240} width={530} height={36} style={{ fill: C.mint }} />
        <Check x={42} y={251} size={14} />
        <Text x={66} y={263} size={15} color={C.deep}>
          Scanner: 0 leaks, attestation signed
        </Text>
      </g>
    </>
  );
};

/* Twins: a branch off main becomes a whole twin, then a verdict */
const PARTS = [
  ['postgres', 'masked golden'],
  ['api', 'built from the PR'],
  ['worker', 'built from the PR'],
  ['network', 'sealed, no route out'],
];
const Pill = ({ x, y, label, active = true, icon = true }) => (
  <g transform={`translate(${x} ${y})`}>
    <rect x={-label.length * 5.6 - (icon ? 24 : 14)} y={-17} width={label.length * 11.2 + (icon ? 48 : 28)} height={34} rx={17} style={{ fill: active ? C.mint : C.paper, stroke: active ? C.deep : C.line }} />
    {icon && <rect x={-label.length * 5.6 - 10} y={-5} width={10} height={10} style={{ fill: C.deep }} />}
    <Text x={icon ? 8 : 0} y={6} size={17} color={C.deep} textAnchor="middle">
      {label}
    </Text>
  </g>
);

const Twins = ({ t }) => {
  const grow = span(t, 0.4, 0.8);
  const bx = 150;
  const tx = 400;
  return (
    <>
      {Array.from({ length: 12 }).map((_, i) => (
        <rect key={i} x={20 + i * 50} y={0} width={1} height={680} style={{ fill: C.line, opacity: 0.6 }} />
      ))}
      <rect x={bx - 1} y={70} width={2} height={600} style={{ fill: C.strong }} />
      <Pill x={bx} y={62} label="main" />
      <path
        d={`M${bx} 110 C ${bx} 170, ${tx} 150, ${tx} 210`}
        style={{ fill: 'none', stroke: C.deep, strokeDasharray: 400, strokeDashoffset: 400 * (1 - grow) }}
        strokeWidth={2}
      />
      <g style={{ opacity: span(t, 1.1, 0.3) }}>
        <rect x={tx - 1} y={232} width={2} height={span(t, 1.2, 2.6) * 352} style={{ fill: C.deep }} />
        <Pill x={tx} y={232} label="pr-1418" />
      </g>
      {PARTS.map(([name, note], i) => {
        const at = 1.5 + i * 0.6;
        const y = 300 + i * 78;
        return (
          <g key={name} style={{ opacity: span(t, at, 0.35) }} transform={`translate(0 ${(1 - span(t, at, 0.35)) * 6})`}>
            <rect x={tx - 5} y={y - 5} width={10} height={10} style={{ fill: C.deep }} />
            <rect x={214.5} y={y - 26.5} width={164} height={53} style={{ fill: C.paper, stroke: C.line }} />
            <Text x={228} y={y - 4} size={15}>
              {name}
            </Text>
            <Text x={228} y={y + 15} size={12} color={C.mute}>
              {note}
            </Text>
          </g>
        );
      })}
      <g style={{ opacity: span(t, 4.3, 0.4) }}>
        <rect x={300} y={606} width={200} height={40} style={{ fill: C.mint, stroke: C.deep }} />
        <Check x={316} y={619} size={14} />
        <Text x={340} y={631} size={16} color={C.deep}>
          verdict: pass
        </Text>
      </g>
    </>
  );
};

/* Egress: every outbound call meets the sidecar and gets its host's mode */
const HOSTS = [
  ['POST api.stripe.com/v1/charges', 'emulate', '200', C.deep, C.mint],
  ['POST api.openai.com/v1/chat', 'mock', '200', C.ink, C.off],
  ['POST hooks.slack.com/services', 'block', 'refused', C.red, C.redSoft],
];
const Egress = ({ t }) => (
  <>
    <rect x={392} y={14} width={1} height={192} style={{ fill: C.strong }} />
    <Text x={398} y={30} size={11} color={C.mute}>
      sidecar
    </Text>
    {HOSTS.map(([req, mode, status, color, bg], i) => {
      const at = 0.3 + i * 1.1;
      const go = span(t, at, 0.8);
      const y = 52 + i * 64;
      const hit = t > at + 0.8;
      return (
        <g key={req}>
          <Text x={22} y={y + 5} size={14} color={C.ink} style={{ fill: C.ink, fontFamily: MONO, fontSize: 14, opacity: span(t, at - 0.2, 0.3) }}>
            {req}
          </Text>
          <rect x={290 + go * 96} y={y - 4} width={8} height={8} style={{ fill: color, opacity: go > 0 && !hit ? 1 : 0 }} />
          <g style={{ opacity: hit ? 1 : 0 }}>
            <rect x={408} y={y - 14} width={mode.length * 9 + 20} height={26} style={{ fill: bg }} />
            <Text x={418} y={y + 4} size={14} color={color}>
              {mode}
            </Text>
            <Text x={572} y={y + 4} size={14} color={i === 2 ? C.red : C.mute} textAnchor="end">
              {status}
            </Text>
          </g>
        </g>
      );
    })}
  </>
);

const KINDS = {
  'postgres-database': { Draw: Database, duration: 5.6 },
  authentication: { Draw: Agents, duration: 4.6 },
  compute: { Draw: Masking, duration: 5 },
  storage: { Draw: Twins, duration: 5.2 },
  'ai-gateway': { Draw: Egress, duration: 4.4 },
};

const HeroCard = ({ kind, width, height, isActive, onEnded }) => {
  const { Draw, duration } = KINDS[kind];
  const t = useClock({ active: isActive, duration: duration + 0.8, onEnd: onEnded });
  return (
    <svg
      className="absolute inset-0 h-full w-full"
      viewBox={`0 0 ${width} ${height}`}
      preserveAspectRatio="xMidYMid slice"
      style={{ background: 'var(--af-paper)' }}
      aria-hidden="true"
    >
      <Draw t={t} />
    </svg>
  );
};

export default HeroCard;
