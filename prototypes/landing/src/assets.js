// Every image and the film are read from where www already keeps them, so
// this prototype adds no binary to the repository.
import heroAurora from "../../../www/assets/hero/hero-aurora.png";
import ctaAtmosphere from "../../../www/assets/hero/cta-atmosphere.png";
import twinStack from "../../../www/assets/hero/twin-stack.png";
import demoPoster from "../../../www/public/home/antifailure-demo.jpg";
import demoFilm from "../../../www/public/home/antifailure-demo.mp4";
import sidhant from "../../../www/public/customers/sidhant-goyal.jpg";
import favicon from "../../../www/public/favicon.svg";

const ASSETS = {
  "img/hero-aurora.jpg": heroAurora,
  "img/cta-atmosphere.jpg": ctaAtmosphere,
  "img/twin-stack.jpg": twinStack,
  "home/antifailure-demo.jpg": demoPoster,
  "home/antifailure-demo.mp4": demoFilm,
  "customers/sidhant-goyal.jpg": sidhant,
};

export const asset = (p) => {
  const url = ASSETS[p];
  if (!url) throw new Error(`The prototype asked for ${p}, which assets.js does not map. Add it there.`);
  return url;
};

export { favicon };
