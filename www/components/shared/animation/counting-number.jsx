'use client';

import { useMotionValue, useReducedMotion, useSpring } from 'motion/react';
import { useEffect, useRef } from 'react';

const addThousandsSeparator = (numStr, separator) => {
  if (!separator) return numStr;
  return numStr.replace(/\B(?=(\d{3})+(?!\d))/g, separator);
};

/*
 * A number that counts up when `started` turns true.
 *
 * The server renders the FINAL number, not the starting one. It used to render
 * `fromNumber`, so the static HTML, the markdown twin built from it, a reader
 * with JavaScript off and anybody who prefers reduced motion all read "~0
 * commits", which is a claim, and a false one. The count is only rewound to
 * its start on the client, once the page knows it is going to animate it.
 */
const CountingNumber = ({
  number,
  fromNumber = 0,
  thousandsSeparator = ',',
  transition = { stiffness: 280, damping: 50 },
  delay = 0,
  started = false,
  ...props
}) => {
  const ref = useRef(null);
  const reduceMotion = useReducedMotion();

  const motionVal = useMotionValue(number);
  const springVal = useSpring(motionVal, transition);

  useEffect(() => {
    if (reduceMotion) {
      springVal.jump(number);
      motionVal.jump(number);
      return undefined;
    }
    if (started) {
      // Apply delay only when starting animation (convert seconds to milliseconds)
      const timeoutId = setTimeout(() => {
        motionVal.set(number);
      }, delay * 1000);

      return () => clearTimeout(timeoutId);
    }
    // Rewind instantly, out of view, so the count has somewhere to start from.
    springVal.jump(fromNumber);
    motionVal.jump(fromNumber);
    return undefined;
  }, [started, number, motionVal, springVal, delay, fromNumber, reduceMotion]);

  useEffect(() => {
    const render = (latest) => {
      if (ref.current) {
        ref.current.textContent = addThousandsSeparator(
          Math.round(latest).toString(),
          thousandsSeparator
        );
      }
    };
    render(springVal.get());
    const unsubscribe = springVal.on('change', render);
    return () => unsubscribe();
  }, [springVal, thousandsSeparator]);

  const finalText = addThousandsSeparator(number.toString(), thousandsSeparator);

  return (
    <span className="relative" data-slot="counting-number" {...props}>
      {/* Holds the final width so the count does not shift what follows it.
          The digits are drawn by CSS from the attribute, so the number is in
          the page's text exactly once. */}
      <span
        className="invisible opacity-0 before:content-[attr(data-width)]"
        data-width={finalText}
        aria-hidden="true"
      />
      <span className="absolute left-0" ref={ref}>
        {finalText}
      </span>
    </span>
  );
};

export default CountingNumber;
