import type { CSSProperties } from "react";

/* The drawings of the app, drawn once and kept as images. They used to be drawn by three.js in every visitor's
   browser, which took seconds on a slow computer and downloaded more than the rest of the page. */
const SIZE = {
  caught: 448,
  machine: 718,
  task: 917,
  maze: 924,
  crowd: 1054,
  cheaper: 829,
  whyCode: 1078,
  whyCodeFront: 1078,
  whySteps: 894,
  whySpeed: 1022,
  whySpeedFront: 1022,
  whyCopy: 1091,
  whyCopyFront: 1091,
  whyCopyLid: 1091,
  whyCopyLidB: 1091,
  whyUs: 879,
  whyUsFront: 879,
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
  // the use cases, then the pages under Resources: every page has its own
  saasBadge: 892,
  saasSeats: 718,
  saasSteps: 990,
  saasRooms: 951,
  saasHourglass: 1141,
  saasBridges: 637,
  finVault: 1051,
  finReader: 857,
  finTwice: 803,
  finScale: 896,
  finLedgers: 809,
  finCalls: 737,
  mktStall: 884,
  mktShelves: 891,
  mktTwice: 834,
  mktStuck: 709,
  mktStreet: 800,
  mktMail: 758,
  devSize: 976,
  devTerminal: 879,
  devRoad: 637,
  devBars: 1069,
  devOld: 843,
  devList: 1035,
  blogBook: 801,
  blogTiming: 950,
  blogScan: 927,
  blogDoors: 962,
  changeCrane: 1224,
  caseShelf: 1015,
  caseTwo: 743,
  caseFound: 805,
  caseRoad: 669,
  aboutBridge: 648,
  aboutTrain: 663,
  aboutBox: 1119,
  aboutFloor: 862,
  carBuild: 877,
  carGrow: 996,
  conTalk: 798,
  conBug: 887,
  conShow: 999,
  conLock: 952,
  secLetter: 788,
  secMail: 911,
} as const;

export type ShotName = keyof typeof SIZE;

/** How many times as wide as high a drawing is. */
export const wide = (name: ShotName) => Math.round((1400 / SIZE[name]) * 1000) / 1000;

export function Shot({
  name,
  alt = "",
  sizes = "(max-width: 860px) 92vw, 640px",
  first = false,
  className,
  style,
}: {
  name: ShotName;
  alt?: string;
  sizes?: string;
  first?: boolean;
  className?: string;
  style?: CSSProperties;
}) {
  return (
    <img
      className={className ? `shot ${className}` : "shot"}
      style={style}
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
