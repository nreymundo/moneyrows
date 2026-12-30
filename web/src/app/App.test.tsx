import { fireEvent, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, expect, it, vi } from "vitest";
import { validateNotes } from "../features/entry/EntryForm.tsx";
import { localToday } from "../shared/formatting/format.ts";
import { parseRetryAfter } from "../shared/interactions.tsx";
import { parseAmount, parseDate } from "../shared/validation.ts";
import {
  actDialog,
  btnIn,
  cleanupAppTest,
  emptyDash,
  emptySuggestions,
  expectAlert,
  fillEntry,
  focusWindow,
  groceriesCat,
  jsonRes,
  noDlg,
  openCategorySheet,
  pickCategory,
  type PostRec,
  renderApp,
  roleBtn,
  sampleTx1,
  set,
  stubEntryApi,
  unloadPrevented,
  type User,
  waitCategorySheetClosed,
} from "../test/harness.tsx";

afterEach(cleanupAppTest);

const sheetNames = (dialog: HTMLElement) =>
  within(dialog)
    .getAllByRole("button")
    .filter((b) => b.getAttribute("aria-label") !== "Close category picker")
    .map((b) => b.textContent?.replace(/^✓ /, "") ?? "");

const closeCategorySheet = async (
  user: ReturnType<typeof userEvent.setup>,
  dialog: HTMLElement,
) => {
  await user.click(
    within(dialog).getByRole("button", { name: "Close category picker" }),
  );
  await waitCategorySheetClosed();
};

const clickLogout = async (u: User) => {
  await u.click(roleBtn("More"));
  await u.click(await screen.findByText("Log out"));
};

async function listSheetCategories(user: ReturnType<typeof userEvent.setup>) {
  const dialog = await openCategorySheet(user);
  const names = sheetNames(dialog);
  await closeCategorySheet(user, dialog);
  return names;
}

it("journey: open, navigate, focus, logout", async () => {
  const fetchMock = vi.fn<(request: Request) => Promise<Response>>();
  for (const t of ["csrf-1", "csrf-2", "csrf-1", "csrf-3"])
    fetchMock.mockResolvedValueOnce(Response.json({ csrf_token: t }));
  let failLogout!: (e: Error) => void;
  fetchMock
    .mockResolvedValueOnce(Response.json({ code: "csrf" }, { status: 403 }))
    .mockResolvedValueOnce(Response.json({ csrf_token: "csrf-4" }))
    .mockResolvedValueOnce(new Response(null, { status: 401 }))
    .mockResolvedValueOnce(jsonRes({ csrf_token: "csrf-4" }))
    .mockReturnValueOnce(new Promise((_, r) => (failLogout = r)))
    .mockResolvedValueOnce(new Response(null, { status: 401 }));
  vi.stubGlobal("fetch", (req: Request) => {
    const p = new URL(req.url).pathname;
    if (p === "/api/v1/categories")
      return Promise.resolve(Response.json({ categories: [] }));
    if (p === "/api/v1/entry-suggestions")
      return Promise.resolve(Response.json(emptySuggestions));
    if (p === "/api/v1/dashboard")
      return Promise.resolve(Response.json(emptyDash()));
    return fetchMock(req);
  });

  const user = userEvent.setup();

  const { qc } = renderApp("/entry");
  await screen.findByRole("heading", { name: "New transaction" });
  qc.setQueryData(["transactions"], [{ id: 1 }]);

  await userEvent.click(screen.getByRole("link", { name: "Dashboard" }));
  await screen.findByRole("heading", { name: "Dashboard" });

  await userEvent.click(screen.getByRole("link", { name: "Entry" }));
  await waitFor(() => expect(document.activeElement?.tagName).toBe("H1"));
  focusWindow();
  await waitFor(() => expect(fetchMock).toHaveBeenCalledTimes(4));

  const amt = screen.getByLabelText<HTMLInputElement>("Amount (EUR)");
  set(amt, "5");
  await clickLogout(user);
  await actDialog(user, /discard/i, "Discard");
  await expectAlert(/sign-out failed/i);
  expect(amt.value).toBe("5");
  focusWindow();
  await screen.findByRole("link", { name: "Sign in in a new tab" });
  expect(amt.value).toBe("5");
  expect(screen.queryByRole("heading", { name: "Signed out" })).toBeNull();
  focusWindow();
  await waitFor(() => expect(amt.disabled).toBe(false));
  set(amt, "");
  await clickLogout(user);
  await waitFor(() => expect(fetchMock).toHaveBeenCalledTimes(9));
  await user.type(amt, "9");
  expect(amt.value).toBe("");
  failLogout(new Error("connection lost"));
  await screen.findByRole("heading", { name: "Signed out" });

  const headers = fetchMock.mock.calls.map(([r]) =>
    r.headers.get(
      r.method === "POST" ? "x-csrf-token" : "x-moneyrows-activity",
    ),
  );
  const head = ["1", "1", "1", null, "csrf-3", null];
  expect(headers).toEqual([...head, null, null, "csrf-4", null]);
  expect(qc.getQueryData(["transactions"])).toBeUndefined();
});

