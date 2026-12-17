/* Line icons for the GitHub routes, drawn on the source design's 52px card icon grid. */

export const IssueIcon = (props) => (
  <svg viewBox="0 0 52 52" fill="none" xmlns="http://www.w3.org/2000/svg" {...props}>
    <circle cx="26" cy="26" r="19" stroke="currentColor" strokeWidth="2.5" />
    <circle cx="26" cy="26" r="4.5" fill="currentColor" />
  </svg>
);

export const DiscussionIcon = (props) => (
  <svg viewBox="0 0 52 52" fill="none" xmlns="http://www.w3.org/2000/svg" {...props}>
    <path
      d="M8 11.5C8 9.567 9.567 8 11.5 8h21C34.433 8 36 9.567 36 11.5v13c0 1.933-1.567 3.5-3.5 3.5H19l-7 6v-6h-.5C9.567 28 8 26.433 8 24.5v-13Z"
      stroke="currentColor"
      strokeWidth="2.5"
      strokeLinejoin="round"
    />
    <path
      d="M41 19h.5c1.933 0 3.5 1.567 3.5 3.5v13c0 1.933-1.567 3.5-3.5 3.5H41v6l-7-6H23.5c-1.933 0-3.5-1.567-3.5-3.5V33"
      stroke="currentColor"
      strokeWidth="2.5"
      strokeLinejoin="round"
    />
  </svg>
);

export const ShieldIcon = (props) => (
  <svg viewBox="0 0 52 52" fill="none" xmlns="http://www.w3.org/2000/svg" {...props}>
    <path
      d="M26 6 9 12.5v12.2C9 35.4 16.3 43.4 26 46c9.7-2.6 17-10.6 17-21.3V12.5L26 6Z"
      stroke="currentColor"
      strokeWidth="2.5"
      strokeLinejoin="round"
    />
    <path d="m18.5 26 5.2 5.2 9.8-10.4" stroke="currentColor" strokeWidth="2.5" />
  </svg>
);

export const CalendarIcon = (props) => (
  <svg viewBox="0 0 52 52" fill="none" xmlns="http://www.w3.org/2000/svg" {...props}>
    <rect x="8" y="11" width="36" height="33" rx="3" stroke="currentColor" strokeWidth="2.5" />
    <path d="M8 20h36M17 6v9M35 6v9" stroke="currentColor" strokeWidth="2.5" />
    <rect x="15" y="27" width="6" height="6" rx="1" fill="currentColor" />
  </svg>
);
