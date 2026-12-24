export const STATS = [
  {
    value: "~7,000",
    label: "code changes tested in four weeks",
  },
  {
    value: "4 of 4",
    label: "problems from the first run fixed the same day",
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
    "Databases on a private network",
    "Agentrail has not yet confirmed that copying works for a database inside a private cloud network.",
  ],
  [
    "GDPR",
    "Required before Agentrail uses Antifailure at larger scale.",
  ],
  [
    "Running it on their own servers",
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
  "Agentrail analyzes real AI agent traffic and finds where agents fail to use a product. It ships two versions of the same product, one open source and one not, and every database change has to work in both.";

export const STARTING_POINT = [
  {
    title: "Two versions, one set of database changes",
    body: "A database change written for the open source version also has to be right in the closed source one.",
  },
  {
    title: "Nothing ran them together",
    body: "A change that is right in one can still be wrong in the other. A normal test run checks each one alone.",
  },
  {
    title: "A lot of changes",
    body: "Antifailure ran across about 7,000 Agentrail commits in four weeks.",
  },
] as const;

export const WHY_IT_WORKED = [
  {
    title: "Tested on a copy",
    body: "Database changes ran on a temporary copy of the app, away from the real one.",
  },
  {
    title: "Caught before shipping",
    body: "It found errors where the database changes of the two versions did not fit together. They were found on the copy, before the changes shipped.",
  },
  {
    title: "Fixed the same day",
    body: "The first run on Agentrail's full code failed on four problems in Antifailure itself. All four were fixed and released as v1.10.0 the same day, November 20, 2026.",
  },
] as const;

export const ROLLOUT = [
  "Pilot started on October 21, 2026",
  "First run on their full code on November 20, 2026",
  "Four problems reported, fixed and released the same day",
  "Paying customer on December 14, 2026",
] as const;