it("entry: five-type compatibility, draft preservation and gated category creation", async () => {
  const user = userEvent.setup();
  const c = (id: string, name: string, group: string) => ({ id, name, group });
  const categories = [
    groceriesCat,
    c("22222222-2222-4222-8222-222222222222", "Salary", "income"),
    c("33333333-3333-4333-8333-333333333333", "Index Fund", "investment"),
  ];
  const posts: Array<{ csrf: string | null; body: unknown }> = [];
  let sessionCall = 0;
  let resume: (() => void) | undefined;
  const hold = () =>
    new Promise<void>((r) => {
      resume = r;
    });
  const release = async (before?: () => void | Promise<void>) => {
    await waitFor(() => expect(resume).toBeDefined());
    const done = resume!;
    resume = undefined;
    if (before) await before();
    done();
  };
  let initialHeld = false;
  let uncertainGets = 0;
  const assignSpy = vi.fn();
  vi.stubGlobal("location", { ...window.location, assign: assignSpy });

  vi.stubGlobal(
    "fetch",
    vi.fn<(req: Request) => Promise<Response>>(async (req) => {
      const p = new URL(req.url).pathname;
      if (p === "/api/v1/session") {
        sessionCall += 1;
        if (sessionCall === 2) return new Response(null, { status: 500 });
        if (sessionCall === 4) return new Response(null, { status: 401 });
        return jsonRes({ csrf_token: `csrf-${sessionCall}` });
      }
      if (p === "/api/v1/entry-suggestions") return jsonRes(emptySuggestions);
      if (p === "/api/v1/categories" && req.method === "GET") {
        if (!initialHeld) {
          initialHeld = true;
          await hold();
        } else if (posts.length === 5 && uncertainGets++ < 2) {
          if (uncertainGets === 1) await hold();
          return new Response(null, {
            status: uncertainGets === 1 ? 500 : 401,
          });
        }
        return jsonRes({ categories: [...categories] });
      }
      const body = (await req.json()) as { name: string; group: string };
      posts.push({ csrf: req.headers.get("x-csrf-token"), body });
      if (posts.length <= 2) {
        if (posts.length === 2) await hold();
        return jsonRes(
          {
            code: "category_exists",
            errors: [{ field: "name", code: "category_exists" }],
          },
          409,
        );
      }
      if (posts.length === 3) return jsonRes({ code: "forbidden" }, 403);
      if (posts.length === 4) return jsonRes({ code: "unauthorized" }, 401);
      if (posts.length === 5) return Promise.reject(new Error("network lost"));
      await hold();
      const created = c(
        "44444444-4444-4444-8444-444444444444",
        "Coffee",
        body.group,
      );
      categories.push(created);
      return jsonRes(created, 201);
    }),
  );

  const { qc } = renderApp("/entry");
  const typeEl =
    await screen.findByLabelText<HTMLSelectElement>("Transaction type");
  const catEl = screen.getByLabelText<HTMLButtonElement>("Category");
  const nameEl = screen.getByLabelText<HTMLInputElement>("Category name");
  const groupEl = screen.getByLabelText<HTMLSelectElement>("Category group");
  const createBtn = screen.getByRole<HTMLButtonElement>("button", {
    name: "Create category",
  });
  const findBtn = (name: string) => screen.findByRole("button", { name });
  const waitEnabled = () =>
    waitFor(() => expect(createBtn.disabled).toBe(false));
  const setName = async (text: string) => {
    await user.clear(nameEl);
    await user.type(nameEl, text);
  };
  const expectExpired = async () => {
    const link = await screen.findByRole("link", {
      name: "Sign in in a new tab",
    });
    expect(link.getAttribute("href")).toBe("/auth/login?return_to=/entry");
    expect([
      assignSpy.mock.calls.length,
      qc.getQueryData(["categories"]),
      catEl.textContent,
      createBtn.disabled,
    ]).toEqual([0, undefined, "Select a category", true]);
  };

  await release(() => expect(createBtn.disabled).toBe(true));
  expect(typeEl.value).toBe("expense");
  await waitEnabled();
  expect(catEl.textContent).toBe("Select a category");
  expect(await listSheetCategories(user)).toEqual(["Groceries"]);

  await pickCategory(user, "Groceries");
  expect(catEl.textContent).toBe("Groceries");
  await user.selectOptions(typeEl, "refund");
  expect(catEl.textContent).toBe("Groceries");
  expect(screen.getByLabelText("Refunded by")).toBeTruthy();

  focusWindow();
  const retryBtn = await findBtn("Retry session check");
  expect([typeEl.value, createBtn.disabled]).toEqual(["refund", true]);
  await user.click(retryBtn);
  await waitEnabled();
  expect([typeEl.value, catEl.textContent]).toEqual(["refund", "Groceries"]);

  focusWindow();
  await expectExpired();
  focusWindow();
  await waitEnabled();
  await waitFor(() =>
    expect([typeEl.value, catEl.textContent]).toEqual(["refund", "Groceries"]),
  );

  await user.selectOptions(typeEl, "income");
  expect(catEl.textContent).toBe("Select a category");
  expect(await listSheetCategories(user)).toEqual(["Salary"]);
  expect(screen.getByLabelText("Source")).toBeTruthy();
  await user.selectOptions(typeEl, "investment_contribution");
  expect(await listSheetCategories(user)).toEqual(["Index Fund"]);
  expect(screen.getByLabelText("Investment provider")).toBeTruthy();
  await pickCategory(user, "Index Fund");
  await user.selectOptions(typeEl, "investment_withdrawal");
  expect(catEl.textContent).toBe("Index Fund");
  await user.selectOptions(typeEl, "expense");
  expect(catEl.textContent).toBe("Select a category");

  await setName(" \u0085 ");
  await user.click(createBtn);
  await screen.findByText("Enter a category name.");
  expect([nameEl.value, document.activeElement, posts.length]).toEqual([
    " \u0085 ",
    nameEl,
    0,
  ]);

  await setName("Old Coffee");
  await user.click(createBtn);
  await screen.findByText(
    "A category with this name already exists in this group.",
  );
  expect([nameEl.value, document.activeElement]).toEqual([
    "Old Coffee",
    nameEl,
  ]);

  await user.selectOptions(groupEl, "income");
  expect(screen.queryByText(/already exists/i)).toBeNull();

  await user.click(createBtn);
  await release(async () => {
    await user.selectOptions(groupEl, "expense");
    groupEl.focus();
  });
  await expectAlert(/previous category could not be created/i);
  expect(screen.queryByText(/already exists/i)).toBeNull();
  expect(document.activeElement).toBe(groupEl);

  await setName("Coffee");
  await user.click(createBtn);
  await expectAlert(/denied/i);
  expect(nameEl.value).toBe("Coffee");

  await user.click(createBtn);
  await expectExpired();
  await user.click(await findBtn("Check session"));
  await waitEnabled();
  expect(posts).toHaveLength(4);

  await user.click(createBtn);
  await release(() => expect(createBtn.disabled).toBe(true));
  const refreshBtn = await findBtn("Refresh categories");
  expect(createBtn.disabled).toBe(true);
  await user.click(refreshBtn);
  await expectExpired();
  focusWindow();
  await waitEnabled();
  await expectAlert(/check the updated list/i);
  expect(nameEl.value).toBe("Coffee");

  await user.click(createBtn);
  await release(() => user.selectOptions(groupEl, "income"));
  await screen.findByText("Category created.");
  expect([nameEl.value, groupEl.value]).toEqual(["Coffee", "income"]);
  expect(posts[5]).toEqual({
    csrf: "csrf-8",
    body: { name: "Coffee", group: "expense" },
  });
  await waitFor(() => expect(qc.getQueryData(["categories"])).toHaveLength(4));
  expect(catEl.textContent).toBe("Select a category");
  expect(await listSheetCategories(user)).toContain("Coffee");
  await pickCategory(user, "Coffee");
  expect(catEl.textContent).toBe("Coffee");
});

