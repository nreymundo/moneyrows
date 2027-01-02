import * as h from "./helpers.mjs";
const { expect, test } = h;

const trackDashOnEntry = (page) => {
  let n = 0;
  page.on("request", (r) => {
    if (r.url().includes("/api/v1/dashboard") && page.url().endsWith("/entry"))
      n += 1;
  });
  return () => n;
};

test("record expense, recents, searchable category sheet, rotation and 44px controls", async ({
  page,
}, { project }) => {
  test.setTimeout(60_000);
  const cat = `Groceries ${project.name}`;
  const pad200 = (prefix) => `${prefix} ${"w".repeat(200 - prefix.length - 1)}`;
  const alphaCat = pad200(`Alpha ${project.name}`);
  const cp = pad200(`Corner Bakery ${project.name}`);
  const f = (l) => h.field(page, l);

  const dashOnEntry = trackDashOnEntry(page);

  await page.clock.setFixedTime(new Date(2026, 0, 1, 12, 0, 0));
  await h.startEntry(page, cat, alphaCat);

  await f("Amount (EUR)").fill("12,50");
  const typeGroup = page.getByRole("group", { name: "Transaction type" });
  const expBtn = typeGroup.getByRole("button", {
    name: "Expense",
    exact: true,
  });
  await expect(expBtn).toHaveAttribute("aria-pressed", "true");
  await expect(typeGroup.getByRole("button")).toHaveCount(5);
  await expect(f("Transaction date")).toHaveValue(/^\d{2}\/\d{2}\/\d{4}$/);
  await f("Merchant").fill(cp);
  await h.pickCategory(page, cat);
  await page.getByRole("button", { name: "Add notes" }).click();
  await f("Notes").fill("Sourdough 🍞");

  await h.submitTx(page);

  const msg = `Saved €12.50 at ${cp} in ${cat}.`;
  await expect(page.getByText("Transaction saved")).toBeInViewport();
  await expect(page.getByText("€12.50", { exact: true })).toBeInViewport();
  await expect(page.getByText(cp, { exact: true }).first()).toBeInViewport();
  await expect(page.getByRole("status").filter({ hasText: msg })).toHaveCount(
    1,
  );
  for (const n of ["Edit original", "Delete to trash"])
    await h.expectFits(page.getByRole("button", { name: n }));
  for (const l of ["Amount (EUR)", "Merchant"])
    await expect(f(l)).toHaveValue("");
  await expect(f("Category")).toHaveText("Select a category");
  await expect(f("Notes")).toHaveCount(0);
  await h.shot(page, project, "expense-confirmed");

  const recentCpBtn = page.getByRole("button", { name: cp, exact: true });
  await expect(recentCpBtn).toBeVisible();
  for (const loc of [
    f("Amount (EUR)"),
    expBtn,
    typeGroup.getByRole("button", {
      name: "Investment contribution",
      exact: true,
    }),
    f("Transaction date"),
    f("Merchant"),
    recentCpBtn,
    f("Category"),
    page.getByRole("button", { name: "Save transaction" }),
  ]) {
    await h.expectFits(loc);
  }
  await h.expectNoHorizontalOverflow(page);

  await f("Merchant").fill(`Corner Bakery ${project.name}`);
  const cpOption = page.getByRole("option", { name: cp, exact: true });
  await expect(cpOption).toBeVisible();
  await h.expectFits(cpOption);
  await h.expectNoHorizontalOverflow(page);
  await f("Merchant").fill("");

  await f("Category").click();
  const sheet = page.getByRole("dialog", { name: "Select category" });
  await expect(sheet).toBeVisible();
  const closeBtn = sheet.getByRole("button", { name: "Close category picker" });
  const searchInput = sheet.getByLabel("Search categories", { exact: true });
  await expect(closeBtn).toBeFocused();
  await expect(searchInput).not.toBeFocused();
  await h.expectFits(closeBtn);
  await h.expectFits(searchInput);
  const catBtn = sheet.getByRole("button", { name: cat, exact: true });
  const alphaBtn = sheet.getByRole("button", { name: alphaCat, exact: true });
  await h.expectFits(catBtn);
  await h.expectFits(alphaBtn);
  await h.expectNoHorizontalOverflow(page);
  const sheetButtons = await sheet
    .locator("button:not([aria-label='Close category picker'])")
    .allTextContents();
  expect(sheetButtons.indexOf(cat)).toBeGreaterThanOrEqual(0);
  expect(sheetButtons.indexOf(cat)).toBeLessThan(
    sheetButtons.indexOf(alphaCat),
  );
  expect(sheetButtons.filter((t) => t === cat)).toHaveLength(1);
  await h.shot(page, project, "entry-category-sheet");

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
  await h.pickCategory(page, alphaCat);
  await h.expectFits(f("Category"));

  const orig = page.viewportSize();
  const alt =
    project.name === "webkit-iphone"
      ? { width: 844, height: 390 }
      : project.name === "webkit-ipad"
        ? { width: 507, height: 1194 }
        : { width: 640, height: 720 };
  await page.setViewportSize(alt);
  await h.expectNoHorizontalOverflow(page);
  await expect(f("Amount (EUR)")).toHaveValue("8.25");
  await expect(f("Merchant")).toHaveValue(cp);
  await expect(f("Category")).toHaveText(alphaCat);
  await h.expectFits(f("Category"));
  await h.expectFits(page.getByRole("button", { name: "Save transaction" }));
  if (orig) await page.setViewportSize(orig);

  const res2 = await h.submitTx(page);
  const payload = res2.request().postDataJSON();
  expect(typeof payload.counterparty_id).toBe("string");
  expect(payload.counterparty_name).toBeUndefined();
  await expect(page.getByText("€8.25", { exact: true })).toBeInViewport();
  await expect(
    page
      .getByRole("status")
      .filter({ hasText: `Saved €8.25 at ${cp} in ${alphaCat}.` }),
  ).toHaveCount(1);
  expect(dashOnEntry()).toBe(0);

  await page.emulateMedia({ reducedMotion: "reduce" });
  const waitDash = () =>
    page.waitForResponse(
      (r) =>
        r.url().includes("/api/v1/dashboard?today=") &&
        r.request().method() === "GET",
    );
  const [dashRes] = await Promise.all([
    waitDash(),
    page.getByRole("link", { name: "Dashboard" }).click(),
  ]);
  expect(dashRes.status()).toBe(200);
  const sec = (t) => page.locator("section", { hasText: t });
  const [mtd, ytd, ieChart, cumChart] = [
    "Month to date",
    "Year to date",
    "Monthly income vs net expenses",
    "Cumulative savings",
  ].map(sec);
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
  const checkAvgLines = async (hasAvg) => {
    for (const d of ["6 3", "2 2"])
      await expect(
        ieChart.locator(
          `.recharts-reference-line line[stroke-dasharray="${d}"]`,
        ),
      ).toHaveCount(hasAvg ? 1 : 0);
    await expect(
      cumChart.locator(".recharts-reference-line line[stroke-dasharray]"),
    ).toHaveCount(0);
  };
  await expect(ieChart).toContainText(
    "Left bar: Income · Right bar: Net expenses.",
  );
  await checkAvgLines(false);
  await expect(ieChart).toContainText("0 complete months");
  await page.clock.setFixedTime(new Date(2026, 11, 15, 12, 0, 0));
  await Promise.all([waitDash(), page.reload()]);
  await checkAvgLines(true);
  await expect(ieChart).toContainText("11 complete months");
  for (const chart of [ieChart, cumChart]) {
    await expect(chart.locator("svg.recharts-surface")).toBeVisible();
    const toggle = chart.getByRole("button", { name: "Show data table" });
    await h.expectFits(toggle);
    await toggle.focus();
    await page.keyboard.press("Enter");
    await expect(chart.getByRole("table")).toContainText("Incomplete");
  }
  expect(
    await page.evaluate(
      () =>
        document.getAnimations().filter((a) => a.playState === "running")
          .length,
    ),
  ).toBe(0);
  await page.emulateMedia({ reducedMotion: "no-preference" });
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
  await h.expectNoHorizontalOverflow(page);
  await h.shot(page, project, isPhone ? "dashboard-mobile" : "dashboard-wide");
  await page.setViewportSize({ width: 320, height: 667 });
  await expectCardLayout(true);
  await h.expectNoHorizontalOverflow(page);
  await page.setViewportSize({ width: 900, height: 900 });
  await expectCardLayout(false);
  await h.expectNoHorizontalOverflow(page);
  if (orig) await page.setViewportSize(orig);
});

