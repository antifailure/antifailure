// One icon family: 16px grid, 1.5 stroke, square caps where the logo is square.
const P = {
  overview: "M2.5 2.5h4.5v4.5H2.5zM9 2.5h4.5v4.5H9zM2.5 9h4.5v4.5H2.5zM9 9h4.5v4.5H9z",
  pulls: "M4.5 4.5v7M4.5 4.5a1.5 1.5 0 1 0 0-3 1.5 1.5 0 0 0 0 3zM4.5 14.5a1.5 1.5 0 1 0 0-3 1.5 1.5 0 0 0 0 3zM11.5 11.5a1.5 1.5 0 1 0 0 3 1.5 1.5 0 0 0 0-3zM11.5 11.5V6a2 2 0 0 0-2-2H7.5M9 2.5 7.5 4 9 5.5",
  runs: "M2 4h8M2 8h12M2 12h6M12 3v2M10 11v2",
  watch: "M1.5 8s2.4-4.5 6.5-4.5S14.5 8 14.5 8s-2.4 4.5-6.5 4.5S1.5 8 1.5 8zM8 10a2 2 0 1 0 0-4 2 2 0 0 0 0 4z",
  env: "M2.5 3.5h11v4h-11zM2.5 8.5h11v4h-11zM5 5.5h.01M5 10.5h.01",
  data: "M8 2c3 0 5.5.9 5.5 2s-2.5 2-5.5 2-5.5-.9-5.5-2S5 2 8 2zM2.5 4v8c0 1.1 2.5 2 5.5 2s5.5-.9 5.5-2V4M2.5 8c0 1.1 2.5 2 5.5 2s5.5-.9 5.5-2",
  network: "M8 14.5a6.5 6.5 0 1 0 0-13 6.5 6.5 0 0 0 0 13zM1.5 8h13M8 1.5c1.8 1.8 2.6 4 2.6 6.5S9.8 12.7 8 14.5C6.2 12.7 5.4 10.5 5.4 8S6.2 3.3 8 1.5z",
  migrations: "M3 2.5h7l3 3v8H3zM10 2.5v3h3M5.5 8.5h5M5.5 11h3",
  workflows: "M8 1.5l1.6 3.3 3.6.5-2.6 2.5.6 3.6L8 9.7l-3.2 1.7.6-3.6-2.6-2.5 3.6-.5z",
  agent: "M5.5 6.5h.01M10.5 6.5h.01M3.5 3.5h9v8h-4l-3 2v-2h-2z",
  load: "M1.5 12.5l3.5-4 3 2 5.5-7M10 3.5h3.5V7",
  chaos: "M8.8 1.5 3.5 9h4l-.8 5.5L12.5 7h-4z",
  insights: "M2.5 13.5h11M4.5 11V7M8 11V3.5M11.5 11V8",
  inbox: "M1.5 8.5h3.5l1 2h4l1-2h3.5M3.2 3.5h9.6l1.7 5v4.5h-13V8.5z",
  mcp: "M5.5 2.5v3M10.5 2.5v3M4 5.5h8v2.5a4 4 0 0 1-8 0zM8 12v2.5",
  manifest: "M4.5 2.5h7a1 1 0 0 1 1 1v9a1 1 0 0 1-1 1h-7a1 1 0 0 1-1-1v-9a1 1 0 0 1 1-1zM6 5.5h4M6 8h4M6 10.5h2",
  journal: "M3 2.5h9.5v11H3zM5.5 2.5v11M7.5 5.5h3M7.5 8h3",
  settings: "M8 10a2 2 0 1 0 0-4 2 2 0 0 0 0 4zM13 8a5 5 0 0 0-.1-1l1.4-1.1-1.4-2.4-1.7.6a5 5 0 0 0-1.7-1L9.2 1.5H6.8l-.3 1.6a5 5 0 0 0-1.7 1l-1.7-.6-1.4 2.4L3.1 7a5 5 0 0 0 0 2l-1.4 1.1 1.4 2.4 1.7-.6a5 5 0 0 0 1.7 1l.3 1.6h2.4l.3-1.6a5 5 0 0 0 1.7-1l1.7.6 1.4-2.4L12.9 9c.07-.33.1-.66.1-1z",
  search: "M7 12a5 5 0 1 0 0-10 5 5 0 0 0 0 10zM14 14l-3.5-3.5",
  plus: "M8 3v10M3 8h10",
  chevron: "M6 4l4 4-4 4",
  chevronDown: "M4 6l4 4 4-4",
  back: "M10 4L6 8l4 4",
  check: "M3 8.5l3 3 7-7",
  x: "M4 4l8 8M12 4l-8 8",
  alert: "M8 5.5v3.5M8 11.5h.01M8 1.8l6.5 11.7H1.5z",
  info: "M8 14.5a6.5 6.5 0 1 0 0-13 6.5 6.5 0 0 0 0 13zM8 7.5V11M8 5h.01",
  minus: "M4 8h8",
  copy: "M5.5 5.5h7v7h-7zM3.5 10.5v-7h7",
  external: "M9.5 2.5h4v4M13.5 2.5 7.5 8.5M11.5 9.5v4h-9v-9h4",
  menu: "M2.5 4h11M2.5 8h11M2.5 12h11",
  sun: "M8 11a3 3 0 1 0 0-6 3 3 0 0 0 0 6zM8 1v1.5M8 13.5V15M1 8h1.5M13.5 8H15M3 3l1 1M12 12l1 1M3 13l1-1M12 4l1-1",
  moon: "M13.5 9.5A6 6 0 0 1 6.5 2.5a6 6 0 1 0 7 7z",
  play: "M5 3.5v9l7-4.5z",
  stop: "M4.5 4.5h7v7h-7z",
  refresh: "M13 3v3.5H9.5M3 13V9.5h3.5M12.6 6.5A5 5 0 0 0 3.7 5.4M3.4 9.5a5 5 0 0 0 8.9 1.1",
  lock: "M4 7.5h8v6.5H4zM5.5 7.5V5a2.5 2.5 0 0 1 5 0v2.5",
  key: "M10.5 9a3.5 3.5 0 1 0-3.4-2.6L2 11.5V14h2.5v-1.5H6V11h1.5l1.1-1.1c.6.07.6.1 1.9.1zM11 5h.01",
  users: "M6 7.5a2.5 2.5 0 1 0 0-5 2.5 2.5 0 0 0 0 5zM1.5 14c0-2.5 2-4.5 4.5-4.5s4.5 2 4.5 4.5M11 2.7a2.5 2.5 0 0 1 0 4.6M12.5 9.8c1.2.7 2 2 2 3.7",
  card: "M1.5 4h13v8.5h-13zM1.5 6.5h13M4 10h2",
  shield: "M8 1.5l5.5 2v4.5c0 3.2-2.3 5.6-5.5 6.5-3.2-.9-5.5-3.3-5.5-6.5V3.5z",
  terminal: "M2.5 3h11v10h-11zM5 6.5l2 1.5-2 1.5M8.5 10h2.5",
  mail: "M2 3.5h12v9H2zM2 4l6 5 6-5",
  phone: "M5 1.5h6v13H5zM7.5 12.5h1",
  webhook: "M6 10.5A2.5 2.5 0 1 1 4 6.3l2-3.5M10 3.5a2.5 2.5 0 1 1 1.5 4.5L9.5 11.5M5.5 11h5.5a2.5 2.5 0 1 1-.5 2.4",
  clock: "M8 14.5a6.5 6.5 0 1 0 0-13 6.5 6.5 0 0 0 0 13zM8 4.5V8l2.5 1.5",
  branch: "M4.5 2.5v11M11.5 6.5a1.5 1.5 0 1 0 0-3 1.5 1.5 0 0 0 0 3zM11.5 6.5c0 3-7 2-7 5",
  db: "M8 2c3 0 5.5.9 5.5 2s-2.5 2-5.5 2-5.5-.9-5.5-2S5 2 8 2zM2.5 4v8c0 1.1 2.5 2 5.5 2s5.5-.9 5.5-2V4",
  box: "M8 1.5l6 3v7l-6 3-6-3v-7zM2 4.5l6 3 6-3M8 7.5v7",
  video: "M1.5 4h9v8h-9zM10.5 7l4-2.5v7l-4-2.5z",
  file: "M4 1.5h5l3.5 3.5v9.5H4zM9 1.5V5h3.5",
  filter: "M2 3h12l-4.5 5.5V13l-3 1.5v-6z",
  dots: "M3.5 8h.01M8 8h.01M12.5 8h.01",
  reply: "M6 4L2.5 7.5 6 11M2.5 7.5h7a4 4 0 0 1 4 4v1",
  cursor: "M3 2.5l9.5 4-4 1.5-1.5 4z",
  eye: "M1.5 8s2.4-4.5 6.5-4.5S14.5 8 14.5 8s-2.4 4.5-6.5 4.5S1.5 8 1.5 8zM8 10a2 2 0 1 0 0-4 2 2 0 0 0 0 4z",
  sparkle: "M8 2v12M2 8h12",
  download: "M8 2v8.5M4.5 7 8 10.5 11.5 7M2.5 13.5h11",
};

export function Icon({ name, size = 16, className, style, strokeWidth = 1.5 }) {
  return (
    <svg
      width={size}
      height={size}
      viewBox="0 0 16 16"
      fill="none"
      stroke="currentColor"
      strokeWidth={strokeWidth}
      strokeLinecap="round"
      strokeLinejoin="round"
      className={className}
      style={style}
      aria-hidden="true"
    >
      <path d={P[name] || P.dots} />
    </svg>
  );
}

// The Antifailure mark: four square corners, the frame around a twin.
export function Mark({ size = 18, color = "#33bf00" }) {
  return (
    <svg width={size} height={size} viewBox="0 0 18 18" fill="none" aria-hidden="true">
      <path
        d="M1.8 6.4V1.8H6.4M11.6 1.8H16.2V6.4M16.2 11.6V16.2H11.6M6.4 16.2H1.8V11.6"
        stroke={color}
        strokeWidth="2.1"
        strokeLinecap="square"
      />
    </svg>
  );
}