it.each([
  ["https://evil.example", "/auth/login?return_to=/"],
  ["/entry", "/auth/login?return_to=/entry"],
  ["/transactions", "/auth/login?return_to=/transactions"],
  ["/transactions/trash", "/auth/login?return_to=/transactions/trash"],
])("sanitizes retry link for %s", (returnTo, expected) => {
  renderApp(`/sign-in-failed?return_to=${encodeURIComponent(returnTo)}`);
  const link = screen.getByRole("link", { name: "Retry" });
  expect(link.getAttribute("href")).toBe(expected);
});

it("entry: exact parsing, bounds, validation focus, locking, delayed confirmation and keys", async () => {
  const okAmt = ["0.01", "0,01", "12,5", "9999999.99"].map(parseAmount);
  const badAmt = "0|-1|1,234.56|10000000|12.|1e2|".split("|");
  const okDt = "01/01/1900 29/02/2000 31/12/2100".split(" ").map(parseDate);
  const badDt = "31/12/1899 01/01/2101 29/02/2026 2026-01-15 ".split(" ");
  expect(okAmt).toEqual([1, 1, 1250, 999_999_999]);
  expect(badAmt.every((b) => typeof parseAmount(b) === "string")).toBe(true);
  expect(okDt).toEqual(["1900-01-01", "2000-02-29", "2100-12-31"]);
  expect(badDt.every((b) => parseDate(b) === null)).toBe(true);
  expect(validateNotes("🍕".repeat(4000))).toBeNull();

  const user = userEvent.setup();
  const invId = "33333333-3333-4333-8333-333333333333";
  const posts: Array<{ key: string | null; body: unknown }> = [];
  let resume: (() => void) | undefined;
  let failNext = false;
  const lbl = <T extends HTMLElement>(l: string) => screen.getByLabelText<T>(l);
  const cats = [
    groceriesCat,
    { id: invId, name: "Investments", group: "investment" },
  ];
  const err422 = {
    code: "validation_failed",
    errors: [{ field: "category_id", code: "invalid_category" }],
  };
  vi.stubGlobal("fetch", async (req: Request) => {
    const p = new URL(req.url).pathname;
    if (p === "/api/v1/session") return jsonRes({ csrf_token: "csrf-1" });
    if (p === "/api/v1/categories") return jsonRes({ categories: cats });
    if (p === "/api/v1/entry-suggestions") return jsonRes(emptySuggestions);
    const n = posts.push({
      key: req.headers.get("idempotency-key"),
      body: await req.json(),
    });
    if (n <= 2) await new Promise<void>((r) => (resume = r));
    if (n === 1) return jsonRes(err422, 422);
    return failNext
      ? jsonRes({ code: "service_unavailable" }, 503)
      : jsonRes({ id: `${n}2222222-2222-4222-8222-222222222222` }, 201);
  });

  renderApp("/entry");
  const amt = await screen.findByLabelText<HTMLInputElement>("Amount (EUR)");
  const typeEl = lbl<HTMLSelectElement>("Transaction type");
  const dateEl = lbl<HTMLInputElement>("Transaction date");
  const cp = lbl<HTMLInputElement>("Merchant");
  const cat = lbl<HTMLButtonElement>("Category");
  const save = roleBtn("Save transaction");
  expect(dateEl.value).toBe(localToday());
  expect(amt.inputMode).toBe("decimal");
  await waitFor(() => expect(save.disabled).toBe(false));

  await user.type(amt, "12.345");
  await user.tab();
  await screen.findByText(/two decimal places/i);
  await user.click(save);
  expect([document.activeElement, posts.length]).toEqual([amt, 0]);

  fireEvent.blur(cp);
  await screen.findByText("Enter a merchant name.");
  await user.selectOptions(typeEl, "income");
  expect(screen.queryByText(/merchant name/i)).toBeNull();
  await user.selectOptions(typeEl, "expense");

  set(amt, "1234,56");
  set(cp, "  Cafe\u0301   Shop  ");
  await pickCategory(user, "Groceries");
  await user.click(roleBtn("Add notes"));
  set(lbl("Notes"), "🍕".repeat(4001));
  await user.click(roleBtn("Hide notes"));
  await user.click(save);
  const notes = await screen.findByLabelText<HTMLTextAreaElement>("Notes");
  await waitFor(() => expect(document.activeElement).toBe(notes));

  set(notes, "");
  await user.click(save);
  await waitFor(() => expect(resume).toBeDefined());
  expect([amt.disabled, typeEl.disabled, save.disabled]).toEqual([
    true,
    true,
    true,
  ]);
  resume!();
  resume = undefined;
  await screen.findByText(/category is unavailable/i);
  await waitFor(() => expect(document.activeElement).toBe(cat));
  expect(amt.disabled).toBe(false);
  expect([amt.value, cp.value]).toEqual(["1234,56", "  Cafe\u0301   Shop  "]);

  await user.click(save);
  await waitFor(() => expect(resume).toBeDefined());
  expect(screen.queryByText(/€1,234\.56/)).toBeNull();
  await user.click(screen.getByRole("link", { name: "Dashboard" }));
  const pendingDlg = await screen.findByRole("dialog", { name: /abandon/i });
  expect(pendingDlg.textContent).toMatch(/check history/i);
  resume!();
  await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
  const status = await screen.findByRole("status");
  expect(status.textContent).toBe("Saved €1,234.56 at Café Shop in Groceries.");
  set(amt, "1");
  expect(screen.queryByRole("dialog")).toBeNull();
  set(amt, "");
  expect(posts[1].body).toEqual({
    type: "expense",
    amount_cents: 123456,
    currency: "EUR",
    transaction_date: parseDate(localToday()),
    category_id: groceriesCat.id,
    counterparty_name: "  Cafe\u0301   Shop  ",
  });
  expect(posts[1].key).toMatch(
    /^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$/,
  );

  await user.selectOptions(typeEl, "investment_withdrawal");
  expect(lbl("Investment provider")).toBe(cp);
  set(amt, "100");
  set(dateEl, "15/06/2027");
  set(cp, "Broker");
  await pickCategory(user, "Investments");
  await user.click(save);
  expect((await screen.findByRole("status")).textContent).toBe(
    "Saved €100.00 from Broker in Investments.",
  );
  expect([typeEl.value, dateEl.value, cat.textContent]).toEqual([
    "expense",
    localToday(),
    "Select a category",
  ]);
  expect(lbl("Merchant")).toBe(cp);
  expect(posts.at(-1)?.body).toEqual({
    type: "investment_withdrawal",
    amount_cents: 10000,
    currency: "EUR",
    transaction_date: "2027-06-15",
    category_id: invId,
    counterparty_name: "Broker",
  });

  const prevCount = posts.length;
  await fillEntry(user, "1234.56", "Café Shop");
  await user.click(save);
  await waitFor(() => expect(posts).toHaveLength(prevCount + 1));
  expect(posts.at(-1)?.key).not.toBe(posts[1].key);

  failNext = true;
  await fillEntry(user, "7", "Corner Market");
  await user.click(roleBtn("Save transaction"));
  await expectAlert(/may have been saved.*reloading/i);
  expect([amt.disabled, typeEl.disabled]).toEqual([true, true]);
  expect(screen.queryByRole("button", { name: "Save transaction" })).toBeNull();
  const abandonedKey = posts.at(-1)?.key;
  await user.click(roleBtn("Abandon"));
  await actDialog(user, /abandon/i, "Confirm abandon", /check history/i);
  await waitFor(() => expect([amt.disabled, amt.value]).toEqual([false, ""]));
  failNext = false;
  await fillEntry(user, "7", "Corner Market");
  await user.click(roleBtn("Save transaction"));
  await screen.findByRole("status");
  expect(posts.at(-1)?.key).not.toBe(abandonedKey);
});

