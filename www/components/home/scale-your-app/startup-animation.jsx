'use client';

import { m, useMotionValue, useReducedMotion } from 'motion/react';
import Image from 'next/image';
import { useEffect, useRef, useState } from 'react';
import useInView from '@/hooks/use-in-view';

import { STATS } from '@/components/pages/case-studies/agentrail-facts';
import { cn } from '@/utils/cn';

import {
  CREATE_PRESS_START,
  PROGRESS_COMPLETE_START,
  PROGRESS_SPEED,
  PROGRESS_START,
} from '@/components/home/scale-your-app/startup-timing';

const ASSET_ROOT = '/images/pages/home/scale-your-app';
// The commit count and its wording come from the case study's facts, which
// Agentrail approved; nothing on this card is typed here.
const [COMMITS] = STATS;
const CARD_REVEAL_DURATION = 450;
const FINAL_STATE_START = PROGRESS_COMPLETE_START + 800;
const ANIMATION_DURATION = FINAL_STATE_START;
const progressAt = (elapsed) => PROGRESS_START + elapsed / PROGRESS_SPEED;

const TIMELINE = [
  { at: 0, screen: 'create', isCreatePressed: false },
  { at: CREATE_PRESS_START, screen: 'create', isCreatePressed: true },
  { at: CREATE_PRESS_START + 170, screen: 'create', isCreatePressed: false },
  { at: PROGRESS_START, screen: 'progress', progress: 0, filledBlocks: 0, status: 'creating' },
  { at: progressAt(260), screen: 'progress', progress: 7, filledBlocks: 1, status: 'creating' },
  { at: progressAt(500), screen: 'progress', progress: 13, filledBlocks: 2, status: 'creating' },
  { at: progressAt(880), screen: 'progress', progress: 21, filledBlocks: 3, status: 'creating' },
  { at: progressAt(1120), screen: 'progress', progress: 34, filledBlocks: 5, status: 'creating' },
  { at: progressAt(1560), screen: 'progress', progress: 45, filledBlocks: 8, status: 'preparing' },
  { at: progressAt(1840), screen: 'progress', progress: 61, filledBlocks: 9, status: 'preparing' },
  { at: progressAt(2360), screen: 'progress', progress: 72, filledBlocks: 11, status: 'preparing' },
  { at: progressAt(2620), screen: 'progress', progress: 84, filledBlocks: 13, status: 'preparing' },
  { at: progressAt(3400), screen: 'progress', progress: 92, filledBlocks: 14, status: 'preparing' },
  {
    at: PROGRESS_COMPLETE_START,
    screen: 'progress',
    progress: 100,
    filledBlocks: 15,
    status: 'preparing',
  },
  {
    at: FINAL_STATE_START,
    screen: 'progress',
    progress: 100,
    filledBlocks: 15,
    status: 'complete',
  },
];

const FINAL_FRAME_INDEX = TIMELINE.length - 1;

const clamp = (value, min = 0, max = 1) => Math.min(Math.max(value, min), max);
const easeOutQuart = (progress) => 1 - (1 - progress) ** 4;

const getTimelineIndex = (elapsed) => {
  let index = 0;

  for (let nextIndex = 1; nextIndex < TIMELINE.length; nextIndex += 1) {
    if (elapsed < TIMELINE[nextIndex].at) break;
    index = nextIndex;
  }

  return index;
};

const getRevealProgress = (elapsed, startsAt) =>
  easeOutQuart(clamp((elapsed - startsAt) / CARD_REVEAL_DURATION));

const InitializationNoise = ({ asset }) => (
  <span
    className="pointer-events-none absolute -top-[6.9364%] -left-[7.2682%] z-20 h-[123.6994%] w-[134.5865%] select-none"
    style={{
      WebkitMaskImage: `url(${ASSET_ROOT}/startup-card-noise-mask.png)`,
      WebkitMaskPosition: '21.0145% 29.2683%',
      WebkitMaskRepeat: 'no-repeat',
      WebkitMaskSize: '74.3017% 80.8411%',
      maskImage: `url(${ASSET_ROOT}/startup-card-noise-mask.png)`,
      maskMode: 'alpha',
      maskPosition: '21.0145% 29.2683%',
      maskRepeat: 'no-repeat',
      maskSize: '74.3017% 80.8411%',
    }}
    aria-hidden="true"
  >
    <span className="absolute inset-[-71.96%_-28.68%]">
      <Image
        className="block size-full max-w-none"
        src={`${ASSET_ROOT}/${asset}`}
        fill
        sizes="845px"
        alt=""
      />
    </span>
  </span>
);

