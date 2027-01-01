/*
 * What the top of each comparison says: on the left what the other tool does, on the colour of that company, and on the
 * right what Antifailure does. Both sentences say something that the page below also says, so change them together.
 * `dark` is a colour that needs white letters. The drawings are still pictures in src/assets/compare.
 */
interface Look {
  back: string;
  dark: boolean;
  them: string;
  us: string;
}

const looks: Record<string, Look> = {
  autosana: { back: "#ebebea", dark: false, them: "Uses your phone app for you.", us: "Checks the data behind it, too." },
  coderabbit: { back: "#ffe6d9", dark: false, them: "Comments on your code.", us: "Times your database changes." },
  cypress: { back: "#dff3ec", dark: false, them: "Steps back through a failed test.", us: "Starts the app for you." },
  gitguardian: { back: "#0b1a3d", dark: true, them: "Finds leaked keys, old ones too.", us: "Finds changes that lock your data." },
  greptile: { back: "#48445a", dark: true, them: "Maps your code, then comments.", us: "Sends traffic to a copy of your app." },
  index: { back: "#e9ecea", dark: false, them: "Most check one part of your app.", us: "Checks the whole app." },
  k6: { back: "#e4deff", dark: false, them: "Sends a crowd to an address.", us: "Tries the old and the new, side by side." },
  localstack: { back: "#1c1140", dark: true, them: "Stands in for cloud services.", us: "Can run it inside your app’s copy." },
  mabl: { back: "#f6e3fb", dark: false, them: "Tests the address you give it.", us: "Tests a copy on your own machine." },
  meticulous: { back: "#2a2130", dark: true, them: "Plays back recorded visits.", us: "Runs your server for real." },
  momentic: { back: "#eefbd9", dark: false, them: "Tests an app you already run.", us: "Builds the app to test, too." },
  neon: { back: "#0f1112", dark: true, them: "Copies your database.", us: "Copies your whole app." },
  playwright: { back: "#fde4e1", dark: false, them: "One test, three browsers.", us: "Can run your Playwright tests, too." },
  puppeteer: { back: "#d8f4ee", dark: false, them: "Your code moves the browser.", us: "Tells you what broke." },
  "qa-wolf": { back: "#3b3bef", dark: true, them: "Its engineers can write your tests.", us: "You ask in plain English." },
  selenium: { back: "#e4edf5", dark: false, them: "Your code drives real browsers.", us: "Many checks need no code." },
  signadot: { back: "#dfe8ff", dark: false, them: "Starts only the parts you changed.", us: "Copies the whole app each time." },
  snyk: { back: "#e6e0fa", dark: false, them: "Finds unsafe packages.", us: "Finds what your change breaks." },
  testcontainers: { back: "#d5eff3", dark: false, them: "Starts a database for your test.", us: "Starts your whole app." },
  tonic: { back: "#eeddff", dark: false, them: "Makes safe test data.", us: "Tests your app on safe data." },
};

export function lookOf(page: string): Look {
  const look = looks[page];
  if (!look) throw new Error(`the comparison ${page} has no line in looks.ts`);
  return look;
}

/** The colour of a company for the list of all comparisons. The logos are black, so a dark colour is turned from light to dark. */
export function tileOf(page: string): string {
  const { back, dark } = lookOf(page);
  return dark ? `--tile:#${(0xffffff - Number.parseInt(back.slice(1), 16)).toString(16).padStart(6, "0")};--flip:invert(1)` : `--tile:${back}`;
}
