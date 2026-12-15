export const STATS = [
  {
    value: "~7,000",
    label: "commits Antifailure ran across in four weeks",
  },
  {
    value: "4 of 4",
    label: "problems from the first monorepo run fixed and released the same day",
  },
  {
    value: "54 days",
    label: "from first pilot to paying customer",
  },
] as const;

export const SPOKESPERSON = {
  name: "Sidhant Goyal",
  role: "CEO, Agentrail",
  photo: "/customers/sidhant-goyal.jpg",
} as const;

export const QUOTE =
  "Antifailure caught migration merge errors between our open source package and our closed source version before they shipped. Once it was set up, it was pretty seamless. Without it, we would be shipping about 25% more errors.";

export const SOURCE_NOTE =
  "The quotation and figures were provided and approved by Sidhant Goyal at Agentrail in December 2026. The commit count is Agentrail's own, and the 25% is his estimate, not a measurement.";

export const NEXT_REQUESTS: [string, string][] = [
  [
    "Databases inside a VPC",
    "Agentrail has not yet confirmed that cloning works for a database inside a VPC.",
  ],
  [
    "GDPR",
    "Required before Agentrail uses Antifailure at larger scale.",
  ],
  [
    "On-premises deployment",
    "Requested for the same reason.",
  ],
];