it("entry: guards dirty navigation, browser back, pending save, uncertain leave and reload", async () => {
  const user = userEvent.setup();
  let nextPost!: () => Response | Promise<Response>;
  const { state } = stubEntryApi(() => nextPost());

  const { router } = renderApp(["/", "/entry"]);
  let amt = await screen.findByLabelText<HTMLInputElement>("Amount (EUR)");
  await waitFor(() => expect(roleBtn("Save transaction").disabled).toBe(false));
  expect(unloadPrevented()).toBe(false);
  set(amt, "14.50");
  expect(unloadPrevented()).toBe(true);
  await user.click(screen.getByRole("link", { name: "Dashboard" }));
  await actDialog(user, /discard unsaved changes/i, "Keep editing");
  expect(amt.value).toBe("14.50");
  await clickLogout(user);
  await actDialog(user, /discard unsaved changes/i, "Keep editing");
  expect(state.logoutCalls).toBe(0);
  await router.navigate(-1);
  await actDialog(user, /discard unsaved changes/i, "Discard");
  await screen.findByRole("heading", { name: "Dashboard" });
  expect(unloadPrevented()).toBe(false);

  await user.click(screen.getByRole("link", { name: "Entry" }));
  amt = await screen.findByLabelText<HTMLInputElement>("Amount (EUR)");
  await waitFor(() => expect(roleBtn("Save transaction").disabled).toBe(false));
  let finishPending: (() => void) | undefined;
  const ok201 = jsonRes({ id: "93333333-3333-4333-8333-333333333333" }, 201);
  nextPost = () => new Promise((r) => (finishPending = () => r(ok201)));
  await fillEntry(user, "6.00", "Corner Deli");
  await user.click(roleBtn("Save transaction"));
  await waitFor(() => expect(finishPending).toBeDefined());
  await clickLogout(user);
  await screen.findByRole("dialog", { name: /abandon uncertain save/i });
  finishPending!();
  await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
  set(amt, "9.00");
  expect(screen.queryByRole("dialog")).toBeNull();

  nextPost = () => jsonRes({ code: "service_unavailable" }, 503);
  await fillEntry(user, "9.00", "Bakery");
  await user.click(roleBtn("Save transaction"));
  await screen.findByRole("button", { name: "Retry" });
  expect(unloadPrevented()).toBe(true);
  await user.click(screen.getByRole("link", { name: "Dashboard" }));
  await actDialog(user, /abandon uncertain save/i, "Cancel", /check history/i);
  await clickLogout(user);
  await actDialog(user, /abandon uncertain save/i, "Abandon", /check history/i);
  await screen.findByRole("heading", { name: "Signed out" });
  expect(state.logoutCalls).toBe(1);
});

