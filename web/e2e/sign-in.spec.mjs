import { expect, test as base } from "@playwright/test";
import AxeBuilder from "@axe-core/playwright";

const artifacts = process.env.MONEYROWS_E2E_ARTIFACTS;

const test = base.extend({
  context: async ({ browser, playwright }, use, testInfo) => {
    const context =
      testInfo.project.name === "firefox-desktop"
        ? await playwright.firefox.launchPersistentContext(
            process.env.MONEYROWS_E2E_FIREFOX_PROFILE,
            testInfo.project.use,
          )
        : await browser.newContext(testInfo.project.use);
    await use(context);
    await context.close();
  },
});

test("sign-in and logout journey", async ({ page, request }, testInfo) => {
  const heading = (name) => page.getByRole("heading", { name });
  const shot = async (name) => {
    const accessibility = await new AxeBuilder({ page }).analyze();
    expect(accessibility.violations).toEqual([]);
    await page.screenshot({
      path: `${artifacts}/${name}-${testInfo.project.name}.png`,
    });
  };

  const manifest = await (await request.get("/manifest.webmanifest")).json();
  expect(manifest.start_url).toBe("/entry");
  expect(manifest.icons?.length ?? 0).toBeGreaterThan(0);

  await page.goto("/entry");
  await expect(heading("New transaction")).toBeVisible();
  await expect(page).toHaveURL(/\/entry$/);
  await expect(heading("Dashboard")).toHaveCount(0);

  await shot("entry");

  await page.getByRole("button", { name: "More" }).click();
  await page.getByRole("menuitem", { name: "Log out" }).click();
  await expect(page).toHaveURL(/\/signed-out$/);
  await expect(page.getByRole("link", { name: "Sign in" })).toBeVisible();
  await shot("signed-out");

  expect((await page.request.get("/api/v1/session")).status()).toBe(401);
});
