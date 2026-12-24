/* The drawings of the app, drawn once and kept as images. They used to be drawn by three.js in every visitor's
   browser, which took seconds on a slow computer and downloaded more than the rest of the page. */
const SIZE = {
  caught: 448,
  machine: 718,
  task: 917,
  maze: 924,
  crowd: 1054,
  cheaper: 829,
  partsAll: 524,
  partsPages: 524,
  partsCode: 524,
  partsTraffic: 524,
  partsNone: 524,
  closed: 1040,
  tried: 706,
  copied: 708,
  pages: 741,
  data: 764,
  speed: 764,
  code: 764,
  github: 848,
  agent: 932,
  database: 807,
  machines: 979,
  queue: 563,
} as const;

export type ShotName = keyof typeof SIZE;

export function Shot({
  name,
  alt = "",
  sizes = "(max-width: 860px) 92vw, 640px",
  first = false,
  className,
}: {
  name: ShotName;
  alt?: string;
  sizes?: string;
  first?: boolean;
  className?: string;
}) {
  return (
    <img
      className={className ? `shot ${className}` : "shot"}
      src={`/home/drawings/${name}-1400.webp`}
      srcSet={`/home/drawings/${name}-720.webp 720w, /home/drawings/${name}-1400.webp 1400w`}
      sizes={sizes}
      width={1400}
      height={SIZE[name]}
      alt={alt}
      loading={first ? "eager" : "lazy"}
      fetchPriority={first ? "high" : undefined}
      decoding="async"
    />
  );
}
