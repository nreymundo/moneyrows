import { cp, mkdtemp, rm } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { expect, test as base } from "@playwright/test";
import AxeBuilder from "@axe-core/playwright";

export { expect };
export const test = base.extend({
  baseURL: async ({}, use, testInfo) => {
    const slot =
      testInfo.config.workers === 1
        ? testInfo.config.projects.findIndex(
            (p) => p.name === testInfo.project.name,
          )
        : testInfo.parallelIndex;
    const slotURL = testInfo.config.metadata.baseURLs?.[slot];
    if (!slotURL) throw new Error(`Missing E2E baseURL for slot ${slot}`);
    await use(slotURL);
  },
  context: async ({ baseURL, browser, playwright }, use, testInfo) => {
    const opts = { ...testInfo.project.use, baseURL };
    const profileDir =
      testInfo.project.name === "firefox-desktop"
        ? await mkdtemp(join(tmpdir(), "moneyrows-ff-"))
        : null;
    let context;
    try {
      if (profileDir)
        await cp(process.env.MONEYROWS_E2E_FIREFOX_PROFILE, profileDir, {
          recursive: true,
        });
      context = profileDir
        ? await playwright.firefox.launchPersistentContext(profileDir, opts)
        : await browser.newContext(opts);
      await use(context);
    } finally {
      await context?.close();
      if (profileDir) await rm(profileDir, { recursive: true, force: true });
    }
  },
});

export const shot = async (page, project, name) => {
  expect((await new AxeBuilder({ page }).analyze()).violations).toEqual([]);
  await page.screenshot({
    path: `${project.outputDir}/${name}-${project.name}.png`,
  });
};
export const openSecondaryNav = async (page, project) => {
  if (project.name === "webkit-iphone") {
    await page.getByRole("button", { name: "Open navigation menu" }).click();
  }
};
export const field = (page, l) => page.getByLabel(l, { exact: true });
export const expectNoHorizontalOverflow = async (page) =>
  expect(
    await page.evaluate(
      () =>
        document.documentElement.scrollWidth >
        document.documentElement.clientWidth,
    ),
  ).toBe(false);
export const expectFits = async (locator) => {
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
const isPost = (path) => (r) =>
  r.url().endsWith(path) && r.request().method() === "POST";
export const isTxPost = isPost("/api/v1/transactions");
export const writeHeaders = async (page) => {
  const { csrf_token } = await (
    await page.request.get("/api/v1/session")
  ).json();
  return { Origin: new URL(page.url()).origin, "X-CSRF-Token": csrf_token };
};
export const createCategory = async (page, name) => {
  await field(page, "Category name").fill(name);
  const [catRes] = await Promise.all([
    page.waitForResponse(isPost("/api/v1/categories")),
    page.getByRole("button", { name: "Create category" }).click(),
  ]);
  expect(catRes.status()).toBe(201);
  await expect(page.getByText("Category created.")).toBeVisible();
  return (await catRes.json()).id;
};
export const startEntry = async (page, ...categories) => {
  await page.goto("/entry");
  for (const name of categories) await createCategory(page, name);
};
export const pickCategory = async (page, name) => {
  await field(page, "Category").click();
  const sheet = page.getByRole("dialog", { name: "Select category" });
  await expect(sheet).toBeVisible();
  await sheet.getByRole("button", { name, exact: true }).click();
  await expect(sheet).toHaveCount(0);
};
export const submitTx = async (page) => {
  const [res] = await Promise.all([
    page.waitForResponse(isTxPost),
    page.getByRole("button", { name: "Save transaction" }).click(),
  ]);
  expect(res.status()).toBe(201);
  return res;
};
export const editInOtherSession = async (
  playwright,
  baseURL,
  id,
  cents,
  notes,
) => {
  const other = await playwright.request.newContext({ baseURL });
  try {
    await other.get("/auth/login?return_to=/transactions");
    const [{ csrf_token }, tx] = await Promise.all([
      other.get("/api/v1/session").then((r) => r.json()),
      other.get(`/api/v1/transactions/${id}`).then((r) => r.json()),
    ]);
    const put = await other.put(`/api/v1/transactions/${id}`, {
      headers: {
        "If-Match": tx.etag,
        "X-CSRF-Token": csrf_token,
        Origin: new URL(baseURL).origin,
      },
      data: {
        type: tx.type,
        amount_cents: cents,
        currency: "EUR",
        transaction_date: tx.transaction_date,
        category_id: tx.category_id,
        counterparty_id: tx.counterparty_id,
        notes,
      },
    });
    expect(put.status()).toBe(200);
  } finally {
    await other.dispose();
  }
};
