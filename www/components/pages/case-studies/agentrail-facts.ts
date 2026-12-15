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

export const COMPANY_FEATURES = [
  {
    title: "The company",
    body:
      "Agentrail analyzes real AI agent traffic and finds where agents fail to use a product. Engineering teams use it to see their product the way an agent does.",
  },
  {
    title: "Two codebases, one set of migrations",
    body:
      "Agentrail ships an open source package and a closed source product that share migrations. Every migration has to merge across both. A change that is correct in one codebase can still be wrong in the other, and nothing in a normal test run puts the two together.",
  },
  {
    title: "What Antifailure caught",
    body:
      "Antifailure builds a disposable copy of the stack for a change and rehearses its migrations there. On Agentrail's repositories it found migration merge errors between the open source package and the closed source product. They were found on the copy, before the changes shipped.",
  },
] as const;