const CheckSquare = ({ checked }) => (
  <span
    className={cn(
      'relative size-3.5 shrink-0 border',
      checked ? 'border-[#94979e]' : 'border-[#494b50]'
    )}
    aria-hidden="true"
  >
    {checked ? <span className="absolute inset-[3px] bg-[#94979e]" /> : null}
  </span>
);

const CreateProject = ({ isPressed }) => (
  <div className="absolute inset-0 border-2 border-[#61646b] bg-black-pure p-[3px]">
    <div className="relative flex h-[37px] items-center bg-[#303236] px-3 text-base font-semibold text-white md:h-8 md:text-sm">
      Antifailure twin
      <Image
        className="absolute top-1/2 right-2 size-[18px] -translate-y-1/2"
        src={`${ASSET_ROOT}/startup-window-control.svg`}
        width={18}
        height={18}
        sizes="18px"
        alt=""
      />
    </div>
    <div className="flex flex-col items-center gap-5 pt-[29px] md:gap-4 md:pt-5">
      <p className="text-center text-base leading-none font-semibold text-white md:text-sm">
        No twin for this PR. Create twin?
      </p>
      <div className="flex items-start gap-5 text-base leading-none font-semibold md:text-sm">
        <span
          className={cn(
            'flex h-9 items-center justify-center px-4 text-black',
            isPressed ? 'bg-[#94979e]' : 'bg-white'
          )}
        >
          Create
        </span>
        <span className="flex h-9 items-center justify-center border-2 border-[#94979e] px-4 text-[#94979e]">
          Cancel
        </span>
      </div>
    </div>
  </div>
);

const ProgressRow = ({ checked, children }) => (
  <span className="flex items-center gap-[7px]">
    <CheckSquare checked={checked} />
    {children}
  </span>
);

const InitializationProgress = ({ filledBlocks, progress, status }) => {
  const isPreparing = status === 'preparing';
  const isComplete = status === 'complete';

  return (
    <div className="absolute inset-0 border-2 border-[#61646b] bg-black-pure p-[3px]">
      <div className="flex h-[37px] items-center bg-[#303236] px-3 text-base font-semibold text-white md:h-8 md:text-sm">
        {isComplete ? 'Twin ready' : 'Building twin...'}
      </div>
      <div className="px-2 pt-[19px] md:pt-3.5">
        <div className="flex items-center gap-4">
          <div className="grid h-[30px] flex-1 grid-cols-[repeat(15,minmax(0,1fr))] gap-1 border-2 border-[#61646b] p-[2px]">
            {Array.from({ length: 15 }, (_, index) => (
              <span
                className={index < filledBlocks ? 'bg-[#e4e5e7]' : 'bg-[#303236]'}
                key={index}
              />
            ))}
          </div>
          <span className="w-12 text-right text-xl leading-none font-medium text-[#e4e5e7] tabular-nums">
            {progress}%
          </span>
        </div>
        <div className="mt-4 flex flex-col gap-2 text-base leading-dense font-medium tracking-[-0.02em] text-[#94979e] md:mt-3 md:text-sm">
          {isPreparing || isComplete ? (
            <>
              <ProgressRow checked>Masked data ready</ProgressRow>
              <ProgressRow checked={isComplete}>
                {isComplete ? 'Services running' : 'Starting services...'}
              </ProgressRow>
            </>
          ) : (
            <ProgressRow checked={false}>Copying masked data...</ProgressRow>
          )}
        </div>
      </div>
    </div>
  );
};

