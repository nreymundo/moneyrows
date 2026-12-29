import { expect, test as base } from "@playwright/test";
import AxeBuilder from "@axe-core/playwright";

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

const shot = async (page, project, name) => {
  expect((await new AxeBuilder({ page }).analyze()).violations).toEqual([]);
  await page.screenshot({
    path: `${project.outputDir}/${name}-${project.name}.png`,
  });
};

test("sign-in and logout journey", async ({ page, request }, { project }) => {
  const heading = (name) => page.getByRole("heading", { name });
  const sessionStatus = async () =>
    (await page.request.get("/api/v1/session")).status();
  const manifest = await (await request.get("/manifest.webmanifest")).json();
  expect(manifest.start_url).toBe("/entry");
  expect(manifest.icons?.length ?? 0).toBeGreaterThan(0);

  await page.goto("/entry");
  await expect(heading("New transaction")).toBeVisible();
  await expect(page).toHaveURL(/\/entry$/);
  await expect(heading("Dashboard")).toHaveCount(0);
  await shot(page, project, "entry");
  expect(await sessionStatus()).toBe(200);

  await page.getByRole("button", { name: "More" }).click();
  await page.getByRole("menuitem", { name: "Log out" }).click();
  await expect(page).toHaveURL(/\/signed-out$/);
  await expect(page.getByRole("link", { name: "Sign in" })).toBeVisible();
  await shot(page, project, "signed-out");
  expect(await sessionStatus()).toBe(401);
});

test("record expense, confirm after save, reset and hide", async ({ page }, {
  project,
}) => {
  const cat = `Groceries ${project.name}`;
  const cp = `Corner Bakery ${project.name}`;
  const f = (l) => page.getByLabel(l, { exact: true });
  await page.goto("/entry");
  await f("Category name").fill(cat);
  await page.getByRole("button", { name: "Create category" }).click();
  await expect(page.getByText("Category created.")).toBeVisible();

  await f("Amount (EUR)").fill("12,50");
  await expect(f("Transaction type")).toHaveValue("expense");
  await expect(f("Transaction date")).toHaveValue(/^\d{2}\/\d{2}\/\d{4}$/);
  await f("Merchant").fill(cp);
  await f("Category").selectOption({ label: cat });
  await page.getByRole("button", { name: "Add notes" }).click();
  await f("Notes").fill("Sourdough 🍞");

  const isPost = (r) =>
    r.url().endsWith("/api/v1/transactions") && r.request().method() === "POST";
  const [res] = await Promise.all([
    page.waitForResponse(isPost),
    page.getByRole("button", { name: "Save transaction" }).click(),
  ]);
  expect(res.status()).toBe(201);

  const msg = `Saved €12.50 at ${cp} in ${cat}.`;
  await expect(page.getByText(msg)).toBeInViewport();
  for (const l of ["Amount (EUR)", "Merchant", "Category"])
    await expect(f(l)).toHaveValue("");
  await expect(f("Notes")).toHaveCount(0);
  await shot(page, project, "expense-confirmed");

  await f("Amount (EUR)").fill("5");
  await expect(page.getByText(msg)).toHaveCount(0);
});
