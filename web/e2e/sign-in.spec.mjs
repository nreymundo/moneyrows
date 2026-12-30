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
const expectNoHorizontalOverflow = async (page) =>
  expect(
    await page.evaluate(
      () =>
        document.documentElement.scrollWidth >
        document.documentElement.clientWidth,
    ),
  ).toBe(false);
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
const isPost = (path) => (r) =>
  r.url().endsWith(path) && r.request().method() === "POST";
const isTxPost = isPost("/api/v1/transactions");
const createCategory = async (page, name) => {
  await field(page, "Category name").fill(name);
  const [catRes] = await Promise.all([
    page.waitForResponse(isPost("/api/v1/categories")),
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
const submitTx = async (page) => {
  const [res] = await Promise.all([
    page.waitForResponse(isTxPost),
    page.getByRole("button", { name: "Save transaction" }).click(),
  ]);
  expect(res.status()).toBe(201);
  return res;
};
const txRow = (page, isPhone, cpName) =>
  isPhone
    ? page.locator("li.tx-card", { hasText: cpName })
    : page.getByRole("table").locator("tr", { hasText: cpName });
const rowAction = async (page, isPhone, cpName, label) => {
  const row = txRow(page, isPhone, cpName);
  const btn = row.getByRole("button", { name: label, exact: true });
  if (isPhone && (await btn.count()) === 0)
    await row.getByRole("button", { name: new RegExp(cpName) }).click();
  return btn;
};
const editInOtherSession = async (playwright, baseURL, id, cents, notes) => {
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

  let dashOnEntry = 0;
  page.on("request", (r) => {
    if (r.url().includes("/api/v1/dashboard") && page.url().endsWith("/entry"))
      dashOnEntry += 1;
  });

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

  await submitTx(page);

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
  await expectNoHorizontalOverflow(page);

  await f("Merchant").fill(`Corner Bakery ${project.name}`);
  const cpOption = page.getByRole("option", { name: cp, exact: true });
  await expect(cpOption).toBeVisible();
  await expectFits(cpOption);
  await expectNoHorizontalOverflow(page);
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
  await expectNoHorizontalOverflow(page);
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
  await expectNoHorizontalOverflow(page);
  await expect(f("Amount (EUR)")).toHaveValue("8.25");
  await expect(f("Merchant")).toHaveValue(cp);
  await expect(f("Category")).toHaveText(alphaCat);
  await expectFits(f("Category"));
  await expectFits(page.getByRole("button", { name: "Save transaction" }));
  if (orig) await page.setViewportSize(orig);

  const res2 = await submitTx(page);
  const payload = res2.request().postDataJSON();
  expect(typeof payload.counterparty_id).toBe("string");
  expect(payload.counterparty_name).toBeUndefined();
  await expect(
    page.getByText(`Saved €8.25 at ${cp} in ${alphaCat}.`),
  ).toBeInViewport();
  expect(dashOnEntry).toBe(0);

  const [dashRes] = await Promise.all([
    page.waitForResponse(
      (r) =>
        r.url().includes("/api/v1/dashboard?today=") &&
        r.request().method() === "GET",
    ),
    page.getByRole("link", { name: "Dashboard" }).click(),
  ]);
  expect(dashRes.status()).toBe(200);
  const mtd = page.locator("section", { hasText: "Month to date" });
  const ytd = page.locator("section", { hasText: "Year to date" });
  for (const label of [
    "Income",
    "Net expenses",
    "Savings",
    "Savings rate",
    "Net investments",
    "Net cash flow",
  ]) {
    await expect(mtd.getByText(label, { exact: true })).toBeVisible();
    await expect(ytd.getByText(label, { exact: true })).toBeVisible();
  }
  await expect(page.getByRole("alert")).toHaveCount(0);
  const expectCardLayout = async (stacked) => {
    const m = await mtd.boundingBox();
    const y = await ytd.boundingBox();
    expect(m && y).toBeTruthy();
    expect(stacked ? y.y >= m.y + m.height - 1 : y.x >= m.x + m.width - 1).toBe(
      true,
    );
  };
  const isPhone = project.name === "webkit-iphone";
  await expectCardLayout(isPhone);
  await expectNoHorizontalOverflow(page);
  await shot(page, project, isPhone ? "dashboard-mobile" : "dashboard-wide");
  await page.setViewportSize({ width: 320, height: 667 });
  await expectCardLayout(true);
  await expectNoHorizontalOverflow(page);
  await page.setViewportSize({ width: 900, height: 900 });
  await expectCardLayout(false);
  await expectNoHorizontalOverflow(page);
  if (orig) await page.setViewportSize(orig);
});

test("recover from lost save response after commit without duplicating", async ({
  page,
  playwright,
}, { project }) => {
  const cat = `Recovery ${project.name}`;
  const cp = `Signal Cafe ${project.name}`;
  let dashOnEntry = 0;
  page.on("request", (r) => {
    if (r.url().includes("/api/v1/dashboard") && page.url().endsWith("/entry"))
      dashOnEntry += 1;
  });
  await page.goto("/entry");
  await createCategory(page, cat);
  await field(page, "Amount (EUR)").fill("19.75");
  await field(page, "Merchant").fill(cp);
  await pickCategory(page, cat);

  const btn = (name) => page.getByRole("button", { name });
  let committedId = null;
  let firstKey = null;
  let postCount = 0;
  page.on("request", (r) => {
    if (r.url().endsWith("/api/v1/transactions") && r.method() === "POST")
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

  await btn("Save transaction").click();
  await expect(btn("Retry")).toBeVisible();
  await expect(field(page, "Amount (EUR)")).toBeDisabled();
  await shot(page, project, "entry-uncertain");

  await btn("Abandon").click();
  const dlg = page.getByRole("dialog", { name: "Abandon uncertain save?" });
  await expect(dlg).toBeVisible();
  await shot(page, project, "entry-abandon-confirm");
  await dlg.getByRole("button", { name: "Cancel" }).click();
  await expect(dlg).toHaveCount(0);

  const baseURL = project.use.baseURL;
  await editInOtherSession(
    playwright,
    baseURL,
    committedId,
    2400,
    "Edited elsewhere",
  );

  const [retryRes] = await Promise.all([
    page.waitForResponse(isTxPost),
    btn("Retry").click(),
  ]);
  expect(retryRes.status()).toBe(200);
  expect(retryRes.request().headers()["idempotency-key"]).toBe(firstKey);
  expect((await retryRes.json()).id).toBe(committedId);
  expect(postCount).toBe(2);

  await expect(
    page
      .getByRole("status")
      .filter({ hasText: `Saved €19.75 at ${cp} in ${cat}.` }),
  ).toBeInViewport();
  await expect(field(page, "Amount (EUR)")).toHaveValue("");
  await expectFits(btn("Edit original"));
  await expectFits(btn("Delete to trash"));
  await shot(page, project, "entry-retry-confirmed");

  const dbtn = (d, n) => d.getByRole("button", { name: n });
  await btn("Edit original").click();
  const revDlg = page.getByRole("dialog", {
    name: "Review changes before editing",
  });
  for (const t of [/Current: €24\.00 · Submitted: €19\.75/, /Edited elsewhere/])
    await expect(revDlg.getByText(t)).toBeVisible();
  await expectNoHorizontalOverflow(page);
  await shot(page, project, "entry-correction-review");
  await dbtn(revDlg, "Continue to edit").click();

  const editDlg = page.getByRole("dialog", { name: "Edit transaction" });
  await editInOtherSession(
    playwright,
    baseURL,
    committedId,
    2550,
    "After review edit",
  );
  await field(editDlg, "Amount (EUR)").fill("26.50");
  await dbtn(editDlg, "Save changes").click();
  await expect(editDlg.getByText(/€25\.50/)).toBeVisible();
  await expect(field(editDlg, "Amount (EUR)")).toHaveValue("26.50");
  for (const n of ["Review my changes", "Apply my changes"])
    await dbtn(editDlg, n).click();
  await btn("Confirm reapply").click();
  await expect(editDlg).toHaveCount(0);
  await expect(page).toHaveURL(/\/entry$/);
  await expect(
    page.getByRole("status").filter({ hasText: "€26.50" }),
  ).toBeVisible();
  await expect(btn("Edit original")).toBeFocused();

  await btn("Delete to trash").click();
  await dbtn(
    page.getByRole("dialog", { name: "Move transaction to trash?" }),
    "Confirm delete to trash",
  ).click();
  await expect(
    page.getByRole("status").filter({ hasText: "Transaction moved to trash." }),
  ).toBeVisible();
  await expect(btn("Edit original")).toHaveCount(0);
  expect(dashOnEntry).toBe(0);
});

test("browse transactions: inclusive range, clear, empty, responsive sort/expand and resize", async ({
  page,
}, { project }) => {
  const yr =
    project.name === "firefox-desktop"
      ? "2021"
      : project.name === "webkit-iphone"
        ? "2022"
        : "2023";
  const cat = `History ${project.name}`;
  const oldCp = `Old Bakery ${project.name}`;
  const newCp = `Alpha Market ${project.name}`;
  const note = `Historic note ${project.name} ${"n".repeat(80)}`;
  const applyRange = async (from, to) => {
    await field(page, "From date").fill(from);
    await field(page, "To date").fill(to);
    await page.getByRole("button", { name: "Apply" }).click();
  };
  const saveTx = async (amt, dt, cp, n) => {
    await field(page, "Amount (EUR)").fill(amt);
    await field(page, "Transaction date").fill(dt);
    await field(page, "Merchant").fill(cp);
    await pickCategory(page, cat);
    if (n) {
      await page.getByRole("button", { name: "Add notes" }).click();
      await field(page, "Notes").fill(n);
    }
    await submitTx(page);
  };

  await page.goto("/entry");
  await createCategory(page, cat);
  await saveTx("55.00", `15/06/${yr}`, oldCp, note);
  await saveTx("14.20", `20/06/${yr}`, newCp, "");

  await page.getByRole("link", { name: "Transactions" }).click();
  await expect(page).toHaveURL(/\/transactions$/);
  await expect(
    page.getByRole("heading", { name: "Transactions" }),
  ).toBeVisible();
  await applyRange(`01/06/${yr}`, `30/06/${yr}`);
  await expect(page.getByText(oldCp)).toBeVisible();
  await expect(page.getByText(newCp)).toBeVisible();

  const orig = page.viewportSize();
  const isPhone = project.name === "webkit-iphone";
  const toggle = isPhone
    ? page.getByRole("button", { name: new RegExp(oldCp) })
    : page
        .getByRole("table")
        .locator("tr", { hasText: oldCp })
        .getByRole("button", { name: /details|hide/i });
  await expect(toggle).not.toHaveAttribute("aria-controls", /.+/);
  await toggle.click();
  await expect(toggle).toHaveAttribute("aria-controls", /^tx-/);
  await expect(page.getByText(note)).toBeVisible();
  await shot(
    page,
    project,
    isPhone ? "transactions-mobile" : "transactions-wide",
  );

  await page.setViewportSize({ width: 320, height: 667 });
  await expect(page.getByRole("table")).toHaveCount(0);
  await expect(page.getByText(note)).toBeVisible();
  await expectNoHorizontalOverflow(page);

  await page.setViewportSize({ width: 768, height: 900 });
  const tbl = page.getByRole("table");
  await expect(tbl).toBeVisible();
  await expect(page.getByText(note)).toBeVisible();
  await expectNoHorizontalOverflow(page);
  await expect(tbl.locator("tbody tr").first()).toContainText(newCp);
  await tbl.getByRole("button", { name: /amount/i }).click();
  await expect(
    tbl.getByRole("columnheader", { name: /amount/i }),
  ).toHaveAttribute("aria-sort", "descending");
  await expect(tbl.getByRole("button", { name: /amount/i })).toBeFocused();
  await expect(tbl.locator("tbody tr").first()).toContainText(oldCp);
  await tbl.getByRole("button", { name: /amount/i }).click();
  await expect(
    tbl.getByRole("columnheader", { name: /amount/i }),
  ).toHaveAttribute("aria-sort", "ascending");
  await expect(tbl.getByRole("button", { name: /amount/i })).toBeFocused();
  await expect(tbl.locator("tbody tr").first()).toContainText(newCp);

  if (orig) await page.setViewportSize(orig);
  if (!isPhone) {
    await expect(
      page.getByRole("columnheader", { name: /amount/i }),
    ).toHaveAttribute("aria-sort", "ascending");
  }

  await applyRange(`15/06/${yr}`, `15/06/${yr}`);
  await expect(page.getByText(oldCp).first()).toBeVisible();
  await expect(page.getByText(newCp)).toHaveCount(0);

  await applyRange("01/01/2010", "31/12/2010");
  await expect(
    page.getByText("No transactions in this date range."),
  ).toBeVisible();
  await page.getByRole("button", { name: "Clear range" }).click();
  await expect(field(page, "From date")).toHaveValue("");
  await expect(page.getByText(newCp)).toBeVisible();
  await expectNoHorizontalOverflow(page);

  const trashBtn = await rowAction(page, isPhone, oldCp, "Move to trash");
  await expectFits(trashBtn);
  await trashBtn.click();
  await expect(page.getByText("Transaction moved to trash.")).toBeVisible();
  await expect(page.getByText(oldCp)).toHaveCount(0);

  await page.getByRole("link", { name: "Trash", exact: true }).click();
  await expect(page).toHaveURL(/\/transactions\/trash$/);
  await expect(page.getByRole("heading", { name: "Trash" })).toBeVisible();
  await expect(page.getByText(oldCp)).toBeVisible();
  await expect(page.getByRole("button", { name: /edit/i })).toHaveCount(0);
  const restoreBtn = await rowAction(page, isPhone, oldCp, "Restore");
  await expectFits(restoreBtn);
  await expectNoHorizontalOverflow(page);
  await shot(page, project, "transactions-trash");

  await restoreBtn.click();
  await expect(page.getByText("Transaction restored.")).toBeVisible();
  await expect(page.getByText(oldCp)).toHaveCount(0);

  await page.getByRole("link", { name: "Active", exact: true }).click();
  await expect(page).toHaveURL(/\/transactions$/);
  await expect(page.getByText(oldCp)).toBeVisible();

  const origin = new URL(page.url()).origin;
  const { csrf_token: csrf } = await (
    await page.request.get("/api/v1/session")
  ).json();
  const list = await (
    await page.request.get(
      `/api/v1/transactions?date_from=${yr}-06-15&date_to=${yr}-06-15`,
    )
  ).json();
  const staleTarget = list.transactions.find(
    (t) => t.counterparty_name === oldCp,
  );
  expect(staleTarget).toBeTruthy();
  const bgTrash = await page.request.post(
    `/api/v1/transactions/${staleTarget.id}/trash`,
    {
      headers: {
        Origin: origin,
        "X-CSRF-Token": csrf,
        "If-Match": staleTarget.etag,
      },
    },
  );
  expect(bgTrash.status()).toBe(204);

  const staleBtn = await rowAction(page, isPhone, oldCp, "Move to trash");
  await staleBtn.click();
  await expect(page.getByRole("alert")).toContainText(/changed/i);
  await expect(page.getByText(oldCp)).toHaveCount(0);
});

test("journey 6: manage references", async ({ page }, { project }) => {
  const n = project.name;
  const [orig, renamed, cp] = [`Transit ${n}`, `Commute ${n}`, `Metro ${n}`];
  const row = (t) => page.locator("li", { hasText: t });
  const btn = (el, name) => el.getByRole("button", { name });
  const nav = (name) => page.getByRole("link", { name }).click();
  await page.goto("/entry");
  await createCategory(page, orig);
  await field(page, "Amount (EUR)").fill("14.50");
  await field(page, "Merchant").fill(cp);
  await pickCategory(page, orig);
  await submitTx(page);
  await nav("References");
  await expect(row(orig)).toContainText(/Active.*In use/);
  await expect(btn(row(orig), "Delete")).toBeDisabled();
  await expect(row(cp)).toContainText("In use");
  await expect(btn(row(cp), "Archive")).toHaveCount(0);
  await btn(row(orig), "Rename").click();
  const renDlg = page.getByRole("dialog", { name: "Rename category" });
  await renDlg.getByLabel("New name").fill(renamed);
  await btn(renDlg, "Save name").click();
  await expect(renDlg).toHaveCount(0);
  await shot(page, project, "references-renamed");
  await btn(row(renamed), "Archive").click();
  await expect(row(renamed)).toContainText(/Archived.*In use/);
  await shot(page, project, "references-archived");
  await nav("Transactions");
  const txRow = page.locator("tbody tr, li.tx-card", { hasText: cp });
  await expect(txRow).toContainText(new RegExp(`${renamed}.*Archived`));
  await expect(txRow).not.toContainText(orig);
  await nav("Entry");
  await field(page, "Category").click();
  const sheet = page.getByRole("dialog", { name: "Select category" });
  await expect(btn(sheet, renamed)).toHaveCount(0);
  await page.keyboard.press("Escape");
  await field(page, "Category name").fill(renamed.toUpperCase());
  await btn(page, "Create category").click();
  await btn(page, "Restore category").click();
  await pickCategory(page, renamed);
});

test("journey 4: create, edit with conflict, trash, restore, trash and permanent delete", async ({
  page,
  playwright,
}, { project }) => {
  const cat = `EditCat ${project.name}`;
  const cp = `EditShop ${project.name}`;
  const isPhone = project.name === "webkit-iphone";
  await page.goto("/entry");
  await createCategory(page, cat);
  await field(page, "Amount (EUR)").fill("42.50");
  await field(page, "Transaction date").fill("15/05/2019");
  await field(page, "Merchant").fill(cp);
  await pickCategory(page, cat);
  const { id } = await (await submitTx(page)).json();
  await page.getByRole("link", { name: "Transactions" }).click();
  const row = txRow(page, isPhone, cp);
  const rowBtn = (label) => rowAction(page, isPhone, cp, label);
  const editBtn = await rowBtn("Edit");
  await editBtn.click();
  const dlg = page.getByRole("dialog", { name: "Edit transaction" });
  const dbtn = (n) => dlg.getByRole("button", { name: n });
  await expect(dlg).toBeVisible();
  const box = await dlg.boundingBox();
  const vp = page.viewportSize();
  expect(isPhone ? box.width >= vp.width - 2 : box.width < vp.width).toBe(true);
  expect(
    (await dbtn("Save changes").boundingBox()).height,
  ).toBeGreaterThanOrEqual(44);
  await expectNoHorizontalOverflow(page);
  await shot(page, project, "transactions-edit");
  await field(dlg, "Amount (EUR)").fill("60.00");
  await field(dlg, "Notes").fill("Session A edit");
  await editInOtherSession(
    playwright,
    project.use.baseURL,
    id,
    5100,
    "Session B edit",
  );
  await dbtn("Save changes").click();
  for (const t of [/changed in another session/i, /€51\.00/, /Session B edit/])
    await expect(dlg.getByText(t)).toBeVisible();
  await expect(field(dlg, "Amount (EUR)")).toHaveValue("60.00");
  await expect(field(dlg, "Notes")).toHaveValue("Session A edit");
  await expectNoHorizontalOverflow(page);
  await shot(page, project, "transactions-edit-conflict");
  await dbtn("Review my changes").click();
  await dbtn("Apply my changes").click();
  await page.getByRole("button", { name: "Confirm reapply" }).click();
  await expect(dlg).toHaveCount(0);
  await expect(editBtn).toBeFocused();
  await expect(row).toContainText("€60.00");

  await (await rowBtn("Move to trash")).click();
  await expect(page.getByText("Transaction moved to trash.")).toBeVisible();
  await page.getByRole("link", { name: "Trash", exact: true }).click();
  await expect(row).toContainText("€60.00");
  await (await rowBtn("Restore")).click();
  await expect(page.getByText("Transaction restored.")).toBeVisible();
  await page.getByRole("link", { name: "Active", exact: true }).click();
  await expect(row).toContainText("€60.00");
  await (await rowBtn("Move to trash")).click();
  await expect(page.getByText("Transaction moved to trash.")).toBeVisible();
  await page.getByRole("link", { name: "Trash", exact: true }).click();
  await expect(row).toContainText("€60.00");

  const emptyBtn = page.getByRole("button", {
    name: "Empty trash",
    exact: true,
  });
  await expectFits(emptyBtn);
  await emptyBtn.click();
  const emptyDlg = page.getByRole("dialog", { name: "Empty trash?" });
  await expect(emptyDlg).toBeVisible();
  await expectFits(emptyDlg.getByRole("button", { name: "Empty trash" }));
  await expectNoHorizontalOverflow(page);
  await emptyDlg.getByRole("button", { name: "Cancel" }).click();
  await expect(emptyDlg).toHaveCount(0);
  await expect(row).toContainText("€60.00");

  const delBtn = await rowBtn("Delete permanently");
  await expectFits(delBtn);
  await delBtn.click();
  const delDlg = page.getByRole("dialog", {
    name: "Delete transaction permanently?",
  });
  await expect(delDlg).toBeVisible();
  await expectFits(delDlg.getByRole("button", { name: "Delete permanently" }));
  await expectNoHorizontalOverflow(page);
  await shot(page, project, "transactions-delete-confirm");
  await delDlg.getByRole("button", { name: "Cancel" }).click();
  await expect(delDlg).toHaveCount(0);
  await expect(row).toContainText("€60.00");

  await (await rowBtn("Delete permanently")).click();
  await delDlg.getByRole("button", { name: "Delete permanently" }).click();
  await expect(
    page.getByText("Transaction permanently deleted."),
  ).toBeVisible();
  await expect(page.getByText(cp)).toHaveCount(0);

  await page.getByRole("link", { name: "Active", exact: true }).click();
  await expect(page.getByText(cp)).toHaveCount(0);
  await page.getByRole("link", { name: "References" }).click();
  await expect(page.locator("li", { hasText: cat })).toContainText("Unused");
  await expect(page.locator("li", { hasText: cp })).toContainText("Unused");
});
