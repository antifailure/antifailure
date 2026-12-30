import { Merge } from "./Merge";
import "./tools.css";

/** The tools in the picture. The Compare menu in the header leads to the comparison with each of them, see lib/nav.ts. */
const TOOLS: [string, string][] = [
  ["Cypress", "cypress.svg"],
  ["Greptile", "greptile.webp"],
  ["Momentic", "momentic.webp"],
  ["Snyk", "snyk.svg"],
  ["Playwright", "playwright.webp"],
  ["CodeRabbit", "coderabbit.svg"],
  ["Signadot", "signadot.webp"],
  ["Selenium", "selenium.svg"],
  ["QA Wolf", "qawolf.webp"],
  ["k6", "k6.svg"],
  ["Autosana", "autosana.webp"],
  ["Tonic", "tonic.webp"],
  ["mabl", "mabl.webp"],
  ["LocalStack", "localstack.webp"],
  ["Puppeteer", "puppeteer.svg"],
  ["Meticulous", "meticulous.webp"],
  ["GitGuardian", "gitguardian.webp"],
  ["Testcontainers", "testcontainers.webp"],
];

/** All the tools become one. */
export function Tools() {
  return <Merge tools={TOOLS} />;
}
