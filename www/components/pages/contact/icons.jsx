/* Small line icons for the contact facts list, on an 18px grid. */

export const MailIcon = (props) => (
  <svg viewBox="0 0 18 18" fill="none" xmlns="http://www.w3.org/2000/svg" {...props}>
    <rect x="2" y="3.5" width="14" height="11" rx="1" stroke="currentColor" strokeWidth="1.4" />
    <path d="m2.5 4.5 6.5 5 6.5-5" stroke="currentColor" strokeWidth="1.4" />
  </svg>
);

export const PinIcon = (props) => (
  <svg viewBox="0 0 18 18" fill="none" xmlns="http://www.w3.org/2000/svg" {...props}>
    <path
      d="M9 16s5-4.6 5-8.5A5 5 0 0 0 4 7.5C4 11.4 9 16 9 16Z"
      stroke="currentColor"
      strokeWidth="1.4"
      strokeLinejoin="round"
    />
    <circle cx="9" cy="7.5" r="1.8" stroke="currentColor" strokeWidth="1.4" />
  </svg>
);

export const LockIcon = (props) => (
  <svg viewBox="0 0 18 18" fill="none" xmlns="http://www.w3.org/2000/svg" {...props}>
    <rect x="3.5" y="8" width="11" height="8" rx="1" stroke="currentColor" strokeWidth="1.4" />
    <path d="M6 8V5.5a3 3 0 0 1 6 0V8" stroke="currentColor" strokeWidth="1.4" />
  </svg>
);

export const CheckIcon = (props) => (
  <svg viewBox="0 0 18 18" fill="none" xmlns="http://www.w3.org/2000/svg" {...props}>
    <path d="m4 9.5 3.2 3.2L14 5.5" stroke="currentColor" strokeWidth="1.5" />
  </svg>
);
