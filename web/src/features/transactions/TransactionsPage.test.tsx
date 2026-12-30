import { fireEvent, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, expect, it, vi } from "vitest";
import {
  actDialog,
  btnIn,
  cleanupAppTest,
  emptySuggestions,
  expectAlert,
  focusWindow,
  groceriesCat,
  jsonRes,
  pickCategory,
  renderApp,
  roleBtn,
  sampleTx1,
  set,
  unloadPrevented,
} from "../../test/harness.tsx";

afterEach(cleanupAppTest);

const sampleTx2 = {
  ...sampleTx1,
  id: "33333333-3333-4333-8333-333333333333",
  counterparty_name: "Northwind GmbH",
};

it("transactions: fixed dates, local instants, archived badge, pagination and invalid focus", async () => {
  vi.stubGlobal("fetch", (req: Request) => {
    const u = new URL(req.url);
    if (u.pathname === "/api/v1/session")
      return Promise.resolve(jsonRes({ csrf_token: "csrf-1" }));
    if (u.pathname !== "/api/v1/transactions")
      return Promise.resolve(new Response(null, { status: 404 }));
    const page = Number(u.searchParams.get("page") ?? "1");
    return Promise.resolve(
      jsonRes({
        transactions: page === 2 ? [sampleTx2] : [sampleTx1],
        page,
        page_size: 25,
        total_count: 26,
      }),
    );
  });

  const user = userEvent.setup();
  renderApp("/transactions");
  const table = await screen.findByRole("table");
  expect(within(table).getByText("31/12/1999")).toBeTruthy();
  expect(within(table).getByText("Corner Market")).toBeTruthy();
  expect(within(table).getByText("Archived")).toBeTruthy();

  await user.click(within(table).getByRole("button", { name: "Details" }));
  expect(await screen.findByText("Receipt #42")).toBeTruthy();
  expect(screen.getByText("15/01/2026 23:30")).toBeTruthy();
  expect(screen.getByText("16/01/2026 08:05")).toBeTruthy();

  await user.click(roleBtn("Next"));
  expect(
    await screen.findByRole("cell", { name: "Northwind GmbH" }),
  ).toBeTruthy();
  expect(screen.queryByRole("cell", { name: "Corner Market" })).toBeNull();
  expect(document.activeElement).toBe(screen.getByRole("status"));
  await user.click(roleBtn("Previous"));
  expect(
    await screen.findByRole("cell", { name: "Corner Market" }),
  ).toBeTruthy();
  expect(screen.queryByRole("cell", { name: "Northwind GmbH" })).toBeNull();
  expect(document.activeElement).toBe(screen.getByRole("status"));

  const fromEl = screen.getByLabelText<HTMLInputElement>("From date");
  const toEl = screen.getByLabelText<HTMLInputElement>("To date");
  set(fromEl, "31/02/2026");
  fireEvent.blur(fromEl);
  await screen.findByText(/DD\/MM\/YYYY/i);
  await user.click(roleBtn("Apply"));
  expect(document.activeElement).toBe(fromEl);
  set(fromEl, "10/01/2026");
  set(toEl, "05/01/2026");
  await user.click(roleBtn("Apply"));
  await screen.findByText(/on or after/i);
  expect(document.activeElement).toBe(toEl);
});

