'use client';

import { useCallback, useEffect, useRef } from 'react';

// Calls `callback` at most `fps` times a second, and once more after the last
// call so the final scroll position is always the one acted on.
const useThrottleCallback = (callback, fps = 30) => {
  const callbackRef = useRef(callback);
  const lastRef = useRef(0);
  const timeoutRef = useRef(null);

  useEffect(() => {
    callbackRef.current = callback;
  }, [callback]);

  useEffect(() => () => clearTimeout(timeoutRef.current), []);

  return useCallback(
    (...args) => {
      const wait = 1000 / fps;
      const elapsed = Date.now() - lastRef.current;
      clearTimeout(timeoutRef.current);
      if (elapsed >= wait) {
        lastRef.current = Date.now();
        callbackRef.current(...args);
      } else {
        timeoutRef.current = setTimeout(() => {
          lastRef.current = Date.now();
          callbackRef.current(...args);
        }, wait - elapsed);
      }
    },
    [fps]
  );
};

export default useThrottleCallback;
