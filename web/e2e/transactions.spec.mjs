import * as h from "./helpers.mjs";
const { expect, test } = h;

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
    await h.field(page, "From date").fill(from);
    await h.field(page, "To date").fill(to);
    await page.getByRole("button", { name: "Apply" }).click();
  };
  const saveTx = async (amt, dt, cp, n) => {
    await h.field(page, "Amount (EUR)").fill(amt);
    await h.field(page, "Transaction date").fill(dt);
    await h.field(page, "Merchant").fill(cp);
    await h.pickCategory(page, cat);
    if (n) {
      await page.getByRole("button", { name: "Add notes" }).click();
      await h.field(page, "Notes").fill(n);
    }
    await h.submitTx(page);
  };

  await h.startEntry(page, cat);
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
  await h.shot(
    page,
    project,
    isPhone ? "transactions-mobile" : "transactions-wide",
  );

  await page.setViewportSize({ width: 320, height: 667 });
  await expect(page.getByRole("table")).toHaveCount(0);
  await expect(page.getByText(note)).toBeVisible();
  await h.expectNoHorizontalOverflow(page);

  await page.setViewportSize({ width: 768, height: 900 });
  const tbl = page.getByRole("table");
  await expect(tbl).toBeVisible();
  await expect(page.getByText(note)).toBeVisible();
  await h.expectNoHorizontalOverflow(page);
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
  await expect(h.field(page, "From date")).toHaveValue("");
  await expect(page.getByText(newCp)).toBeVisible();
  await h.expectNoHorizontalOverflow(page);

  const trashBtn = await rowAction(page, isPhone, oldCp, "Move to trash");
  await h.expectFits(trashBtn);
  await trashBtn.click();
  await expect(page.getByText("Transaction moved to trash.")).toBeVisible();
  await expect(page.getByText(oldCp)).toHaveCount(0);

  await page.getByRole("link", { name: "Trash", exact: true }).click();
  await expect(page).toHaveURL(/\/transactions\/trash$/);
  await expect(page.getByRole("heading", { name: "Trash" })).toBeVisible();
  await expect(page.getByText(oldCp)).toBeVisible();
  await expect(page.getByRole("button", { name: /edit/i })).toHaveCount(0);
  const restoreBtn = await rowAction(page, isPhone, oldCp, "Restore");
  await h.expectFits(restoreBtn);
  await h.expectNoHorizontalOverflow(page);
  await h.shot(page, project, "transactions-trash");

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

test("journey 4: create, edit with conflict, trash, restore, trash and permanent delete", async ({
  page,
  playwright,
  baseURL,
}, { project }) => {
  const cat = `EditCat ${project.name}`;
  const cp = `EditShop ${project.name}`;
  const isPhone = project.name === "webkit-iphone";
  await h.startEntry(page, cat);
  await h.field(page, "Amount (EUR)").fill("42.50");
  await h.field(page, "Transaction date").fill("15/05/2019");
  await h.field(page, "Merchant").fill(cp);
  await h.pickCategory(page, cat);
  const { id } = await (await h.submitTx(page)).json();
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
  await h.expectNoHorizontalOverflow(page);
  await h.shot(page, project, "transactions-edit");
  await h.field(dlg, "Amount (EUR)").fill("60.00");
  await h.field(dlg, "Notes").fill("Session A edit");
  await h.editInOtherSession(playwright, baseURL, id, 5100, "Session B edit");
  await dbtn("Save changes").click();
  for (const t of [/changed in another session/i, /€51\.00/, /Session B edit/])
    await expect(dlg.getByText(t)).toBeVisible();
  await expect(h.field(dlg, "Amount (EUR)")).toHaveValue("60.00");
  await expect(h.field(dlg, "Notes")).toHaveValue("Session A edit");
  await h.expectNoHorizontalOverflow(page);
  await h.shot(page, project, "transactions-edit-conflict");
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
  await h.expectFits(emptyBtn);
  await emptyBtn.click();
  const emptyDlg = page.getByRole("dialog", { name: "Empty trash?" });
  await expect(emptyDlg).toBeVisible();
  await h.expectFits(emptyDlg.getByRole("button", { name: "Empty trash" }));
  await h.expectNoHorizontalOverflow(page);
  await emptyDlg.getByRole("button", { name: "Cancel" }).click();
  await expect(emptyDlg).toHaveCount(0);
  await expect(row).toContainText("€60.00");

  const delBtn = await rowBtn("Delete permanently");
  await h.expectFits(delBtn);
  await delBtn.click();
  const delDlg = page.getByRole("dialog", {
    name: "Delete transaction permanently?",
  });
  await expect(delDlg).toBeVisible();
  await h.expectFits(
    delDlg.getByRole("button", { name: "Delete permanently" }),
  );
  await h.expectNoHorizontalOverflow(page);
  await h.shot(page, project, "transactions-delete-confirm");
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