it("entry: timeout, 401/403/409/429, Retry-After and session expiry recovery", async () => {
  const now = Date.parse("2026-10-21T07:27:55Z");
  const ra = (v: string | null) => parseRetryAfter(v, now);
  expect([ra("3"), ra("0"), ra("bad"), ra(null)]).toEqual([3, 0, null, null]);
  expect(ra("Wed, 21 Oct 2026 07:28:00 GMT")).toBe(5);
  expect(ra("Wed, 21 Oct 2026 07:27:50 GMT")).toBe(0);

  vi.useFakeTimers({ shouldAdvanceTime: true });
  const user = userEvent.setup();
  const assignSpy = vi.fn();
  vi.stubGlobal("location", { ...window.location, assign: assignSpy });
  let nextPost!: (req: Request, e: PostRec) => Response | Promise<Response>;
  const { state, posts } = stubEntryApi((req, e) => nextPost(req, e));
  const res403 = () => jsonRes({ code: "forbidden" }, 403);
  const res429 = (sec: string) => () =>
    jsonRes({ code: "too_many_requests" }, 429, { "Retry-After": sec });
  const save = () => roleBtn("Save transaction");
  const retry = () => roleBtn("Retry");

  renderApp("/entry");
  const amt = await screen.findByLabelText<HTMLInputElement>("Amount (EUR)");
  await waitFor(() => expect(save().disabled).toBe(false));
  await fillEntry(user, "14.50", "Night Diner");

  nextPost = res403;
  await user.click(save());
  await waitFor(() => expect(state.sessionCalls).toBe(2));
  await expectAlert(/denied/i);
  expect([amt.disabled, posts.length]).toEqual([false, 1]);

  nextPost = res429("3");
  await user.click(save());
  await expectAlert(/3s/i);
  expect([amt.disabled, save().disabled]).toEqual([false, true]);
  expect(posts[1].key).toBe(posts[0].key);
  await vi.advanceTimersByTimeAsync(3_000);
  await waitFor(() => expect(save().disabled).toBe(false));
  expect(posts).toHaveLength(2);

  nextPost = () => jsonRes({ code: "idempotency_conflict" }, 409);
  await user.click(save());
  await expectAlert(/already/i);
  set(amt, "15.00");
  await user.click(save());
  await waitFor(() => expect(posts).toHaveLength(4));
  expect(posts[3].key).toBe(posts[0].key);
  await user.click(roleBtn("Abandon"));
  await actDialog(user, /abandon/i, "Confirm abandon");
  await waitFor(() => expect(amt.value).toBe(""));

  nextPost = (req, e) =>
    new Promise<Response>((_res, rej) => {
      req.signal.addEventListener("abort", () => {
        e.aborted = true;
        rej(new DOMException("Aborted", "AbortError"));
      });
    });
  await fillEntry(user, "14.50", "Night Diner");
  await user.click(save());
  await waitFor(() => expect(posts).toHaveLength(5));
  const timedOut = posts[4];
  expect(timedOut.key).not.toBe(posts[0].key);

  await vi.advanceTimersByTimeAsync(15_000);
  await screen.findByRole("button", { name: "Retry" });
  expect([timedOut.aborted, amt.disabled]).toEqual([true, true]);

  nextPost = res403;
  await user.click(retry());
  await waitFor(() => expect(posts).toHaveLength(6));
  await expectAlert(/denied.*may have been saved.*reloading/i);
  expect([amt.disabled, retry().disabled]).toEqual([true, false]);
  expect(posts[5].key).toBe(timedOut.key);

  nextPost = res429("2");
  await user.click(retry());
  await waitFor(() => expect(posts).toHaveLength(7));
  await expectAlert(/2s.*may have been saved.*reloading/i);
  expect([amt.disabled, retry().disabled]).toEqual([true, true]);
  expect(posts[6].key).toBe(timedOut.key);
  await vi.advanceTimersByTimeAsync(2_000);
  await waitFor(() => expect(retry().disabled).toBe(false));
  expect(posts).toHaveLength(7);

  nextPost = () => jsonRes({ code: "unauthorized" }, 401);
  await user.click(retry());
  await screen.findByRole("link", { name: "Sign in in a new tab" });
  expect([amt.disabled, retry().disabled]).toEqual([true, true]);

  state.expireNext = 1;
  focusWindow();
  await waitFor(() => expect(state.expireNext).toBe(0));
  expect([retry().disabled, posts.length]).toEqual([true, 8]);

  await user.click(roleBtn("Sign in on this page"));
  await actDialog(user, /sign in on this page/i, "Cancel", /check history/i);
  expect(assignSpy).not.toHaveBeenCalled();

  focusWindow();
  await waitFor(() => expect(retry().disabled).toBe(false));
  expect(posts).toHaveLength(8);

  nextPost = () => jsonRes({ id: "92222222-2222-4222-8222-222222222222" }, 200);
  await user.click(retry());
  expect((await screen.findByRole("status")).textContent).toBe(
    "Saved €14.50 at Night Diner in Groceries.",
  );
  expect(posts[8].key).toBe(timedOut.key);
  expect(posts[8].csrf).toBe(`csrf-${state.sessionCalls}`);
  expect(posts[8].body).toEqual(timedOut.body);

  set(amt, "9.00");
  state.expireNext = 1;
  focusWindow();
  await screen.findByRole("button", { name: "Sign in on this page" });
  await user.click(roleBtn("Sign in on this page"));
  await actDialog(user, /sign in/i, "Continue to sign in", /unsaved draft/i);
  expect(assignSpy).toHaveBeenLastCalledWith("/auth/login?return_to=/entry");
  expect(unloadPrevented()).toBe(false);
});

