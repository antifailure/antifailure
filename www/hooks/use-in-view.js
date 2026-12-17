'use client';

import { useCallback, useEffect, useRef, useState } from 'react';

// Whether an element is on screen. Returns `{ ref, inView }`, which also
// destructures as `[ref, inView]`. `triggerOnce` stops watching after the
// first time the element appears, for an animation that plays once.
const useInView = ({ threshold = 0, rootMargin = '0px', triggerOnce = false } = {}) => {
  const [node, setNode] = useState(null);
  const [inView, setInView] = useState(false);
  const doneRef = useRef(false);

  const ref = useCallback((element) => setNode(element), []);

  useEffect(() => {
    if (!node || doneRef.current) return undefined;
    if (typeof IntersectionObserver === 'undefined') {
      setInView(true);
      return undefined;
    }
    const observer = new IntersectionObserver(
      ([entry]) => {
        setInView(entry.isIntersecting);
        if (entry.isIntersecting && triggerOnce) {
          doneRef.current = true;
          observer.disconnect();
        }
      },
      { threshold, rootMargin }
    );
    observer.observe(node);
    return () => observer.disconnect();
  }, [node, threshold, rootMargin, triggerOnce]);

  const result = [ref, inView];
  result.ref = ref;
  result.inView = inView;
  return result;
};

export default useInView;
