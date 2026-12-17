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
// The body of the case study. These were written inline in the old page
// component; they live here now so the page, the hub and anything else that
// tells this story read the same approved sentences.
export const PROFILE = {
  industry: "AI agent analytics",
  focus: "Finding where AI agents fail to use a product",
  customerSince: "October 2026",
  site: "https://www.agentrail.co",
  siteLabel: "agentrail.co",
} as const;

export const INTRO =
  "Agentrail analyzes real AI agent traffic and finds where agents fail to use a product. It ships an open source package and a closed source version of the same product, joined by an injector module, and every migration has to merge across both.";

export const STARTING_POINT = [
  {
    title: "Two codebases, one set of migrations",
    body: "A migration written for the open source package also has to be correct in the closed source version.",
  },
  {
    title: "Nothing ran them together",
    body: "A change that is correct in one codebase can still be wrong in the other. A normal test run checks each one alone.",
  },
  {
    title: "Volume",
    body: "Antifailure ran across about 7,000 Agentrail commits in four weeks.",
  },
] as const;

export const WHY_IT_WORKED = [
  {
    title: "Rehearsed on a copy",
    body: "Migrations ran against a disposable copy of the stack, not against production.",
  },
  {
    title: "Caught before shipping",
    body: "It found migration merge errors between the open source package and the closed source version. They were found on the copy, before the changes shipped.",
  },
  {
    title: "Fixed the same day",
    body: "The first run on Agentrail's pnpm monorepo failed on four problems in Antifailure itself. All four were fixed and released as v1.10.0 the same day, November 20, 2026.",
  },
] as const;

export const ROLLOUT = [
  "Pilot started on October 21, 2026",
  "First run on the pnpm monorepo on November 20, 2026",
  "Four problems reported, fixed and released the same day",
  "Paying customer on December 14, 2026",
] as const;