test("recover from lost save response after commit without duplicating", async ({
  page,
  playwright,
  baseURL,
}, { project }) => {
  const cat = `Recovery ${project.name}`;
  const cp = `Signal Cafe ${project.name}`;
  const dashOnEntry = trackDashOnEntry(page);
  await h.startEntry(page, cat);
  await h.field(page, "Amount (EUR)").fill("19.75");
  await h.field(page, "Merchant").fill(cp);
  await h.pickCategory(page, cat);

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
  await expect(h.field(page, "Amount (EUR)")).toBeDisabled();
  await h.shot(page, project, "entry-uncertain");

  await btn("Abandon").click();
  const dlg = page.getByRole("dialog", { name: "Abandon uncertain save?" });
  await expect(dlg).toBeVisible();
  await h.shot(page, project, "entry-abandon-confirm");
  await dlg.getByRole("button", { name: "Cancel" }).click();
  await expect(dlg).toHaveCount(0);

  const editOther = (cents, notes) =>
    h.editInOtherSession(playwright, baseURL, committedId, cents, notes);
  await editOther(2400, "Edited elsewhere");

  const [retryRes] = await Promise.all([
    page.waitForResponse(h.isTxPost),
    btn("Retry").click(),
  ]);
  expect(retryRes.status()).toBe(200);
  expect(retryRes.request().headers()["idempotency-key"]).toBe(firstKey);
  expect((await retryRes.json()).id).toBe(committedId);
  expect(postCount).toBe(2);

  await expect(page.getByText("Transaction saved")).toBeInViewport();
  await expect(page.getByText("€19.75", { exact: true })).toBeInViewport();
  await expect(
    page
      .getByRole("status")
      .filter({ hasText: `Saved €19.75 at ${cp} in ${cat}.` }),
  ).toHaveCount(1);
  await expect(h.field(page, "Amount (EUR)")).toHaveValue("");
  for (const n of ["Edit original", "Delete to trash"])
    await h.expectFits(btn(n));
  await h.shot(page, project, "entry-retry-confirmed");

  const dlgBy = (n) => page.getByRole("dialog", { name: n });
  const dbtn = (d, n) => d.getByRole("button", { name: n });
  const seeStatus = (t) =>
    expect(page.getByRole("status").filter({ hasText: t })).toBeVisible();
  await btn("Edit original").click();
  const revDlg = dlgBy("Review changes before editing");
  for (const t of [/Current: €24\.00 · Submitted: €19\.75/, /Edited elsewhere/])
    await expect(revDlg.getByText(t)).toBeVisible();
  await h.expectNoHorizontalOverflow(page);
  await h.shot(page, project, "entry-correction-review");
  await dbtn(revDlg, "Continue to edit").click();

  const editDlg = dlgBy("Edit transaction");
  await editOther(2550, "After review edit");
  await h.field(editDlg, "Amount (EUR)").fill("26.50");
  await dbtn(editDlg, "Save changes").click();
  await expect(editDlg.getByText(/€25\.50/)).toBeVisible();
  await expect(h.field(editDlg, "Amount (EUR)")).toHaveValue("26.50");
  for (const n of ["Review my changes", "Apply my changes"])
    await dbtn(editDlg, n).click();
  await btn("Confirm reapply").click();
  await expect(editDlg).toHaveCount(0);
  await expect(page).toHaveURL(/\/entry$/);
  await expect(
    page.getByText("Transaction updated", { exact: true }),
  ).toBeVisible();
  await expect(page.getByText("€26.50", { exact: true })).toBeVisible();
  await seeStatus("€26.50");
  await expect(btn("Edit original")).toBeFocused();

  await btn("Delete to trash").click();
  await dbtn(
    dlgBy("Move transaction to trash?"),
    "Confirm delete to trash",
  ).click();
  await seeStatus("Transaction moved to trash.");
  await expect(btn("Edit original")).toHaveCount(0);
  expect(dashOnEntry()).toBe(0);
});