it("transactions: edit, archived, 412, removal, uncertain and late response", async () => {
  const user = userEvent.setup();
  let mode: "ok" | "412" | "404" | "503" | "401" = "ok";
  let get429 = false;
  let tx = { ...sampleTx1 };
  const counts = { list: 0, sug: 0, post: 0, put: 0 };
  let holdPut = false;
  let releasePut: (() => void) | null = null;
  let firstPut = "";
  const okTx = () => jsonRes(tx, 200, { ETag: tx.etag });
  vi.stubGlobal("fetch", async (req: Request) => {
    const p = new URL(req.url).pathname;
    if (p === "/api/v1/session") return jsonRes({ csrf_token: "c-1" });
    if (p === "/api/v1/categories")
      return jsonRes({ categories: [groceriesCat] });
    if (p === "/api/v1/entry-suggestions") {
      counts.sug += 1;
      return jsonRes(emptySuggestions);
    }
    if (p === "/api/v1/transactions") {
      if (req.method === "POST") {
        counts.post += 1;
        return jsonRes({ id: "x" }, 201);
      }
      counts.list += 1;
      const rows = mode === "404" ? [] : [tx];
      return jsonRes({
        transactions: rows,
        page: 1,
        page_size: 25,
        total_count: rows.length,
      });
    }
    if (req.method === "GET") {
      if (!get429) return okTx();
      get429 = false;
      return jsonRes({ code: "too_many_requests" }, 429, {
        "Retry-After": "2",
      });
    }
    counts.put += 1;
    const b = (await req.json()) as Record<string, unknown>;
    firstPut ||= `${req.headers.get("if-match")}:${String(b["type"])}:${String(b["category_id"])}`;
    const res = () =>
      mode === "ok" ? okTx() : jsonRes({ code: mode }, Number(mode));
    if (!holdPut) return res();
    holdPut = false;
    return new Promise<Response>((r) => {
      releasePut = () => r(res());
    });
  });

  let dlg!: HTMLElement;
  const openEdit = async () => {
    await user.click(await screen.findByRole("button", { name: "Edit" }));
    dlg = await screen.findByRole("dialog", { name: "Edit transaction" });
  };
  const q = (l: string) => within(dlg).getByLabelText<HTMLInputElement>(l);
  const dlgBtn = (name: string) =>
    within(dlg).getByRole<HTMLButtonElement>("button", { name });
  const findBtn = (name: string) =>
    within(dlg).findByRole<HTMLButtonElement>("button", { name });
  const saveAs = async (m: typeof mode) => {
    mode = m;
    await user.click(dlgBtn("Save changes"));
  };
  const closed = () =>
    waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
  const abandonRe =
    /your edit may already have been saved.*check transaction history/i;

  const { qc, router } = renderApp(["/", "/transactions"]);
  await openEdit();
  expect(q("Category").textContent).toMatch(/Old Groceries.*Archived/);
  await user.selectOptions(q("Transaction type"), "income");
  expect(q("Category").textContent).toBe("Select a category");
  await user.selectOptions(q("Transaction type"), "refund");
  await pickCategory(user, "Old Groceries Archived");
  qc.setQueryData(["dashboard", "2026-01-15"], { ok: 1 });
  const { list: bList, sug: bSug } = counts;
  await saveAs("ok");
  await closed();
  expect(document.activeElement).toBe(roleBtn("Edit"));
  expect(firstPut).toBe(`"2":refund:${tx.category_id}`);
  await waitFor(() =>
    expect([
      counts.list > bList,
      counts.sug > bSug,
      qc.getQueryState(["dashboard", "2026-01-15"])?.isInvalidated,
    ]).toEqual([true, true, true]),
  );

  await openEdit();
  set(q("Amount (EUR)"), "99.00");
  set(q("Notes"), "None");
  tx = {
    ...tx,
    amount_cents: 8000,
    counterparty_id: "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb",
    notes: "",
    etag: '"4"',
  };
  await saveAs("412");
  await within(dlg).findByText(/changed in another session/i);
  expect(q("Amount (EUR)").value).toBe("99.00");
  expect(dlg.textContent).toMatch(
    /€80\.00.*Counterparty Changed.*Corner Market.*different counterparty.*Notes Changed.*Empty.*"None"/s,
  );
  await user.click(dlgBtn("Review my changes"));
  await user.click(dlgBtn("Apply my changes"));
  await actDialog(user, /apply your changes/i, "Cancel");
  expect(counts.put).toBe(2);
  await user.click(dlgBtn("Use saved version"));
  expect([q("Amount (EUR)").value, q("Notes").value]).toEqual(["80.00", ""]);

  const amt = q("Amount (EUR)");
  set(amt, "50.00");
  const before503 = counts.list;
  await saveAs("503");
  const refBtn = await findBtn("Refresh transaction");
  await waitFor(() => expect(counts.list).toBeGreaterThan(before503));
  expect(amt.disabled).toBe(true);
  await router.navigate(-1);
  await actDialog(user, /abandon/i, "Cancel", abandonRe);
  vi.useFakeTimers({ shouldAdvanceTime: true });
  get429 = true;
  await user.click(refBtn);
  await within(dlg).findByText(/wait 2s/i);
  expect(refBtn.disabled).toBe(true);
  await vi.advanceTimersByTimeAsync(2_000);
  await waitFor(() => expect(refBtn.disabled).toBe(false));
  expect(within(dlg).queryByText(/wait 2s/i)).toBeNull();
  vi.useRealTimers();
  await user.click(refBtn);
  await waitFor(() => expect(amt.disabled).toBe(false));
  await saveAs("503");
  tx = { ...tx, amount_cents: 5000, etag: '"6"' };
  await user.click(await findBtn("Refresh transaction"));
  await closed();

  await openEdit();
  await user.type(q("Merchant"), "{Backspace}t");
  expect(unloadPrevented()).toBe(true);
  set(q("Amount (EUR)"), "66.00");
  holdPut = true;
  await saveAs("ok");
  await waitFor(() => expect(releasePut).not.toBeNull());
  await user.click(dlgBtn("Cancel"));
  await actDialog(user, /abandon/i, "Abandon", abandonRe);
  await closed();
  await openEdit();
  set(q("Amount (EUR)"), "123.00");
  const beforeLate = counts.list;
  releasePut!();
  await waitFor(() => expect(counts.list).toBeGreaterThan(beforeLate));
  expect(q("Amount (EUR)").value).toBe("123.00");

  await saveAs("401");
  await user.click(await findBtn("Sign in on this page"));
  await actDialog(user, /sign in/i, "Cancel", /leave this page/i);
  focusWindow();
  await waitFor(() => expect(dlgBtn("Save changes").disabled).toBe(false));
  await saveAs("404");
  await within(dlg).findByText(/removed/i);
  expect(
    within(dlg).queryByRole("button", { name: "Save changes" }),
  ).toBeNull();
  expect([counts.post, unloadPrevented()]).toEqual([0, true]);
  await user.click(dlgBtn("Close"));
  await actDialog(user, /discard unsaved changes/i, "Keep editing");
  expect(q("Amount (EUR)").value).toBe("123.00");
  await user.click(dlgBtn("Close"));
  await actDialog(user, /discard unsaved changes/i, "Discard");
  await closed();
  expect(document.activeElement).toBe(screen.getByRole("status"));
});

