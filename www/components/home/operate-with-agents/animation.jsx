'use client';

import { cubicBezier, domAnimation, LazyMotion, useReducedMotion } from 'motion/react';
import { useCallback, useEffect, useRef, useState } from 'react';

import useInView from '@/hooks/use-in-view';

import BranchScene from '@/components/home/af-anim/branch-scene';

import Chat, { CHAT_PROMPTS } from '@/components/home/operate-with-agents/chat';

const VISUAL_WIDTH = 1184;
const VISUAL_HEIGHT = 878;
const RIVE_WIDTH = 704;
const RIVE_HEIGHT = 878;
const RIVE_MOBILE_HEIGHT = 600;
const CHAT_WIDTH = 384;
const MOBILE_CHAT_HEIGHT = 295;
const MOBILE_VISUAL_GAP = 24;
const MOBILE_VIEWPORT_QUERY = '(max-width: 47.9375rem)';
const PRE_SEND_PAUSE_DURATION = 100;
const MESSAGE_REVEAL_DURATION = 250;
const RESULT_PAUSE_DURATION = 500;
const TYPING_EASE = cubicBezier(0.2, 0.07, 0.3, 1);

const PROMPT_STEPS = [
  { prompt: CHAT_PROMPTS[0], typeDuration: 0, riveState: 1, riveDelay: 100, riveDuration: 4150 },
  { prompt: CHAT_PROMPTS[1], typeDuration: 900, riveState: 2, riveDelay: 200, riveDuration: 2500 },
  { prompt: CHAT_PROMPTS[2], typeDuration: 1000, riveState: 3, riveDelay: 200, riveDuration: 1750 },
];

const buildAnimationSequence = () => {
  const timeline = [
    { at: 0, riveState: 0, visibleMessages: 0 },
    { at: 0, riveState: 0, visibleMessages: 1 },
  ];
  const typingWindows = [];
  let elapsed = 0;
  let currentRiveState = 0;

  PROMPT_STEPS.forEach(({ prompt, typeDuration, riveState, riveDelay, riveDuration }, index) => {
    if (typeDuration > 0) {
      const typingStartsAt = elapsed;
      const typingEndsAt = typingStartsAt + typeDuration;
      const sendEndsAt = typingEndsAt + PRE_SEND_PAUSE_DURATION;

      typingWindows.push({ prompt, startsAt: typingStartsAt, typingEndsAt, sendEndsAt });

      elapsed = sendEndsAt;
      timeline.push({ at: elapsed, riveState: currentRiveState, visibleMessages: index * 2 + 1 });
    }

    elapsed += riveDelay;
    currentRiveState = riveState;
    timeline.push({ at: elapsed, riveState, visibleMessages: index * 2 + 1 });

    elapsed += riveDuration;
    timeline.push({ at: elapsed, riveState, visibleMessages: index * 2 + 2 });

    elapsed += MESSAGE_REVEAL_DURATION;
    if (index < PROMPT_STEPS.length - 1) {
      elapsed += RESULT_PAUSE_DURATION;
    }
  });

  return { duration: elapsed, timeline, typingWindows };
};

const ANIMATION_SEQUENCE = buildAnimationSequence();
const ANIMATION_DURATION = ANIMATION_SEQUENCE.duration;

const { timeline: TIMELINE, typingWindows: TYPING_WINDOWS } = ANIMATION_SEQUENCE;

const getComposerText = (elapsed) => {
  const typingWindow = TYPING_WINDOWS.find(
    ({ startsAt, sendEndsAt }) => elapsed >= startsAt && elapsed < sendEndsAt
  );

  if (!typingWindow) return '';

  const { prompt, startsAt, typingEndsAt } = typingWindow;
  if (elapsed >= typingEndsAt) return prompt;

  const progress = (elapsed - startsAt) / (typingEndsAt - startsAt);
  return prompt.slice(0, Math.floor(TYPING_EASE(progress) * prompt.length));
};

const REDUCED_MOTION_DURATION = 3000;

