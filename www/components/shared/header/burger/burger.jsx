import { LazyMotion, domAnimation, m } from 'motion/react';

import { cn } from '@/utils/cn';

const ANIMATION_DURATION = 0.2;
const ANIMATION_DELAY = ANIMATION_DURATION;
const OPACITY_STEP_DURATION = 0.01;
const LINE_STYLE = {
  transformOrigin: '50% 50%',
  willChange: 'transform, opacity',
};

const Burger = ({ className = null, dataTest = null, isToggled = null, onClick = null }) => (
  <LazyMotion features={domAnimation}>
    <m.button
      className={cn('relative flex h-11 w-11 shrink', className)}
      type="button"
      initial={false}
      animate={isToggled ? 'toggled' : 'initial'}
      aria-label={isToggled ? 'Close menu' : 'Open menu'}
      data-test={dataTest}
      onClick={onClick}
    >
      <m.span
        className="absolute top-3.5 left-2.5 block h-0.5 w-6 bg-current"
        style={LINE_STYLE}
        variants={{
          initial: {
            transform: 'translateY(0)',
            opacity: 1,
            transition: {
              transform: {
                duration: ANIMATION_DURATION,
                delay: ANIMATION_DELAY,
              },
              opacity: {
                duration: OPACITY_STEP_DURATION,
                delay: ANIMATION_DELAY,
              },
            },
          },
          toggled: {
            transform: 'translateY(4px)',
            opacity: 0,
            transition: {
              transform: {
                duration: ANIMATION_DURATION,
              },
              opacity: {
                duration: OPACITY_STEP_DURATION,
                delay: ANIMATION_DELAY,
              },
            },
          },
        }}
      />
      <m.span
        className="absolute top-5.5 left-2.5 block h-0.5 w-6 bg-current"
        style={LINE_STYLE}
        variants={{
          initial: {
            transform: 'translateY(0)',
            opacity: 1,
            transition: {
              opacity: {
                duration: OPACITY_STEP_DURATION,
                delay: ANIMATION_DELAY,
              },
            },
          },
          toggled: {
            transform: 'translateY(0)',
            opacity: 0,
            transition: {
              opacity: {
                duration: OPACITY_STEP_DURATION,
                delay: ANIMATION_DELAY,
              },
            },
          },
        }}
      />
      <m.span
        className="absolute top-7.5 left-2.5 block h-0.5 w-6 bg-current"
        style={LINE_STYLE}
        variants={{
          initial: {
            transform: 'translateY(0)',
            opacity: 1,
            transition: {
              transform: {
                duration: ANIMATION_DURATION,
                delay: ANIMATION_DELAY,
              },
              opacity: {
                duration: OPACITY_STEP_DURATION,
                delay: ANIMATION_DELAY,
              },
            },
          },
          toggled: {
            transform: 'translateY(-4px)',
            opacity: 0,
            transition: {
              transform: {
                duration: ANIMATION_DURATION,
              },
              opacity: {
                duration: OPACITY_STEP_DURATION,
                delay: ANIMATION_DELAY,
              },
            },
          },
        }}
      />
      <m.span
        className="absolute top-5.5 left-[11px] block h-0.5 w-[22px] bg-current"
        style={LINE_STYLE}
        variants={{
          initial: {
            transform: 'rotate(0deg) scaleX(0.95)',
            opacity: 0,
            transition: {
              transform: {
                duration: ANIMATION_DURATION,
              },
              opacity: {
                duration: OPACITY_STEP_DURATION,
                delay: ANIMATION_DELAY,
              },
            },
          },
          toggled: {
            transform: 'rotate(45deg) scaleX(1)',
            opacity: 1,
            transition: {
              transform: {
                duration: ANIMATION_DURATION,
                delay: ANIMATION_DELAY,
              },
              opacity: {
                duration: OPACITY_STEP_DURATION,
                delay: ANIMATION_DELAY,
              },
            },
          },
        }}
      />
      <m.span
        className="absolute top-5.5 left-[11px] block h-0.5 w-[22px] bg-current"
        style={LINE_STYLE}
        variants={{
          initial: {
            transform: 'rotate(0deg) scaleX(0.95)',
            opacity: 0,
            transition: {
              transform: {
                duration: ANIMATION_DURATION,
              },
              opacity: {
                duration: OPACITY_STEP_DURATION,
                delay: ANIMATION_DELAY,
              },
            },
          },
          toggled: {
            transform: 'rotate(-45deg) scaleX(1)',
            opacity: 1,
            transition: {
              transform: {
                duration: ANIMATION_DURATION,
                delay: ANIMATION_DELAY,
              },
              opacity: {
                duration: OPACITY_STEP_DURATION,
                delay: ANIMATION_DELAY,
              },
            },
          },
        }}
      />
    </m.button>
  </LazyMotion>
);

export default Burger;