it("trash: uncertain gate, cooldown across routes, truthful refresh, page clamp and delayed Entry race", async () => {
  vi.useFakeTimers({ shouldAdvanceTime: true });
  let total = 26;
  let failActiveGets = 0;
  let failTrashGets = 0;
  const pageGets: number[] = [];
  const posts: Array<string | null> = [];
  let nextPost: "429" | "412" | "503" | "delay" = "429";
  let finishTrash: (() => void) | undefined;
  let finishStaleSug: (() => void) | undefined;
  let sugCalls = 0;
  const staleSug = {
    recent_counterparty_ids: [sampleTx1.counterparty_id],
    counterparties: [{ id: sampleTx1.counterparty_id, name: "Corner Market" }],
    recent_category_ids: { income: [], expense: [], investment: [] },
  };

  vi.stubGlobal("fetch", (req: Request) => {
    const u = new URL(req.url);
    if (u.pathname === "/api/v1/session")
      return Promise.resolve(jsonRes({ csrf_token: "csrf-1" }));
    if (u.pathname === "/api/v1/categories")
      return Promise.resolve(jsonRes({ categories: [groceriesCat] }));
    if (u.pathname === "/api/v1/entry-suggestions") {
      sugCalls += 1;
      if (sugCalls === 1)
        return new Promise<Response>((r) => {
          finishStaleSug = () => r(jsonRes(staleSug));
        });
      return Promise.resolve(jsonRes(emptySuggestions));
    }
    if (u.pathname === "/api/v1/transactions") {
      const page = Number(u.searchParams.get("page") ?? "1");
      pageGets.push(page);
      if (failActiveGets > 0) {
        failActiveGets -= 1;
        return Promise.resolve(jsonRes({ code: "service_unavailable" }, 503));
      }
      const list = page === 2 ? (total > 25 ? [sampleTx2] : []) : [sampleTx1];
      return Promise.resolve(
        jsonRes({
          transactions: list,
          page,
          page_size: 25,
          total_count: total,
        }),
      );
    }
    if (u.pathname === "/api/v1/transactions/trash") {
      if (failTrashGets > 0) {
        failTrashGets -= 1;
        return Promise.resolve(jsonRes({ code: "service_unavailable" }, 503));
      }
      return Promise.resolve(
        jsonRes({
          transactions: [{ ...sampleTx1, deleted_at: "2026-01-16T10:00:00Z" }],
          page: 1,
          page_size: 25,
          total_count: 1,
        }),
      );
    }
    posts.push(req.headers.get("if-match"));
    if (nextPost === "429") {
      nextPost = "412";
      return Promise.resolve(
        jsonRes({ code: "too_many_requests" }, 429, { "Retry-After": "2" }),
      );
    }
    if (nextPost === "412") {
      nextPost = "503";
      total = 25;
      failActiveGets = 1;
      return Promise.resolve(jsonRes({ code: "precondition_failed" }, 412));
    }
    if (nextPost === "503") {
      nextPost = "delay";
      failActiveGets = 2;
      failTrashGets = 1;
      return Promise.resolve(jsonRes({ code: "service_unavailable" }, 503));
    }
    return new Promise<Response>((r) => {
      finishTrash = () =>
        r(new Response(null, { status: 204, headers: { ETag: '"3"' } }));
    });
  });

  const user = userEvent.setup();
  const { qc } = renderApp("/transactions");
  await screen.findByText("Corner Market");
  await user.click(roleBtn("Next"));
  await screen.findByText("Northwind GmbH");

  await user.click(roleBtn("Move to trash"));
  await screen.findByText(/wait 2s/i);
  expect(roleBtn("Move to trash").disabled).toBe(true);
  await user.click(screen.getByRole("link", { name: "Trash" }));
  await screen.findByRole("heading", { name: "Trash" });
  expect(screen.queryByRole("button", { name: "Edit" })).toBeNull();
  expect(roleBtn("Restore").disabled).toBe(true);
  await user.click(screen.getByRole("link", { name: "Active" }));
  await user.click(roleBtn("Next"));
  await screen.findByText("Northwind GmbH");
  await vi.advanceTimersByTimeAsync(2_000);
  await waitFor(() => expect(roleBtn("Move to trash").disabled).toBe(false));

  const getsBefore412 = pageGets.length;
  await user.click(roleBtn("Move to trash"));
  await screen.findByText(/could not refresh the list/i);
  expect(screen.queryByText(/has been refreshed/i)).toBeNull();
  expect(roleBtn("Move to trash").disabled).toBe(true);
  expect(pageGets.slice(getsBefore412)).toEqual([2]);

  await user.click(roleBtn("Retry"));
  expect(await screen.findByText("Corner Market")).toBeTruthy();
  expect(roleBtn("Move to trash").disabled).toBe(false);

  await user.click(roleBtn("Move to trash"));
  await screen.findByRole("button", { name: "Refresh list" });
  expect(roleBtn("Move to trash").disabled).toBe(true);
  await user.click(screen.getByRole("link", { name: "Trash" }));
  await screen.findByRole("button", { name: "Refresh list" });
  await user.click(screen.getByRole("link", { name: "Active" }));
  await screen.findByRole("button", { name: "Refresh list" });
  expect(roleBtn("Move to trash").disabled).toBe(true);

  await user.click(roleBtn("Refresh list"));
  await screen.findByText(/review the refreshed list/i);
  await waitFor(() => expect(roleBtn("Move to trash").disabled).toBe(false));

  await user.click(roleBtn("Move to trash"));
  await waitFor(() => expect(finishTrash).toBeDefined());
  await user.click(screen.getByRole("link", { name: "Entry" }));
  await screen.findByRole("heading", { name: "New transaction" });
  await waitFor(() => expect(finishStaleSug).toBeDefined());

  finishTrash!();
  await waitFor(() => expect(sugCalls).toBe(2));
  finishStaleSug!();
  await waitFor(() =>
    expect(qc.getQueryData(["entry-suggestions"])).toEqual(emptySuggestions),
  );
  expect(screen.queryByRole("button", { name: "Corner Market" })).toBeNull();
  expect(posts).toEqual(['"2"', '"2"', '"2"', '"2"']);
});

