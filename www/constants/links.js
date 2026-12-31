const SITE = 'https://antifailure.dev';
const GITHUB = 'https://github.com/antifailure/antifailure';

const LINKS = {

  signup: '/signup',
  login: '/signin',
  github: GITHUB,
  githubIssues: `${GITHUB}/issues`,
  docs: `${SITE}/docs`,
  docsHome: `${SITE}/docs`,
  quickstart: `${SITE}/docs/getting-started/quickstart`,
  mcp: `${SITE}/docs/reference/mcp`,
  pricing: '/#cost',
  product: '/product',
  architecture: '/product',
  blog: '/blog',
  changelog: '/changelog',
  customers: '/customers',
  caseStudies: '/case-studies',
  agentrailCaseStudy: '/case-studies/agentrail',
  aboutUs: '/about',
  careers: '/careers',
  contactSales: '/contact',
  requestDemo: '/request-demo',
  status: 'https://antifailure.github.io/antifailure/',
  privacy: '/privacy',
  websiteTerms: '/terms',
  platformTerms: '/terms',
  acceptableUse: '/acceptable-use',
  developerPolicy: '/developer-policy',
  useCases: '/solutions',
  security: '/security',
  license: `${GITHUB}/blob/main/LICENSING.md`,
  codeOfConduct: `${GITHUB}/blob/main/CODE_OF_CONDUCT.md`,
  contributing: `${GITHUB}/blob/main/CONTRIBUTING.md`,
  thirdParty: `${GITHUB}/blob/main/THIRD_PARTY_NOTICES.md`,
  masking: `${SITE}/docs/concepts/masking`,
  egress: `${SITE}/docs/concepts/egress`,
  agents: `${SITE}/docs/concepts/agents`,
  sqlWorkloads: `${SITE}/docs/concepts/sql-workloads`,
  load: `${SITE}/docs/concepts/load`,
  insights: `${SITE}/docs/concepts/insights`,
  interface: `${SITE}/docs/concepts/interface`,
  exploration: `${SITE}/docs/concepts/exploration`,
  securityChecks: `${SITE}/docs/concepts/security`,
  enterprise: `${SITE}/docs/enterprise/licensing`,
};

// An unknown key is a mistake, and it fails the build rather than rendering a
// link. This used to answer every unknown key with the home page, which kept
// the copied components building and quietly turned each destination they
// named that this site does not have into a link to /. A build error is the
// only version of that defect somebody notices before a reader does.
export default new Proxy(LINKS, {
  get: (target, key) => {
    // Symbols and the probes tooling makes of any object (`then`, `toJSON`,
    // `$$typeof`, `__esModule`) are answered as a plain object would.
    if (key in target || typeof key !== 'string' || /^[_$]|^(then|toJSON)$/.test(key)) {
      return target[key];
    }
    throw new Error(`constants/links.js has no link named ${key}`);
  },
});

// Raw <a href> and window.location do not get Next's basePath; Link does.
export const withBase = (path) => path;
