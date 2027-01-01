import { readFileSync } from "node:fs";
import path from "node:path";

/**
 * The pages at /compare. The words of each one are in content/compare/<slug>.md, and its two drawings are beside them.
 * This file has what the list and the picture need. It is read while the site is built, never in a browser.
 */
export type Tool = {
  slug: string;
  name: string;
  /** The logo, a file in public/home/tools. */
  icon: string;
  group: string;
  /** What the tool does, for the list of all comparisons. */
  line: string;
  /** The color behind its half of the picture. `dark` is one that needs white letters. */
  back: string;
  dark?: boolean;
  /** What each half of the picture says. The page below says it too, so change them together. */
  them: string;
  us: string;
};

const REVIEW = "Tools that review your code";
const PERSON = "Tools that test your app like a person would";
const WRITE = "Tools for writing your own tests";
const DATA = "Tools for test data and test copies";
const SECURITY = "Tools that look for security problems";
export const GROUPS = [REVIEW, PERSON, WRITE, DATA, SECURITY];

export const TOOLS: Tool[] = [
  { slug: "coderabbit", name: "CodeRabbit", icon: "coderabbit.svg", group: REVIEW, back: "#ffe6d9", line: "Comments on each code change. Can also start your app and use it", them: "Comments on your code.", us: "Times your database changes." },
  { slug: "greptile", name: "Greptile", icon: "greptile.webp", group: REVIEW, back: "#48445a", dark: true, line: "Comments on each change with the rest of your code in mind. Can also start your app", them: "Maps your code, then comments.", us: "Sends traffic to a copy of your app." },
  { slug: "momentic", name: "Momentic", icon: "momentic.webp", group: PERSON, back: "#eefbd9", line: "Tests an app that is already running, from steps in plain English", them: "Tests an app you already run.", us: "Builds the app to test, too." },
  { slug: "qa-wolf", name: "QA Wolf", icon: "qawolf.webp", group: PERSON, back: "#3b3bef", dark: true, line: "Writes and runs tests for web, phone and desktop apps. You can pay its engineers to do it", them: "Its engineers can write your tests.", us: "You ask in plain English." },
  { slug: "meticulous", name: "Meticulous", icon: "meticulous.webp", group: PERSON, back: "#2a2130", dark: true, line: "Records people using your app, and plays the visits back after a change", them: "Plays back recorded visits.", us: "Runs your server for real." },
  { slug: "mabl", name: "mabl", icon: "mabl.webp", group: PERSON, back: "#f6e3fb", line: "A hosted tool for testing web pages, phone apps and APIs", them: "Tests the address you give it.", us: "Tests a copy on your own machine." },
  { slug: "autosana", name: "Autosana", icon: "autosana.webp", group: PERSON, back: "#ebebea", line: "Tests phone apps and websites, from steps in plain English", them: "Uses your phone app for you.", us: "Checks the data behind it, too." },
  { slug: "playwright", name: "Playwright", icon: "playwright.webp", group: WRITE, back: "#fde4e1", line: "Browser tests in code, in three browser families", them: "One test, three browsers.", us: "Can run your Playwright tests, too." },
  { slug: "cypress", name: "Cypress", icon: "cypress.svg", group: WRITE, back: "#dff3ec", line: "Browser tests against an app that you have already started", them: "Steps back through a failed test.", us: "Starts the app for you." },
  { slug: "selenium", name: "Selenium", icon: "selenium.svg", group: WRITE, back: "#e4edf5", line: "Lets your code control a real browser, in many languages", them: "Your code drives real browsers.", us: "Many checks need no code." },
  { slug: "puppeteer", name: "Puppeteer", icon: "puppeteer.svg", group: WRITE, back: "#d8f4ee", line: "A code library that controls Chrome or Firefox", them: "Your code moves the browser.", us: "Tells you what broke." },
  { slug: "k6", name: "k6", icon: "k6.svg", group: WRITE, back: "#e4deff", line: "Sends traffic to an app and measures how it holds up", them: "Sends a crowd to an address.", us: "Tries the old and the new, side by side." },
  { slug: "neon", name: "Neon", icon: "neon.svg", group: DATA, back: "#0f1112", dark: true, line: "Hosts Postgres databases, and copies one in seconds", them: "Copies your database.", us: "Copies your whole app." },
  { slug: "signadot", name: "Signadot", icon: "signadot.webp", group: DATA, back: "#dfe8ff", line: "Tests a changed service inside your Kubernetes cluster", them: "Starts only the parts you changed.", us: "Copies the whole app each time." },
  { slug: "tonic", name: "Tonic", icon: "tonic.webp", group: DATA, back: "#eeddff", line: "Makes safe test data, from your real data or from nothing", them: "Makes safe test data.", us: "Tests your app on safe data." },
  { slug: "localstack", name: "LocalStack", icon: "localstack.webp", group: DATA, back: "#1c1140", dark: true, line: "Imitates cloud services, such as Amazon S3, on your own machine", them: "Stands in for cloud services.", us: "Can run it inside your app’s copy." },
  { slug: "testcontainers", name: "Testcontainers", icon: "testcontainers.webp", group: DATA, back: "#d5eff3", line: "Starts the real tools that a test needs, such as a database", them: "Starts a database for your test.", us: "Starts your whole app." },
  { slug: "snyk", name: "Snyk", icon: "snyk.svg", group: SECURITY, back: "#e6e0fa", line: "Looks for security problems in your code, your packages and your setup files", them: "Finds unsafe packages.", us: "Finds what your change breaks." },
  { slug: "gitguardian", name: "GitGuardian", icon: "gitguardian.webp", group: SECURITY, back: "#0b1a3d", dark: true, line: "Finds leaked keys and passwords, also in old versions of your code", them: "Finds leaked keys, old ones too.", us: "Finds changes that lock your data." },
];

