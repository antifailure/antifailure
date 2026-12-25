/** The drawing of each post. One written in the website editor gets the notebook. */
const COVERS = /** @type {const} */ ({
  'what-staging-misses-about-migrations': 'blogTiming',
  'proving-the-masking-worked': 'blogScan',
  'five-answers-to-an-outbound-call': 'blogDoors',
});

export const coverOf = (slug) => COVERS[slug] ?? 'blogBook';