test("journey 5: bookmarked report login, periods, charts, history and correction refresh", async ({
  page,
  context,
}, { project }) => {
  test.setTimeout(60_000);
  const isPhone = project.name === "webkit-iphone";
  const yr =
    project.name === "firefox-desktop" ? "2018" : isPhone ? "2019" : "2020";
  const f = (l) => h.field(page, l);
  const btn = (n) => page.getByRole("button", { name: n });
  const sec = (t) => page.locator("section", { hasText: t });
  const tbl = (p = page) => p.getByRole("table", { name: /period totals/i });
  const onRep = (act) =>
    Promise.all([
      page.waitForResponse((r) => r.url().includes("/api/v1/reports?")),
      act(),
    ]);
  let leaks = 0,
    repOnEntry = 0;
  page.on("request", (r) => {
    const u = r.url();
    if (
      u.includes("/auth/") &&
      /period=|start_date=|end_date=|category_id=/.test(u)
    )
      leaks += 1;
    if (u.includes("/api/v1/reports") && page.url().endsWith("/entry"))
      repOnEntry += 1;
  });
  const now = new Date(Number(yr), 6, 10, 12, 0, 0);
  await page.clock.setFixedTime(now);
  const custPath = `/reports?period=custom&start_date=${yr}-03-15&end_date=${yr}-06-30`;
  const custRe = new RegExp(`${custPath.replace("?", "\\?")}$`);
  await onRep(() => page.goto(custPath));
  await expect(page).toHaveURL(custRe);
  expect(leaks).toBe(0);
  await page.getByRole("link", { name: "Entry" }).click();
  const shop = `RepShop ${yr}`;
  const expense = `RepExp ${yr}`;
  const unused = `Unused ${yr}`;
  const credit = `Credit ${yr}`;
  const expenseId = await h.createCategory(page, expense);
  await f("Amount (EUR)").fill("20.00");
  await f("Transaction date").fill(`18/03/${yr}`);
  await f("Merchant").fill(shop);
  await h.pickCategory(page, expense);
  await h.submitTx(page);
  const headers = await h.writeHeaders(page);
  const create = async (name, group) => {
    const category = await page.request.post("/api/v1/categories", {
      headers,
      data: { name, group },
    });
    expect(category.status()).toBe(201);
    return (await category.json()).id;
  };
  await create(unused, "expense");
  for (const [category_id, type, amount_cents, date] of [
    [await create(`RepInc ${yr}`, "income"), "income", 10_000, "03-17"],
    [expenseId, "refund", 500, "04-02"],
    [expenseId, "expense", 400, "05-01"],
    [expenseId, "refund", 400, "05-02"],
    [await create(credit, "expense"), "refund", 1_000, "06-11"],
  ]) {
    const tx = await page.request.post("/api/v1/transactions", {
      headers: { ...headers, "Idempotency-Key": crypto.randomUUID() },
      data: {
        type,
        amount_cents,
        currency: "EUR",
        transaction_date: `${yr}-${date}`,
        category_id,
        counterparty_name: type === "income" ? `Pay ${yr}` : "Store",
      },
    });
    expect(tx.status()).toBe(201);
  }
  expect(repOnEntry).toBe(0);
  await page.getByRole("link", { name: "Dashboard" }).click();
  await expect(sec("Year to date")).toContainText("€95.00");
  await onRep(() => page.getByRole("link", { name: "Reports" }).click());
  const flt = page.locator("#report-filters");
  if (isPhone) {
    const fb = btn("Filters");
    await expect(flt).toBeHidden();
    await expect(fb).toHaveAttribute("aria-controls", "report-filters");
    await h.expectFits(fb);
    await fb.click();
    await expect(btn("Hide filters")).toHaveAttribute("aria-expanded", "true");
  }
  await onRep(() => f("Reporting period").selectOption("last_3_months"));
  await expect(page).toHaveURL(/\/reports\?period=last_3_months$/);
  await f("Reporting period").selectOption("custom");
  await f("Start date").fill(`15/03/${yr}`);
  await f("End date").fill(`30/06/${yr}`);
  const vp = page.viewportSize();
  if (isPhone) {
    await btn("Hide filters").click();
    await expect(flt).toBeHidden();
  }
  if (vp) {
    const w = isPhone ? 900 : 390;
    await page.setViewportSize({ width: w, height: vp.height });
    if (!isPhone) await expect(flt).toBeHidden();
    await page.setViewportSize(vp);
  }
  if (isPhone) await btn("Filters").click();
  await expect(f("Start date")).toHaveValue(`15/03/${yr}`);
  await expect(f("End date")).toHaveValue(`30/06/${yr}`);
  await onRep(() => btn("Apply").click());
  await expect(page).toHaveURL(custRe);
  for (const s of ["Gross expenses", "Refunds", "€100.00", "€5.00", "-€5.00"])
    await expect(tbl()).toContainText(s);
  for (const s of ["95.00%", "5.00%", "Net expenses (% of income)"])
    await expect(page.getByText(s, { exact: true })).toBeVisible();
  const dash = '.recharts-reference-line line[stroke-dasharray="6 3"]';
  await expect(sec("Monthly savings").locator(dash)).toHaveCount(1);
  await page.goBack();
  await expect(page).toHaveURL(/\/reports\?period=last_3_months$/);
  await page.goForward();
  await expect(page).toHaveURL(custRe);
  const category = f("Inspect category");
  await onRep(() => category.selectOption({ label: `Income: RepInc ${yr}` }));
  const trend = sec("Category activity:");
  await expect(trend).toContainText("Total: €100.00");
  await onRep(() => category.selectOption({ label: `Expense: ${expense}` }));
  await expect(trend).toContainText("Total: €15.00");
  const id = await category.inputValue();
  const selected = `${custPath}&category_id=${id}`;
  await expect(page).toHaveURL(selected);
  await expect(trend.locator(dash)).toHaveCount(1);
  await page.goBack();
  await expect(trend).toContainText(`RepInc ${yr}`);
  await page.goForward();
  await expect(page).toHaveURL(selected);
  const p2 = await context.newPage();
  await p2.clock.setFixedTime(now);
  await p2.goto(page.url());
  await expect(tbl(p2)).toContainText("€5.00");
  await expect(
    p2.getByRole("heading", { name: /Category activity:/ }),
  ).toContainText(expense);
  await p2.close();
  const renamed = `Former ${yr}`;
  const { categories } = await page.request
    .get("/api/v1/references")
    .then((r) => r.json());
  const { etag } = categories.find((c) => c.id === id);
  const update = await page.request.patch(
    `/api/v1/references/categories/${id}`,
    {
      headers: { ...headers, "If-Match": etag },
      data: { name: renamed, archived: true },
    },
  );
  expect(update.status()).toBe(200);
  await page.getByRole("link", { name: "Transactions" }).click();
  const row = page.locator(isPhone ? "li.tx-card" : "tr", { hasText: shop });
  if (isPhone)
    await row.getByRole("button", { name: new RegExp(shop) }).click();
  await row.getByRole("button", { name: "Edit", exact: true }).click();
  const dlg = page.getByRole("dialog", { name: "Edit transaction" });
  await h.field(dlg, "Amount (EUR)").fill("30.00");
  await dlg.getByRole("button", { name: "Save changes" }).click();
  await expect(dlg).toHaveCount(0);
  await onRep(() => page.goBack());
  await expect(page).toHaveURL(selected);
  await expect(trend).toContainText("Total: €25.00");
  await expect(trend).toContainText(`${renamed} (Archived)`);
  await expect(category).toHaveValue(id);
  await expect(trend).toContainText("-€1.67");
  for (const s of ["€15.00", "€85.00"]) await expect(tbl()).toContainText(s);
  for (const t of [
    "income vs net expenses",
    "Monthly savings",
    "Cumulative",
    "Category activity:",
  ]) {
    const c = sec(t),
      tog = c.getByRole("button", { name: "Show data table" });
    await expect(c.locator("svg.recharts-surface")).toBeVisible();
    await h.expectFits(tog);
    await tog.focus();
    await page.keyboard.press("Enter");
    await expect(c.getByRole("table")).toContainText("Incomplete");
  }
  const month = (m) =>
    trend.getByRole("row", { name: new RegExp(`${m} ${yr}`) });
  await expect(month("Mar")).toContainText(/Incomplete.*€30\.00/);
  await expect(month("Apr")).toContainText("-€5.00");
  await expect(month("May").getByRole("cell")).toHaveText([
    "Complete",
    "€0.00",
    "€4.00",
    "1",
    "€4.00",
    "1",
  ]);
  const expenses = page.getByRole("region", {
    name: "Expense categories",
    exact: true,
  });
  const bars = expenses.getByRole("listitem");
  const rows = expenses.getByRole("rowheader");
  await expect(bars.first()).toContainText(`${renamed} (Archived)`);
  await expect(bars.last()).toContainText("-€10.00");
  const total = expenses.getByRole("columnheader", { name: "Total" });
  await total.getByRole("button").press("Enter");
  await expect(total).toHaveAttribute("aria-sort", "ascending");
  await expect(rows.first()).toHaveText(credit);
  const toggle = f("Show categories without activity");
  await expect(toggle).not.toBeChecked();
  await expect(expenses.getByText(unused)).toHaveCount(0);
  await toggle.press("Space");
  for (const items of [bars, rows]) {
    await expect(items.filter({ hasText: unused })).toHaveCount(1);
  }
  await expect(bars.first()).toContainText("€25.00");
  await expect(rows.first()).toHaveText(credit);
  await h.expectNoHorizontalOverflow(page);
  await toggle.press("Space");
  await expenses.evaluate((el) => el.scrollIntoView());
  await h.expectNoHorizontalOverflow(page);
  await h.shot(page, project, isPhone ? "reports-mobile" : "reports-wide");
  if (isPhone) await btn("Filters").click();
  await onRep(() => f("Reporting period").selectOption("last_month"));
  await toggle.press("Space");
  await expect(category).toHaveValue(id);
  await expect(expenses.getByText(`${renamed} (Archived)`)).toHaveCount(0);
});
