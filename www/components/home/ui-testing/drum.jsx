// The database, engraved like the globe further up: rings and nothing else,
// heavier towards the edges, where the light leaves it.
const W = 760;
const RX = W / 2;
const RY = 74;
const arc = (y) => `M0 ${y}A${RX} ${RY} 0 0 0 ${W} ${y}`;

function Disk({ y, h, children }) {
  const n = Math.round(h / 6.2);
  return (
    <g>
      <path className="dr-body" d={`M0 ${y}A${RX} ${RY} 0 0 1 ${W} ${y}V${y + h}A${RX} ${RY} 0 0 1 0 ${y + h}Z`} />
      {Array.from({ length: n }, (_, i) => (
        <path key={i} className="dr-ring" d={arc(y + ((i + 1) * h) / n)} />
      ))}
      <ellipse className="dr-top" cx={RX} cy={y} rx={RX} ry={RY} />
      {[0.82, 0.62, 0.42, 0.22].map((s) => (
        <ellipse key={s} className="dr-groove" cx={RX} cy={y} rx={RX * s} ry={RY * s} />
      ))}
      {children}
    </g>
  );
}

export default function Drum() {
  return (
    <svg className="dr" viewBox="-6 -80 772 830" aria-hidden="true">
      <defs>
        <linearGradient id="dr-shade" x1="0" x2="1" y1="0" y2="0">
          <stop offset="0" stopColor="currentColor" stopOpacity="1" />
          <stop offset=".28" stopColor="currentColor" stopOpacity=".5" />
          <stop offset=".5" stopColor="currentColor" stopOpacity=".28" />
          <stop offset=".78" stopColor="currentColor" stopOpacity=".62" />
          <stop offset="1" stopColor="currentColor" stopOpacity="1" />
        </linearGradient>
      </defs>
      <Disk y={460} h={190} />
      <Disk y={230} h={190} />
      <Disk y={0} h={190}>
        <text x={RX} y={176} textAnchor="middle">
          Postgres
        </text>
      </Disk>
    </svg>
  );
}
