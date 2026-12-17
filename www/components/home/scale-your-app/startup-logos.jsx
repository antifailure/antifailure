'use client';

import { easeOut, m, useReducedMotion, useTransform } from 'motion/react';
import Image from 'next/image';
import { useEffect, useState } from 'react';

import { PROGRESS_COMPLETE_START } from '@/components/home/scale-your-app/startup-timing';

const LOGO_ROOT = '/images/pages/home/scale-your-app';
const LOGO_REVEAL_START = 0;
const LOADER_COMPLETE = PROGRESS_COMPLETE_START;
const LOGO_REVEAL_DURATION = 500;

const LOGO_ROWS = [
  [
    ['af-docker', 181],
    ['af-kubernetes', 247],
    ['af-helm', 64],
    ['af-postgresql', 254],
    ['af-redis', 156],
  ],
  [
    ['af-supabase', 222],
    ['af-apachekafka', 162],
    ['af-neon', 150],
    ['af-mysql', 180],
    ['af-mongodb', 219],
  ],
  [
    ['af-terraform', 224],
    ['af-githubactions', 64],
    ['af-github', 175],
    ['af-gitlab', 171],
    ['af-stripe', 163],
  ],
  [
    ['af-resend', 185],
    ['af-mailgun', 192],
    ['af-auth0', 64],
    ['af-clerk', 154],
    ['af-okta', 146],
  ],
  [
    ['af-sentry', 172],
    ['af-datadog', 201],
    ['af-anthropic', 221],
    ['af-claude', 178],
    ['af-cursor', 173],
  ],
  [
    ['af-vercel', 170],
    ['af-render', 64],
    ['af-railway', 191],
    ['af-electron', 199],
    ['af-android', 190],
  ],
];

const LOGO_COUNT = LOGO_ROWS.reduce((total, row) => total + row.length, 0);
const LOGO_REVEAL_STAGGER =
  (LOADER_COMPLETE - LOGO_REVEAL_START - LOGO_REVEAL_DURATION) / (LOGO_COUNT - 1);

const getRandomRevealDelays = () => {
  const logoIndexes = Array.from({ length: LOGO_COUNT }, (_, index) => index);

  for (let index = logoIndexes.length - 1; index > 0; index -= 1) {
    const randomIndex = Math.floor(Math.random() * (index + 1));
    [logoIndexes[index], logoIndexes[randomIndex]] = [logoIndexes[randomIndex], logoIndexes[index]];
  }

  return logoIndexes.reduce((delays, logoIndex, revealIndex) => {
    delays[logoIndex] = LOGO_REVEAL_START + revealIndex * LOGO_REVEAL_STAGGER;
    return delays;
  }, Array(LOGO_COUNT).fill(0));
};

const StartupLogo = ({ delay, name, shouldReduceMotion, timelineElapsed, width }) => {
  const opacity = useTransform(timelineElapsed, [delay, delay + LOGO_REVEAL_DURATION], [0, 1], {
    clamp: true,
    ease: easeOut,
  });

  return (
    <m.span className="block h-11 shrink-0" style={{ opacity: shouldReduceMotion ? 1 : opacity }}>
      <Image
        className="block h-11 w-auto"
        src={`${LOGO_ROOT}/startup-${name}.svg`}
        width={width}
        height={64}
        sizes={`${Math.round((width / 64) * 44)}px`}
        alt=""
      />
    </m.span>
  );
};

const StartupLogos = ({ isActive, timelineElapsed }) => {
  const [revealDelays, setRevealDelays] = useState(null);
  const shouldReduceMotion = useReducedMotion() ?? false;

  useEffect(() => {
    if (!isActive || revealDelays) return;

    const animationFrame = window.requestAnimationFrame(() => {
      setRevealDelays(getRandomRevealDelays());
    });

    return () => window.cancelAnimationFrame(animationFrame);
  }, [isActive, revealDelays]);

  let logoIndex = 0;

  return (
    <div
      className="af-invert-light pointer-events-none absolute top-0 left-0 z-0 h-[939px] w-[1056px] origin-top select-none xl:left-1/2 xl:-translate-x-1/2 xl:scale-[0.82] lg:scale-90 md:scale-[0.68] sm:top-0 sm:scale-[0.54] xs:top-10 xs:scale-[0.35]"
      aria-hidden="true"
    >
      <div
        className="absolute top-[246px] -left-8 flex w-[1056px] flex-col gap-[54px] opacity-50"
        style={{
          WebkitMaskImage: `url(${LOGO_ROOT}/startup-logos-mask.svg)`,
          WebkitMaskPosition: '-278px -432px',
          WebkitMaskRepeat: 'no-repeat',
          WebkitMaskSize: '1612px 1435px',
          maskImage: `url(${LOGO_ROOT}/startup-logos-mask.svg)`,
          maskPosition: '-278px -432px',
          maskRepeat: 'no-repeat',
          maskSize: '1612px 1435px',
        }}
      >
        {LOGO_ROWS.map((row, rowIndex) => (
          <div className="flex h-11 items-center justify-between gap-12" key={rowIndex}>
            {row.map(([name, width]) => {
              const currentLogoIndex = logoIndex;
              logoIndex += 1;

              return (
                <StartupLogo
                  delay={revealDelays?.[currentLogoIndex] ?? LOADER_COMPLETE + LOGO_REVEAL_DURATION}
                  name={name}
                  shouldReduceMotion={shouldReduceMotion}
                  timelineElapsed={timelineElapsed}
                  width={width}
                  key={`${name}-${currentLogoIndex}-${revealDelays ? 'revealing' : 'waiting'}`}
                />
              );
            })}
          </div>
        ))}
      </div>
    </div>
  );
};

export default StartupLogos;
