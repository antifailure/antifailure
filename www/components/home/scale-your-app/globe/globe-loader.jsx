'use client';

import dynamic from 'next/dynamic';

// The canvas globe runs at every width. It plays once when it comes into view,
// then rests, and holds still from the start for reduced motion.
const GlobeAnimation = dynamic(() => import('@/components/home/scale-your-app/globe/globe-animation'), {
  ssr: false,
  loading: () => <div className="h-full w-full" aria-hidden="true" />,
});

const Globe = () => <GlobeAnimation />;

export default Globe;
