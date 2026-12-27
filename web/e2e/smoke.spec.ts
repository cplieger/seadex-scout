import { expect, test } from "@playwright/test";

interface Violations {
  __cspViolations?: string[];
}

test("the e2e build's empty page loads with no CSP violation and no console error", async ({
  page,
}) => {
  const errors: string[] = [];
  page.on("console", (m) => {
    if (m.type() === "error") {
      errors.push(`${m.text()} (${m.location().url})`);
    }
  });
  page.on("pageerror", (e) => {
    errors.push(e.message);
  });
  const failed: string[] = [];
  page.on("response", (r) => {
    if (r.status() >= 400) {
      failed.push(`${String(r.status())} ${r.url()}`);
    }
  });
  // An init script runs before the page's own scripts, so it hears a violation the first
  // paint raises.
  await page.addInitScript(() => {
    const w = window as Window & Violations;
    w.__cspViolations = [];
    document.addEventListener("securitypolicyviolation", (e) => {
      w.__cspViolations?.push(`${e.violatedDirective} ${e.blockedURI}`);
    });
  });

  const res = await page.goto("/e2e/empty", { waitUntil: "load" });
  expect(res?.status()).toBe(200);
  await expect(page.locator("main")).toHaveCount(1);
  await expect(page).toHaveTitle(/\S/);
  expect(await page.locator("html").getAttribute("lang")).toBeTruthy();
  const sheets = await page.evaluate(() => document.styleSheets.length);
  expect(sheets).toBeGreaterThan(0);

  const violations = await page.evaluate(() => (window as Window & Violations).__cspViolations);
  expect(violations).toEqual([]);
  expect(errors).toEqual([]);
  expect(failed).toEqual([]);
});