it("trash permanent delete and empty trash: reviewed If-Match, active 409, pending lock, bulk warning and references invalidation", async () => {
  const longCp = `LongCounterparty ${"w".repeat(180)}`;
  const trashed1 = {
    ...sampleTx1,
    counterparty_name: longCp,
    etag: '"4"',
    deleted_at: "2026-01-16T10:00:00Z",
  };
  const trashed2 = {
    ...sampleTx2,
    etag: '"5"',
    deleted_at: "2026-01-15T09:00:00Z",
  };
  let items = [trashed1, trashed2];
  let firstActive = true;
  const calls: string[] = [];
  let releaseEmpty: (() => void) | undefined;

  vi.stubGlobal("fetch", (req: Request) => {
    const u = new URL(req.url);
    if (u.pathname === "/api/v1/session")
      return Promise.resolve(jsonRes({ csrf_token: "csrf-1" }));
    if (u.pathname === "/api/v1/transactions/trash" && req.method === "GET")
      return Promise.resolve(
        jsonRes({
          transactions: items,
          page: 1,
          page_size: 25,
          total_count: items.length,
        }),
      );
    if (
      u.pathname === `/api/v1/transactions/${trashed1.id}` &&
      req.method === "DELETE"
    ) {
      calls.push(`${req.method} ${u.pathname} ${req.headers.get("if-match")}`);
      if (firstActive) {
        firstActive = false;
        return Promise.resolve(
          jsonRes({ code: "transaction_not_trashed" }, 409),
        );
      }
      items = [trashed2];
      return Promise.resolve(new Response(null, { status: 204 }));
    }
    if (
      u.pathname === "/api/v1/transactions/trash" &&
      req.method === "DELETE"
    ) {
      calls.push(`${req.method} ${u.pathname} ${req.headers.get("if-match")}`);
      return new Promise<Response>((r) => {
        releaseEmpty = () => {
          items = [];
          r(new Response(null, { status: 204 }));
        };
      });
    }
    return Promise.resolve(jsonRes({ code: "not_found" }, 404));
  });

  const user = userEvent.setup();
  const { qc } = renderApp("/transactions/trash");
  qc.setQueryData(["references"], { categories: [], counterparties: [] });
  await screen.findByText(longCp);

  const firstDel = () =>
    screen.getAllByRole<HTMLButtonElement>("button", {
      name: "Delete permanently",
    })[0];
  const confirmDel = async () => {
    await user.click(firstDel());
    const d = await screen.findByRole("dialog", {
      name: "Delete transaction permanently?",
    });
    expect(d.textContent).toContain(longCp);
    await user.click(btnIn(d, "Delete permanently"));
  };

  await confirmDel();
  await expectAlert(/active and cannot be permanently deleted/i);
  await waitFor(() => expect(firstDel().disabled).toBe(false));

  await confirmDel();
  await screen.findByText("Transaction permanently deleted.");
  await waitFor(() => expect(screen.queryByText(longCp)).toBeNull());
  expect(qc.getQueryState(["references"])?.isInvalidated).toBe(true);

  await user.click(roleBtn("Empty trash"));
  const emptyDlg = await screen.findByRole("dialog", { name: "Empty trash?" });
  expect(emptyDlg.textContent).toMatch(/across all pages/i);
  expect(emptyDlg.textContent).toMatch(/newly trashed/i);
  await user.click(btnIn(emptyDlg, "Empty trash"));
  await waitFor(() => expect(releaseEmpty).toBeDefined());
  expect(btnIn(emptyDlg, "Cancel").disabled).toBe(true);
  await user.keyboard("{Escape}");
  expect(screen.getByRole("dialog", { name: "Empty trash?" })).toBeTruthy();

  releaseEmpty!();
  await screen.findByText("Trash emptied.");
  await screen.findByText("Trash is empty.");
  expect(screen.queryByRole("button", { name: "Empty trash" })).toBeNull();
  expect(calls).toEqual([
    `DELETE /api/v1/transactions/${trashed1.id} "4"`,
    `DELETE /api/v1/transactions/${trashed1.id} "4"`,
    "DELETE /api/v1/transactions/trash null",
  ]);
});
