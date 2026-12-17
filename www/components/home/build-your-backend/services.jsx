'use client';

import { useCallback, useEffect, useRef, useState } from 'react';
import useInView from '@/hooks/use-in-view';

import ServiceLink from '@/components/pages/backend-platform/backend-services/service-link';
import { cn } from '@/utils/cn';

import { reducedMotion } from '@/components/home/af-anim/clock';
import HeroCard from '@/components/home/af-anim/hero-cards';

const SLIDER_VIEWPORT_QUERY = '(max-width: 63.9375rem)';
const COMPACT_SLIDER_VIEWPORT_QUERY = '(max-width: 33.6875rem)';

const getScrollPaddingLeft = (element) => {
  const scrollPaddingLeft = Number.parseFloat(window.getComputedStyle(element).scrollPaddingLeft);

  return Number.isNaN(scrollPaddingLeft) ? 0 : scrollPaddingLeft;
};

const BackendServices = ({ items }) => {
  const [hoveredIndex, setHoveredIndex] = useState(null);
  const [autoPlayIndex, setAutoPlayIndex] = useState(null);
  const [isSliderViewport, setIsSliderViewport] = useState(false);
  const [trailingSpacerWidth, setTrailingSpacerWidth] = useState(0);
  const listRef = useRef(null);
  const itemRefs = useRef([]);
  const isUserScrollingRef = useRef(false);
  // The row plays through its cards once and then rests, every card on its
  // finished frame. It used to wrap from the last card to the first for as
  // long as the row was on screen, which is motion that never stops while the
  // reader does nothing. Hovering a card still replays that card, once.
  const hasPlayedThroughRef = useRef(false);
  const { ref: inViewRef, inView: isListInView } = useInView({ threshold: 0.2 });
  const { ref: autoPlayInViewRef, inView: isAutoPlayInView } = useInView({ threshold: 0.4 });

  const setListRef = useCallback(
    (node) => {
      listRef.current = node;
      inViewRef(node);
      autoPlayInViewRef(node);
    },
    [autoPlayInViewRef, inViewRef]
  );

  const updateTrailingSpacerWidth = useCallback(() => {
    const list = listRef.current;
    const lastItem = itemRefs.current[items.length - 1];
    if (!list || !lastItem) return;

    if (window.matchMedia(COMPACT_SLIDER_VIEWPORT_QUERY).matches) {
      setTrailingSpacerWidth(0);
      return;
    }

    const nextWidth = Math.max(
      0,
      list.clientWidth - getScrollPaddingLeft(list) - lastItem.offsetWidth
    );

    setTrailingSpacerWidth((currentWidth) =>
      Math.abs(currentWidth - nextWidth) > 1 ? nextWidth : currentWidth
    );
  }, [items.length]);

  const syncAutoPlayIndexWithSliderScroll = useCallback(() => {
    const list = listRef.current;
    if (!list) return;

    const scrollPosition = list.scrollLeft + getScrollPaddingLeft(list);
    const closestIndex = itemRefs.current.reduce(
      (closest, item, index) => {
        if (!item) return closest;

        const distance = Math.abs(item.offsetLeft - scrollPosition);

        return distance < closest.distance ? { distance, index } : closest;
      },
      { distance: Number.POSITIVE_INFINITY, index: null }
    ).index;

    if (closestIndex !== null) {
      setAutoPlayIndex((currentIndex) =>
        currentIndex === closestIndex ? currentIndex : closestIndex
      );
    }
  }, []);

  useEffect(() => {
    const mediaQuery = window.matchMedia(SLIDER_VIEWPORT_QUERY);
    const update = () => {
      setIsSliderViewport(mediaQuery.matches);

      if (!mediaQuery.matches) {
        setTrailingSpacerWidth(0);
      }
    };

    update();
    mediaQuery.addEventListener('change', update);

    return () => mediaQuery.removeEventListener('change', update);
  }, []);

  useEffect(() => {
    if (isSliderViewport) {
      setHoveredIndex(null);
    }
  }, [isSliderViewport]);

  useEffect(() => {
    // With reduced motion nothing plays on its own: every card already rests on
    // the frame that explains it.
    if (isAutoPlayInView && hoveredIndex === null && !reducedMotion()) {
      setAutoPlayIndex((currentIndex) => currentIndex ?? 0);
    }
  }, [hoveredIndex, isAutoPlayInView]);

  useEffect(() => {
    if (!isSliderViewport || !isAutoPlayInView || hoveredIndex !== null || autoPlayIndex === null) {
      return;
    }

    const list = listRef.current;
    const item = itemRefs.current[autoPlayIndex];
    if (!list || !item || isUserScrollingRef.current) return;

    list.scrollTo({
      left: item.offsetLeft - getScrollPaddingLeft(list),
      behavior: 'smooth',
    });
  }, [autoPlayIndex, hoveredIndex, isAutoPlayInView, isSliderViewport]);

  useEffect(() => {
    const list = listRef.current;
    if (!isSliderViewport || !isAutoPlayInView || !list) {
      return undefined;
    }

    let animationFrameId;
    let userScrollTimeoutId;

    const finishUserScroll = () => {
      syncAutoPlayIndexWithSliderScroll();
      isUserScrollingRef.current = false;
    };

    const scheduleUserScrollEnd = () => {
      window.clearTimeout(userScrollTimeoutId);
      userScrollTimeoutId = window.setTimeout(finishUserScroll, 250);
    };

    const markUserScroll = () => {
      isUserScrollingRef.current = true;
      scheduleUserScrollEnd();
    };

    const handleScroll = () => {
      if (!isUserScrollingRef.current || hoveredIndex !== null) return;

      scheduleUserScrollEnd();
      window.cancelAnimationFrame(animationFrameId);
      animationFrameId = window.requestAnimationFrame(syncAutoPlayIndexWithSliderScroll);
    };

    list.addEventListener('pointerdown', markUserScroll, { passive: true });
    list.addEventListener('touchstart', markUserScroll, { passive: true });
    list.addEventListener('wheel', markUserScroll, { passive: true });
    list.addEventListener('scroll', handleScroll, { passive: true });

    return () => {
      window.cancelAnimationFrame(animationFrameId);
      window.clearTimeout(userScrollTimeoutId);
      list.removeEventListener('pointerdown', markUserScroll);
      list.removeEventListener('touchstart', markUserScroll);
      list.removeEventListener('wheel', markUserScroll);
      list.removeEventListener('scroll', handleScroll);
    };
  }, [hoveredIndex, isAutoPlayInView, isSliderViewport, syncAutoPlayIndexWithSliderScroll]);

  useEffect(() => {
    if (!isSliderViewport || !isListInView) {
      return undefined;
    }

    let animationFrameId;
    const requestUpdate = () => {
      window.cancelAnimationFrame(animationFrameId);
      animationFrameId = window.requestAnimationFrame(updateTrailingSpacerWidth);
    };

    requestUpdate();
    window.addEventListener('resize', requestUpdate);

    return () => {
      window.cancelAnimationFrame(animationFrameId);
      window.removeEventListener('resize', requestUpdate);
    };
  }, [isListInView, isSliderViewport, updateTrailingSpacerWidth]);

  const handleAutoPlayVideoEnd = useCallback(() => {
    if (!isAutoPlayInView || hoveredIndex !== null || hasPlayedThroughRef.current) return;

    setAutoPlayIndex((currentIndex) => {
      if (currentIndex === null) return 0;
      if (currentIndex + 1 >= items.length) {
        hasPlayedThroughRef.current = true;
        return currentIndex;
      }
      return currentIndex + 1;
    });
  }, [hoveredIndex, isAutoPlayInView, items.length]);

  const handleMouseEnter = useCallback(
    (index) => {
      if (isSliderViewport) return;

      setHoveredIndex(index);
      setAutoPlayIndex(index);
    },
    [isSliderViewport]
  );

  const handleMouseLeave = useCallback(() => {
    if (!isSliderViewport) {
      setHoveredIndex(null);
    }
  }, [isSliderViewport]);

  return (
    <ul
      className="grid grid-cols-5 items-end gap-4 lg:-mx-5 lg:no-scrollbars lg:flex lg:snap-x lg:snap-mandatory lg:scroll-px-5 lg:items-start lg:gap-x-6 lg:overflow-x-auto lg:px-5"
      ref={setListRef}
    >
      {items.map((item, index) => {
        const { title, description, videoBase, aspectRatio, width, height } = item;
        const activeIndex = hoveredIndex ?? (isAutoPlayInView ? autoPlayIndex : null);
        const isActive = activeIndex === index;

        return (
          <li
            className={cn(
              'group flex min-w-0 cursor-default flex-col text-white transition-opacity duration-200 focus-within:opacity-100',
              'lg:w-72 lg:shrink-0 lg:snap-start',
              isActive
                ? 'opacity-100'
                : cn('opacity-80', !isSliderViewport && 'group-hover:opacity-100')
            )}
            key={title}
            ref={(node) => {
              itemRefs.current[index] = node;
            }}
            onMouseEnter={() => handleMouseEnter(index)}
            onMouseLeave={handleMouseLeave}
          >
            <p className="max-w-64 text-lg leading-tight tracking-extra-tight text-gray-new-60 lg:text-base">
              <span className="font-medium text-white">{title}.</span> {description}
            </p>
            <ServiceLink title={title} videoBase={videoBase} aspectRatio={aspectRatio}>
              <HeroCard
                kind={videoBase}
                height={height}
                width={width}
                isActive={isActive}
                onEnded={handleAutoPlayVideoEnd}
              />
            </ServiceLink>
          </li>
        );
      })}
      <li
        className="hidden shrink-0 lg:block"
        style={{ width: trailingSpacerWidth }}
        aria-hidden="true"
      />
    </ul>
  );
};

export default BackendServices;
