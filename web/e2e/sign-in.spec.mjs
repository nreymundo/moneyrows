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

const field = (page, l) => page.getByLabel(l, { exact: true });
const isTxPost = (r) =>
  r.url().endsWith("/api/v1/transactions") && r.request().method() === "POST";
const createCategory = async (page, name) => {
  const isCatPost = (r) =>
    r.url().endsWith("/api/v1/categories") && r.request().method() === "POST";
  await field(page, "Category name").fill(name);
  const [catRes] = await Promise.all([
    page.waitForResponse(isCatPost),
    page.getByRole("button", { name: "Create category" }).click(),
  ]);
  expect(catRes.status()).toBe(201);
  await expect(page.getByText("Category created.")).toBeVisible();
};
const pickCategory = async (page, name) => {
  await field(page, "Category").click();
  const sheet = page.getByRole("dialog", { name: "Select category" });
  await expect(sheet).toBeVisible();
  await sheet.getByRole("button", { name, exact: true }).click();
  await expect(sheet).toHaveCount(0);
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

test("record expense, recents, searchable category sheet, rotation and 44px controls", async ({
  page,
}, { project }) => {
  const cat = `Groceries ${project.name}`;
  const pad200 = (prefix) => `${prefix} ${"w".repeat(200 - prefix.length - 1)}`;
  const alphaCat = pad200(`Alpha ${project.name}`);
  const cp = pad200(`Corner Bakery ${project.name}`);
  const f = (l) => field(page, l);
  const expectFits = async (locator) => {
    const m = await locator.evaluate((el) => {
      const r = el.getBoundingClientRect();
      return {
        w: r.width,
        h: r.height,
        clipped: el.scrollWidth > el.clientWidth + 1,
        right: r.right,
        vw: document.documentElement.clientWidth,
      };
    });
    expect(m.w >= 44 && m.h >= 44 && !m.clipped && m.right <= m.vw + 1).toBe(
      true,
    );
  };
  const expectNoHorizontalOverflow = async () => {
    const overflow = await page.evaluate(
      () =>
        document.documentElement.scrollWidth >
        document.documentElement.clientWidth,
    );
    expect(overflow).toBe(false);
  };

  await page.goto("/entry");
  await createCategory(page, cat);
  await createCategory(page, alphaCat);

  await f("Amount (EUR)").fill("12,50");
  await expect(f("Transaction type")).toHaveValue("expense");
  await expect(f("Transaction date")).toHaveValue(/^\d{2}\/\d{2}\/\d{4}$/);
  await f("Merchant").fill(cp);
  await pickCategory(page, cat);
  await page.getByRole("button", { name: "Add notes" }).click();
  await f("Notes").fill("Sourdough 🍞");

  const [res] = await Promise.all([
    page.waitForResponse(isTxPost),
    page.getByRole("button", { name: "Save transaction" }).click(),
  ]);
  expect(res.status()).toBe(201);

  const msg = `Saved €12.50 at ${cp} in ${cat}.`;
  await expect(page.getByText(msg)).toBeInViewport();
  for (const l of ["Amount (EUR)", "Merchant"])
    await expect(f(l)).toHaveValue("");
  await expect(f("Category")).toHaveText("Select a category");
  await expect(f("Notes")).toHaveCount(0);
  await shot(page, project, "expense-confirmed");

  const recentCpBtn = page.getByRole("button", { name: cp, exact: true });
  await expect(recentCpBtn).toBeVisible();
  for (const loc of [
    f("Amount (EUR)"),
    f("Transaction type"),
    f("Transaction date"),
    f("Merchant"),
    recentCpBtn,
    f("Category"),
    page.getByRole("button", { name: "Save transaction" }),
  ]) {
    await expectFits(loc);
  }
  await expectNoHorizontalOverflow();

  await f("Merchant").fill(`Corner Bakery ${project.name}`);
  const cpOption = page.getByRole("option", { name: cp, exact: true });
  await expect(cpOption).toBeVisible();
  await expectFits(cpOption);
  await expectNoHorizontalOverflow();
  await f("Merchant").fill("");

  await f("Category").click();
  const sheet = page.getByRole("dialog", { name: "Select category" });
  await expect(sheet).toBeVisible();
  const closeBtn = sheet.getByRole("button", { name: "Close category picker" });
  const searchInput = sheet.getByLabel("Search categories", { exact: true });
  await expect(closeBtn).toBeFocused();
  await expect(searchInput).not.toBeFocused();
  await expectFits(closeBtn);
  await expectFits(searchInput);
  const catBtn = sheet.getByRole("button", { name: cat, exact: true });
  const alphaBtn = sheet.getByRole("button", { name: alphaCat, exact: true });
  await expectFits(catBtn);
  await expectFits(alphaBtn);
  await expectNoHorizontalOverflow();
  const sheetButtons = await sheet
    .locator("button:not([aria-label='Close category picker'])")
    .allTextContents();
  expect(sheetButtons.indexOf(cat)).toBeGreaterThanOrEqual(0);
  expect(sheetButtons.indexOf(cat)).toBeLessThan(
    sheetButtons.indexOf(alphaCat),
  );
  expect(sheetButtons.filter((t) => t === cat)).toHaveLength(1);
  await shot(page, project, "entry-category-sheet");

  await searchInput.click();
  await expect(searchInput).toBeFocused();
  await searchInput.fill(`Alpha ${project.name}`);
  await expect(alphaBtn).toBeVisible();
  await expect(catBtn).toHaveCount(0);
  await page.keyboard.press("Escape");
  await expect(sheet).toHaveCount(0);
  await expect(f("Category")).toBeFocused();

  await f("Amount (EUR)").fill("8.25");
  await expect(page.getByText(msg)).toHaveCount(0);
  await recentCpBtn.click();
  await pickCategory(page, alphaCat);
  await expectFits(f("Category"));

  const orig = page.viewportSize();
  const alt =
    project.name === "webkit-iphone"
      ? { width: 844, height: 390 }
      : project.name === "webkit-ipad"
        ? { width: 507, height: 1194 }
        : { width: 640, height: 720 };
  await page.setViewportSize(alt);
  await expectNoHorizontalOverflow();
  await expect(f("Amount (EUR)")).toHaveValue("8.25");
  await expect(f("Merchant")).toHaveValue(cp);
  await expect(f("Category")).toHaveText(alphaCat);
  await expectFits(f("Category"));
  await expectFits(page.getByRole("button", { name: "Save transaction" }));
  if (orig) await page.setViewportSize(orig);

  const [res2] = await Promise.all([
    page.waitForResponse(isTxPost),
    page.getByRole("button", { name: "Save transaction" }).click(),
  ]);
  expect(res2.status()).toBe(201);
  const payload = res2.request().postDataJSON();
  expect(typeof payload.counterparty_id).toBe("string");
  expect(payload.counterparty_name).toBeUndefined();
  await expect(
    page.getByText(`Saved €8.25 at ${cp} in ${alphaCat}.`),
  ).toBeInViewport();
});

test("recover from lost save response after commit without duplicating", async ({
  page,
}, { project }) => {
  const cat = `Recovery ${project.name}`;
  const cp = `Signal Cafe ${project.name}`;
  await page.goto("/entry");
  await createCategory(page, cat);
  await field(page, "Amount (EUR)").fill("19.75");
  await field(page, "Merchant").fill(cp);
  await pickCategory(page, cat);

  let committedId = null;
  let firstKey = null;
  let postCount = 0;
  page.on("request", (req) => {
    if (req.url().endsWith("/api/v1/transactions") && req.method() === "POST")
      postCount += 1;
  });
  await page.route(
    "**/api/v1/transactions",
    async (route) => {
      if (route.request().method() !== "POST") return route.continue();
      firstKey = route.request().headers()["idempotency-key"] ?? null;
      const real = await route.fetch();
      expect(real.status()).toBe(201);
      committedId = (await real.json()).id;
      expect(typeof committedId).toBe("string");
      await route.abort("failed");
    },
    { times: 1 },
  );

  await page.getByRole("button", { name: "Save transaction" }).click();
  await expect(page.getByRole("button", { name: "Retry" })).toBeVisible();
  await expect(field(page, "Amount (EUR)")).toBeDisabled();
  await shot(page, project, "entry-uncertain");

  await page.getByRole("button", { name: "Abandon" }).click();
  const dlg = page.getByRole("dialog", { name: "Abandon uncertain save?" });
  await expect(dlg).toBeVisible();
  await shot(page, project, "entry-abandon-confirm");
  await dlg.getByRole("button", { name: "Cancel" }).click();
  await expect(dlg).toHaveCount(0);

  const [retryRes] = await Promise.all([
    page.waitForResponse(isTxPost),
    page.getByRole("button", { name: "Retry" }).click(),
  ]);
  expect(retryRes.status()).toBe(200);
  expect(retryRes.request().headers()["idempotency-key"]).toBe(firstKey);
  expect((await retryRes.json()).id).toBe(committedId);
  expect(postCount).toBe(2);

  const status = page
    .getByRole("status")
    .filter({ hasText: `Saved €19.75 at ${cp} in ${cat}.` });
  await expect(status).toBeInViewport();
  await expect(field(page, "Amount (EUR)")).toHaveValue("");
  await shot(page, project, "entry-retry-confirmed");
});
