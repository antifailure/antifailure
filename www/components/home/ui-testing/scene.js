// The board is one drawing. These are its measurements, and nothing here knows
// about scrolling.
export const PW = 800;
export const PH = 534;

const WIDE = {
  w: 4040, h: 2500,
  at: {
    signin: [0, 0], home: [1080, 0], orders: [2160, 0], order: [3240, 0],
    accept: [0, 780], team: [1080, 780], billing: [2160, 780], checkout: [3240, 780],
    search: [0, 1560], settings: [1080, 1560],
  },
  drum: [3180, 1620], socket: [2960, 1990], feed: [1880, 1990],
};
const TALL = {
  w: 1880, h: 4480,
  at: {
    signin: [0, 0], home: [1080, 0], accept: [0, 700], team: [1080, 700], orders: [0, 1400], order: [1080, 1400],
    billing: [0, 2100], checkout: [1080, 2100], search: [0, 2800], settings: [1080, 2800],
  },
  drum: [1080, 3560], socket: [860, 3930], feed: [400, 3334],
};
export const board = (tall) => (tall ? TALL : WIDE);

// What leads where, and how many steps from the change each page is.
export const LINKS = [
  ['team', 'accept'], ['team', 'billing'], ['team', 'home'], ['team', 'settings'],
  ['accept', 'signin'], ['home', 'orders'], ['billing', 'checkout'], ['settings', 'search'],
  ['orders', 'order'], ['signin', 'home'], ['checkout', 'order'], ['search', 'accept'],
];
export const DEPTH = { team: 0, accept: 1, billing: 1, home: 1, settings: 1, signin: 2, orders: 2, checkout: 2, search: 2, order: 3 };

/** A cable leaves the side of a page that faces the other one, and hangs. */
export function cable(b, from, to) {
  const [ax, ay] = b.at[from];
  const [bx, by] = b.at[to];
  if (Math.abs(ax - bx) > PW) {
    const right = bx > ax;
    const y0 = ay + PH * 0.56;
    const y1 = by + PH * 0.5;
    const x0 = ax + (right ? PW : 0);
    const x1 = bx + (right ? 0 : PW);
    const sag = 46 + Math.abs(y1 - y0) * 0.1;
    return [[x0, y0], [x0 + (x1 - x0) * 0.3, y0 + sag], [x0 + (x1 - x0) * 0.7, y1 + sag], [x1, y1]];
  }
  const down = by > ay;
  const x = ax + PW * (from < to ? 0.38 : 0.62);
  const y0 = ay + (down ? PH : 0);
  const y1 = by + (down ? 0 : PH);
  return [[x, y0], [x + 60, y0 + (y1 - y0) * 0.35], [x - 60, y0 + (y1 - y0) * 0.65], [x, y1]];
}
export const path = ([a, b, c, d]) => `M${a}C${b} ${c} ${d}`;
export const along = ([a, b, c, d], t) => [0, 1].map((i) => (1 - t) ** 3 * a[i] + 3 * (1 - t) ** 2 * t * b[i] + 3 * (1 - t) * t * t * c[i] + t ** 3 * d[i]);

// Twelve people, the pages each one goes through, and the four who stop.
export const PEOPLE = [
  { way: ['signin', 'home', 'orders', 'order'] },
  { way: ['team', 'billing', 'checkout'], stuck: 'Paid twice' },
  { way: ['home', 'orders'] },
  { way: ['team', 'accept', 'signin'], stuck: 'Can’t get in' },
  { way: ['settings', 'search', 'accept'] },
  { way: ['signin', 'home', 'orders'], stuck: 'Can’t read it' },
  { way: ['billing', 'checkout', 'order'] },
  { way: ['team', 'home', 'orders', 'order'] },
  { way: ['team', 'settings'], stuck: 'Lost it' },
  { way: ['accept', 'signin', 'home'] },
  { way: ['team', 'billing'] },
  { way: ['home', 'orders', 'order'] },
];