const Animation = () => {
  const visualRef = useRef(null);
  const elapsedRef = useRef(0);
  const appliedTimelineIndexRef = useRef(-1);
  const appliedRiveStateRef = useRef(null);
  const hasCompletedRef = useRef(false);
  const [visualWidth, setVisualWidth] = useState(null);
  const [isMobileLayout, setIsMobileLayout] = useState(false);
  const [timelineIndex, setTimelineIndex] = useState(0);
  const [composerText, setComposerText] = useState('');
  const shouldReduceMotion = useReducedMotion() ?? false;

  const { ref: inViewRef, inView: isVisible } = useInView({ threshold: 0.3 });
  const [riveState, setRiveState] = useState(0);

  const setVisualRef = useCallback(
    (node) => {
      visualRef.current = node;
      inViewRef(node);
    },
    [inViewRef]
  );

  useEffect(() => {
    const node = visualRef.current;
    if (!node) return undefined;

    const updateWidth = () => {
      const nextWidth = node.getBoundingClientRect().width;
      if (nextWidth <= 0) return;

      setVisualWidth((currentWidth) =>
        currentWidth !== null && Math.abs(currentWidth - nextWidth) < 1 ? currentWidth : nextWidth
      );
    };

    updateWidth();
    const animationFrame = window.requestAnimationFrame(updateWidth);
    window.addEventListener('resize', updateWidth);

    if (typeof ResizeObserver === 'undefined') {
      return () => {
        window.cancelAnimationFrame(animationFrame);
        window.removeEventListener('resize', updateWidth);
      };
    }

    const resizeObserver = new ResizeObserver(updateWidth);
    resizeObserver.observe(node);

    return () => {
      window.cancelAnimationFrame(animationFrame);
      window.removeEventListener('resize', updateWidth);
      resizeObserver.disconnect();
    };
  }, []);

  useEffect(() => {
    const mediaQuery = window.matchMedia(MOBILE_VIEWPORT_QUERY);
    const updateLayout = () => setIsMobileLayout(mediaQuery.matches);

    updateLayout();
    mediaQuery.addEventListener('change', updateLayout);

    return () => mediaQuery.removeEventListener('change', updateLayout);
  }, []);

  useEffect(() => {
    if (hasCompletedRef.current) return undefined;

    const duration = shouldReduceMotion ? REDUCED_MOTION_DURATION : ANIMATION_DURATION;
    let previousFrameAt = null;
    let animationFrame = null;

    const applyTimeline = (elapsed) => {
      const nextComposerText = shouldReduceMotion ? '' : getComposerText(elapsed);
      setComposerText((currentText) =>
        currentText === nextComposerText ? currentText : nextComposerText
      );

      let nextTimelineIndex = shouldReduceMotion ? TIMELINE.length - 1 : 0;

      for (let index = nextTimelineIndex + 1; index < TIMELINE.length; index += 1) {
        if (elapsed < TIMELINE[index].at) break;
        nextTimelineIndex = index;
      }

      if (nextTimelineIndex === appliedTimelineIndexRef.current) return;

      const nextStep = TIMELINE[nextTimelineIndex];
      appliedTimelineIndexRef.current = nextTimelineIndex;
      setTimelineIndex(nextTimelineIndex);

      if (nextStep.riveState !== appliedRiveStateRef.current) {
        appliedRiveStateRef.current = nextStep.riveState;
        setRiveState(nextStep.riveState);
      }
    };

    const updateTimeline = (now) => {
      elapsedRef.current = Math.min(elapsedRef.current + (now - previousFrameAt), duration);
      previousFrameAt = now;
      applyTimeline(elapsedRef.current);

      if (elapsedRef.current >= duration) {
        hasCompletedRef.current = true;
        return;
      }

      animationFrame = window.requestAnimationFrame(updateTimeline);
    };

    const pause = () => {
      if (animationFrame !== null) window.cancelAnimationFrame(animationFrame);
      animationFrame = null;
    };

    const updatePlayback = () => {
      if (!isVisible || document.hidden || hasCompletedRef.current) {
        pause();
        return;
      }

      if (animationFrame !== null) return;
      // Start a fresh frame interval on resume so time spent hidden is never counted.
      previousFrameAt = performance.now();
      applyTimeline(elapsedRef.current);
      animationFrame = window.requestAnimationFrame(updateTimeline);
    };

    updatePlayback();
    document.addEventListener('visibilitychange', updatePlayback);

    return () => {
      document.removeEventListener('visibilitychange', updatePlayback);
      pause();
    };
  }, [isVisible, setRiveState, shouldReduceMotion]);

  const visibleMessages = TIMELINE[timelineIndex].visibleMessages;
  const isThinking = visibleMessages > 0 && visibleMessages % 2 === 1;
  const measuredWidth = visualWidth ?? VISUAL_WIDTH;
  const desktopScale = Math.min(measuredWidth / VISUAL_WIDTH, 1);
  const riveScale = isMobileLayout ? Math.min(measuredWidth / RIVE_WIDTH, 1) : desktopScale;
  const chatScale = isMobileLayout ? Math.min(measuredWidth / CHAT_WIDTH, 1) : desktopScale;
  const riveLeft = isMobileLayout ? (measuredWidth - RIVE_WIDTH * riveScale) / 2 : desktopScale;
  const chatLeft = isMobileLayout
    ? (measuredWidth - CHAT_WIDTH * chatScale) / 2
    : 800 * desktopScale;
  const chatTop = 0;
  const riveTop = isMobileLayout ? MOBILE_CHAT_HEIGHT * chatScale + MOBILE_VISUAL_GAP : 0;
  const visualHeight = isMobileLayout
    ? riveTop + RIVE_MOBILE_HEIGHT * riveScale
    : VISUAL_HEIGHT * desktopScale;

  return (
    <div
      className="pointer-events-none relative w-full overflow-hidden md:mx-auto md:mt-8 md:max-w-sm"
      ref={setVisualRef}
      style={
        visualWidth === null
          ? { aspectRatio: `${VISUAL_WIDTH} / ${VISUAL_HEIGHT}` }
          : { height: visualHeight }
      }
      aria-hidden
      data-cms-skip
    >
      <div
        className="absolute top-0 h-[878px] w-[704px] origin-top-left"
        data-operate-rive
        style={{
          left: riveLeft,
          transform: `translateY(${riveTop}px) scale(${riveScale})`,
        }}
      >
        <BranchScene state={riveState} isMobile={isMobileLayout} />
      </div>

      <LazyMotion features={domAnimation}>
        <Chat
          className="absolute top-0 left-0 origin-top-left"
          composerText={composerText}
          isCompact={isMobileLayout}
          isThinking={isThinking}
          style={{
            transform: `translate(${chatLeft}px, ${chatTop}px) scale(${chatScale})`,
          }}
          visibleMessages={visibleMessages}
          shouldReduceMotion={shouldReduceMotion}
        />
      </LazyMotion>
    </div>
  );
};

export default Animation;
