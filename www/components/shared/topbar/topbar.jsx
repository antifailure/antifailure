import TopbarClient from '@/components/shared/topbar/topbar-client';

// The one-line announcement above the header on every page. CONTRIBUTING.md
// is the source for the claim: a commit that passes the blocking lane is
// published and deployed, with no release train in between.
const TOPBAR = {
  text: 'Antifailure ships from main now: every change that passes the checks is published and deployed',
  link: { url: '/changelog' },
};

const Topbar = () => <TopbarClient {...TOPBAR} />;

export default Topbar;