export type Block = { p: string } | { list: string[] } | { table: string[][] };
export type Part = { title: string; blocks: Block[] };
export type Comparison = { title: string; description: string; lead: string; parts: Part[]; checked: string };

const FOLDER = path.join(process.cwd(), "content/compare");
export const drawing = (slug: string, side: "them" | "us") => readFileSync(path.join(FOLDER, "drawings", `${slug}-${side}.svg`), "utf8").trim();

const cells = (line: string) => line.replace(/^\||\|$/g, "").split("|").map((cell) => cell.trim());

function blocksOf(text: string): Block[] {
  return text.trim().split(/\n{2,}/).map((block): Block => {
    const lines = block.split("\n");
    if (block.startsWith("|")) return { table: lines.filter((_, i) => i !== 1).map(cells) };
    if (block.startsWith("- ")) return { list: block.split(/\n(?=- )/).map((item) => item.slice(2).replace(/\s+/g, " ")) };
    return { p: lines.join(" ") };
  });
}

export function comparisonOf(slug: string): Comparison {
  const file = readFileSync(path.join(FOLDER, `${slug}.md`), "utf8");
  const [, head, body] = file.match(/^---\n([^]*?)\n---\n([^]*)$/) ?? [];
  const field = (name: string) => head?.match(new RegExp(`^${name}: (.+)$`, "m"))?.[1];
  const [title, description, checked] = [field("title"), field("description"), body?.match(/checked\s+(?:them\s+)?on\s+(\w+\s+\d+,\s+\d{4})/)?.[1]];
  if (!body || !title || !description || !checked) throw new Error(`content/compare/${slug}.md needs a title, a description and the day its facts were checked`);
  const [lead, ...rest] = body.split(/^## /m);
  return {
    title,
    description,
    checked: checked.replace(/\s+/g, " "),
    lead: lead!.trim().replace(/\s+/g, " "),
    parts: rest.map((part) => ({ title: part.slice(0, part.indexOf("\n")), blocks: blocksOf(part.slice(part.indexOf("\n"))) })),
  };
}