const StartupAnimation = ({ onStart, timelineElapsed }) => {
  const elapsedRef = useRef(0);
  const frameIndexRef = useRef(0);
  const hasStartedRef = useRef(false);
  const hasCompletedRef = useRef(false);
  const [frameIndex, setFrameIndex] = useState(0);
  const [isDocumentVisible, setIsDocumentVisible] = useState(true);
  const shouldReduceMotion = useReducedMotion() ?? false;
  const rightCardOpacity = useMotionValue(0);
  const rightCardY = useMotionValue(12);
  const { ref, inView } = useInView({ threshold: 0.2 });

  useEffect(() => {
    const updateDocumentVisibility = () => {
      setIsDocumentVisible(document.visibilityState !== 'hidden');
    };

    updateDocumentVisibility();
    document.addEventListener('visibilitychange', updateDocumentVisibility);

    return () => document.removeEventListener('visibilitychange', updateDocumentVisibility);
  }, []);

  useEffect(() => {
    const applyElapsed = (elapsed) => {
      const nextFrameIndex = getTimelineIndex(elapsed);
      const rightReveal = getRevealProgress(elapsed, 0);

      timelineElapsed.set(elapsed);
      rightCardOpacity.set(rightReveal);
      rightCardY.set(12 * (1 - rightReveal));

      if (nextFrameIndex !== frameIndexRef.current) {
        frameIndexRef.current = nextFrameIndex;
        setFrameIndex(nextFrameIndex);
      }
    };

    if (shouldReduceMotion) {
      elapsedRef.current = ANIMATION_DURATION;
      frameIndexRef.current = FINAL_FRAME_INDEX;
      hasCompletedRef.current = true;
      setFrameIndex(FINAL_FRAME_INDEX);
      applyElapsed(ANIMATION_DURATION);
      return undefined;
    }

    if (!inView || !isDocumentVisible || hasCompletedRef.current) return undefined;

    if (!hasStartedRef.current) {
      hasStartedRef.current = true;
      onStart();
    }

    let animationFrame = null;
    let previousFrameAt = performance.now();

    const update = (now) => {
      elapsedRef.current = Math.min(
        elapsedRef.current + (now - previousFrameAt),
        ANIMATION_DURATION
      );
      previousFrameAt = now;
      applyElapsed(elapsedRef.current);

      if (elapsedRef.current >= ANIMATION_DURATION) {
        hasCompletedRef.current = true;
        return;
      }

      animationFrame = window.requestAnimationFrame(update);
    };

    applyElapsed(elapsedRef.current);
    animationFrame = window.requestAnimationFrame(update);

    return () => {
      if (animationFrame !== null) window.cancelAnimationFrame(animationFrame);
    };
  }, [
    inView,
    isDocumentVisible,
    onStart,
    rightCardOpacity,
    rightCardY,
    shouldReduceMotion,
    timelineElapsed,
  ]);

  const frame = shouldReduceMotion ? TIMELINE[FINAL_FRAME_INDEX] : TIMELINE[frameIndex];

  return (
    <div className="pointer-events-none absolute inset-0 z-10">
      <span
        className="absolute top-[229px] left-0 h-[380px] w-full lg:top-[250px] lg:h-[388px] md:top-[230px] md:h-[408px] sm:top-[219px] sm:h-[414px]"
        ref={ref}
        aria-hidden="true"
      />
      <m.div
        className="absolute top-[229px] left-[607px] z-20 h-[173px] w-[398px] font-mono text-[#94979e] will-change-transform 2xl:right-0 2xl:left-auto lg:top-[250px] lg:right-0 md:top-[230px] md:h-[160px] md:w-[360px] sm:top-[219px] sm:right-auto sm:left-0 sm:w-full"
        style={{
          opacity: shouldReduceMotion ? 1 : rightCardOpacity,
          y: shouldReduceMotion ? 0 : rightCardY,
        }}
        role="img"
        aria-label="An Antifailure twin builds until it is ready"
      >
        {frame.screen === 'create' ? (
          <CreateProject isPressed={frame.isCreatePressed} />
        ) : (
          <InitializationProgress
            filledBlocks={frame.filledBlocks}
            progress={frame.progress}
            status={frame.status}
          />
        )}
        <InitializationNoise
          asset={
            frame.screen === 'progress' && frame.status === 'complete'
              ? 'startup-card-noise.svg'
              : 'startup-card-noise-progress.svg'
          }
        />
      </m.div>

      <div className="absolute top-[361px] left-0 z-10 h-[248px] w-[511px] border border-[#242628] bg-black-pure px-8 pt-8 xl:top-112 md:w-[480px] sm:top-100 sm:h-auto sm:w-full sm:p-5 sm:pb-6">
        <strong className="block text-[5rem] leading-none font-normal tracking-extra-tight text-white sm:text-[4rem]">
          {COMMITS.value}
        </strong>
        <p className="mt-[29px] max-w-[320px] text-xl leading-tight tracking-extra-tight text-gray-new-80 first-letter:uppercase sm:mt-5 sm:max-w-[290px] sm:text-base">
          {COMMITS.label} at Agentrail.
        </p>
      </div>
    </div>
  );
};

export default StartupAnimation;