it("entry: recent counterparties, autocomplete, category sheet and stable ID transitions", async () => {
  const user = userEvent.setup();
  const c = (id: string, name: string, group = "expense") => ({
    id,
    name,
    group,
  });
  const catAlpha = c("11111111-1111-4111-8111-111111111111", "Alpha");
  const catCafe = c("22222222-2222-4222-8222-222222222222", "Café");
  const catGroceries = c("33333333-3333-4333-8333-333333333333", "Groceries");
  const catTravel = c("44444444-4444-4444-8444-444444444444", "Travel");
  const cp1 = {
    id: "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa",
    name: "Corner Market",
  };
  const cp2 = {
    id: "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb",
    name: "Corner Bakery",
  };
  const cp3 = {
    id: "cccccccc-cccc-4ccc-8ccc-cccccccccccc",
    name: "Northwind GmbH",
  };
  const posts: Array<Record<string, unknown>> = [];
  let sugFetches = 0;
  let missingErrorsLeft = 2;

  vi.stubGlobal("fetch", async (req: Request) => {
    const p = new URL(req.url).pathname;
    if (p === "/api/v1/session") return jsonRes({ csrf_token: "csrf-1" });
    if (p === "/api/v1/categories")
      return jsonRes({
        categories: [catAlpha, catCafe, catGroceries, catTravel],
      });
    if (p === "/api/v1/entry-suggestions") {
      sugFetches += 1;
      return jsonRes({
        recent_counterparty_ids: [cp1.id, cp3.id],
        counterparties: [cp2, cp1, cp3],
        recent_category_ids: {
          income: [],
          expense: [catTravel.id, catGroceries.id],
          investment: [],
        },
      });
    }
    const body = (await req.json()) as Record<string, unknown>;
    posts.push(body);
    if (missingErrorsLeft > 0) {
      missingErrorsLeft -= 1;
      return jsonRes(
        {
          code: "validation_failed",
          errors: [{ field: "counterparty_id", code: "invalid_counterparty" }],
        },
        422,
      );
    }
    return jsonRes(
      { id: `${posts.length}2222222-2222-4222-8222-222222222222` },
      201,
    );
  });

  renderApp("/entry");
  const recentBtn = await screen.findByRole("button", {
    name: "Corner Market",
  });
  expect(screen.getByRole("button", { name: "Northwind GmbH" })).toBeTruthy();

  const amt = screen.getByLabelText<HTMLInputElement>("Amount (EUR)");
  const cpInput = screen.getByLabelText<HTMLInputElement>("Merchant");
  const catTrigger = screen.getByLabelText<HTMLButtonElement>("Category");
  const save = screen.getByRole("button", { name: "Save transaction" });

  const sheet = await openCategorySheet(user);
  const searchInput =
    within(sheet).getByLabelText<HTMLInputElement>("Search categories");
  await waitFor(() =>
    expect(sheet.contains(document.activeElement)).toBe(true),
  );
  expect(screen.queryByText("Select a category.")).toBeNull();
  expect(sheetNames(sheet)).toEqual(["Travel", "Groceries", "Alpha", "Café"]);

  await user.type(searchInput, "cafe\u0301");
  expect(sheetNames(sheet)).toEqual(["Café"]);
  await user.clear(searchInput);
  await user.type(searchInput, "zzzz");
  expect(within(sheet).getByText("No matching categories.")).toBeTruthy();
  await closeCategorySheet(user, sheet);
  expect(catTrigger.textContent).toBe("Select a category");

  catTrigger.focus();
  await user.tab();
  const catErr = await screen.findByText("Select a category.");
  expect(catTrigger.getAttribute("aria-invalid")).toBe("true");
  expect(catTrigger.getAttribute("aria-describedby")?.split(/\s+/)).toContain(
    catErr.id,
  );

  await user.type(amt, "10");
  await user.click(recentBtn);
  expect(cpInput.value).toBe("Corner Market");
  expect(recentBtn.getAttribute("aria-pressed")).toBe("true");
  await pickCategory(user, "Groceries");
  await user.click(save);

  await screen.findByText(/counterparty is unavailable/i);
  await waitFor(() => expect(document.activeElement).toBe(cpInput));
  await waitFor(() => expect(sugFetches).toBeGreaterThanOrEqual(2));
  expect(posts[0]).toMatchObject({ counterparty_id: cp1.id });
  expect("counterparty_name" in posts[0]).toBe(false);

  await user.click(save);
  await waitFor(() => expect(posts).toHaveLength(2));
  expect(posts[1]).toMatchObject({ counterparty_id: cp1.id });
  expect("counterparty_name" in posts[1]).toBe(false);

  await user.clear(cpInput);
  await user.type(cpInput, "corner");
  const listbox = await screen.findByRole("listbox");
  const options = within(listbox).getAllByRole("option");
  expect(options.map((o) => o.textContent)).toEqual([
    "Corner Market",
    "Corner Bakery",
  ]);
  await user.click(options[1]);
  expect(cpInput.value).toBe("Corner Bakery");
  const beforeSaveFetches = sugFetches;
  await user.click(save);
  expect((await screen.findByRole("status")).textContent).toBe(
    "Saved €10.00 at Corner Bakery in Groceries.",
  );
  expect(posts[2]).toMatchObject({ counterparty_id: cp2.id });
  expect("counterparty_name" in posts[2]).toBe(false);
  await waitFor(() => expect(sugFetches).toBeGreaterThan(beforeSaveFetches));

  await user.type(amt, "7.50");
  await user.click(screen.getByRole("button", { name: "Northwind GmbH" }));
  await user.type(cpInput, " EU");
  await pickCategory(user, "Travel");
  await user.click(save);
  expect((await screen.findByRole("status")).textContent).toBe(
    "Saved €7.50 at Northwind GmbH EU in Travel.",
  );
  expect(posts[3]).toMatchObject({ counterparty_name: "Northwind GmbH EU" });
  expect("counterparty_id" in posts[3]).toBe(false);
});

