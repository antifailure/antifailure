import LINKS from '@/constants/links';
import TopbarClient from '@/components/shared/topbar/topbar-client';

// The one line above the header on every page.
const TOPBAR = {
  text: 'Move fast. Break nothing.',
  action: 'Book a demo',
  link: { url: LINKS.requestDemo },
};

const Topbar = () => <TopbarClient {...TOPBAR} />;

export default Topbar;
