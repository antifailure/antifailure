'use client';

import { domAnimation, LazyMotion, useMotionValue } from 'motion/react';
import { useCallback, useState } from 'react';

import StartupAnimation from '@/components/home/scale-your-app/startup-animation';
import StartupLogos from '@/components/home/scale-your-app/startup-logos';

const StartupExperience = () => {
  const [hasStarted, setHasStarted] = useState(false);
  const timelineElapsed = useMotionValue(0);
  const handleStart = useCallback(() => setHasStarted(true), []);

  return (
    <LazyMotion features={domAnimation}>
      <StartupLogos isActive={hasStarted} timelineElapsed={timelineElapsed} />
      <StartupAnimation onStart={handleStart} timelineElapsed={timelineElapsed} />
    </LazyMotion>
  );
};

export default StartupExperience;