it("entry: post-save actions, diff review, 412/uncertain trash and unavailable replay", async () => {
  const user = userEvent.setup();
  const txPath = `/api/v1/transactions/${sampleTx1.id}`;
  const cat = {
    ...groceriesCat,
    id: sampleTx1.category_id,
    name: "Old Groceries (Archived)",
  };
  let srv: typeof sampleTx1 | null = {
    ...sampleTx1,
    transaction_date: parseDate(localToday()) ?? "2026-06-12",
    notes: "",
  };
  let postCode = 201;
  let getRes: Promise<Response> | null = null;
  let trashRes: Response | null = null;
  const c = { get: 0, sug: 0 };
  const tags: string[] = [];
  stubEntryApi(
    () => jsonRes({ id: sampleTx1.id }, postCode),
    undefined,
    (p, req) => {
      if (p === "/api/v1/categories") return jsonRes({ categories: [cat] });
      if (p === "/api/v1/entry-suggestions") {
        c.sug += 1;
        return jsonRes(emptySuggestions);
      }
      if (p === txPath && req.method === "GET") {
        c.get += 1;
        const r = getRes;
        getRes = null;
        return r ?? (srv ? jsonRes(srv) : jsonRes({}, 404));
      }
      if (p !== `${txPath}/trash`) return null;
      tags.push(`TRASH:${req.headers.get("if-match")}`);
      const r = trashRes;
      trashRes = null;
      if (r) return r;
      srv = null;
      return new Response(null, { status: 204 });
    },
  );
  const { qc } = renderApp("/entry");
  await screen.findByLabelText("Amount (EUR)");
  await waitFor(() => expect(roleBtn("Save transaction").disabled).toBe(false));
  const saveFresh = async () => {
    await fillEntry(user, "42.50", sampleTx1.counterparty_name, cat.name);
    await user.click(roleBtn("Save transaction"));
    await screen.findByRole("button", { name: "Edit original" });
  };

  await saveFresh();
  let relGet!: () => void;
  getRes = new Promise<Response>((r) => (relGet = () => r(jsonRes(srv))));
  expect(c.get).toBe(0);
  await user.click(roleBtn("Edit original"));
  const sheet = await openCategorySheet(user);
  expect(screen.queryByRole("button", { name: /Edit original/ })).toBeNull();
  relGet();
  await closeCategorySheet(user, sheet);
  await noDlg();

  postCode = 200;
  await saveFresh();
  await user.click(roleBtn("Edit original"));
  const rev = await screen.findByRole("dialog", { name: /review changes/i });
  expect(rev.textContent).toContain(
    `Current: ${sampleTx1.category_name} [Archived] · Submitted: ${cat.name} [Active]`,
  );
  await user.click(btnIn(rev, "Continue to edit"));
  await screen.findByRole("dialog", { name: "Edit transaction" });
  const ids = [...document.querySelectorAll("[id]")].map((e) => e.id);
  expect(ids.length).toBe(new Set(ids).size);
  await actDialog(user, /edit transaction/i, "Cancel");
  expect([document.activeElement, unloadPrevented()]).toEqual([
    roleBtn("Edit original"),
    false,
  ]);

  srv = sampleTx1;
  await user.click(roleBtn("Delete to trash"));
  const td = await screen.findByRole("dialog", { name: /move transaction/i });
  const clickTd = (n: string) => user.click(btnIn(td, n));
  trashRes = jsonRes({}, 412);
  await clickTd("Confirm delete to trash");
  srv = { ...sampleTx1, amount_cents: 2600, notes: "Intervening", etag: '"5"' };
  await clickTd("Refresh transaction");
  await within(td).findByText(/Current: €26\.00/);
  trashRes = jsonRes({}, 503);
  await clickTd("Confirm delete to trash");
  await within(td).findByRole("button", { name: "Refresh transaction" });
  expect(unloadPrevented()).toBe(true);
  await clickTd("Refresh transaction");
  await within(td).findByText(/still active/i);

  const keys = [["dashboard"], ["transactions"], ["references"]];
  keys.forEach((k) => qc.setQueryData(k, {}));
  const sug0 = c.sug;
  await clickTd("Confirm delete to trash");
  await noDlg();
  await waitFor(() => expect(unloadPrevented()).toBe(false));
  expect([tags, document.activeElement, c.sug > sug0]).toEqual([
    ['TRASH:"2"', 'TRASH:"5"', 'TRASH:"5"'],
    screen.getByRole("status"),
    true,
  ]);
  expect(keys.every((k) => qc.getQueryState(k)?.isInvalidated)).toBe(true);

  await saveFresh();
  await user.click(roleBtn("Edit original"));
  const al = await screen.findByRole("alert");
  expect(al.textContent).toMatch(/moved to trash or permanently removed/i);
  expect([
    document.activeElement,
    screen.queryByRole("button", { name: /Edit original/ }),
  ]).toEqual([al, null]);
});
