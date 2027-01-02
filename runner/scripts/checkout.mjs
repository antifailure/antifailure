// One click, no retries. Only the confirmation on the page decides this result.
import { chromium } from 'playwright';

const [, , origin, path, confirmation] = process.argv;
const browser = await chromium.launch();
try {
  const page = await browser.newPage();
  await page.goto(new URL(path, origin).href);
  await page.getByRole('button', { name: 'Place order' }).click();
  await page.getByText(confirmation, { exact: true }).waitFor({ timeout: 5000 });
} finally {
  await browser.close();
}
