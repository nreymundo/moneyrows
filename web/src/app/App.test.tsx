import { MantineProvider } from "@mantine/core";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import {
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, expect, it, vi } from "vitest";
import { createMemoryRouter, RouterProvider } from "react-router";
import App from "./App.tsx";
import {
  localToday,
  parseAmount,
  parseDate,
  parseRetryAfter,
  validateNotes,
} from "../features/entry/EntryForm.tsx";

afterEach(() => {
  vi.useRealTimers();
  cleanup();
  vi.unstubAllGlobals();
});

function renderApp(path: string | string[] = "/") {
  const qc = new QueryClient();
  const router = createMemoryRouter([{ path: "*", Component: App }], {
    initialEntries: Array.isArray(path) ? path : [path],
  });
  render(
    <MantineProvider>
      <QueryClientProvider client={qc}>
        <RouterProvider router={router} />
      </QueryClientProvider>
    </MantineProvider>,
  );
  return { qc, router };
}

const groceriesCat = {
  id: "11111111-1111-4111-8111-111111111111",
  name: "Groceries",
  group: "expense",
};

const emptySuggestions = {
  recent_counterparty_ids: [],
  counterparties: [],
  recent_category_ids: { income: [], expense: [], investment: [] },
};

const sheetNames = (dialog: HTMLElement) =>
  within(dialog)
    .getAllByRole("button")
    .filter((b) => b.getAttribute("aria-label") !== "Close category picker")
    .map((b) => b.textContent?.replace(/^✓ /, "") ?? "");

const openCategorySheet = async (user: ReturnType<typeof userEvent.setup>) => {
  await user.click(screen.getByLabelText("Category"));
  return screen.findByRole("dialog", { name: "Select category" });
};

const waitCategorySheetClosed = () =>
  waitFor(() =>
    expect(
      screen.queryByRole("dialog", { name: "Select category" }),
    ).toBeNull(),
  );

const closeCategorySheet = async (
  user: ReturnType<typeof userEvent.setup>,
  dialog: HTMLElement,
) => {
  await user.click(
    within(dialog).getByRole("button", { name: "Close category picker" }),
  );
  await waitCategorySheetClosed();
};

async function pickCategory(
  user: ReturnType<typeof userEvent.setup>,
  name: string,
) {
  const dialog = await openCategorySheet(user);
  await user.click(within(dialog).getByRole("button", { name }));
  await waitCategorySheetClosed();
}

const roleBtn = (name: string) =>
  screen.getByRole<HTMLButtonElement>("button", { name });
const jsonRes = (b: unknown, s = 200, h?: HeadersInit) =>
  Response.json(b, h ? { status: s, headers: h } : { status: s });
const focusWindow = () => window.dispatchEvent(new Event("focus"));
const unloadPrevented = () => {
  const ev = new Event("beforeunload", { cancelable: true });
  window.dispatchEvent(ev);
  return ev.defaultPrevented;
};
const actDialog = async (
  user: ReturnType<typeof userEvent.setup>,
  name: RegExp,
  button: string,
  text?: RegExp,
) => {
  const d = await screen.findByRole("dialog", { name });
  if (text) expect(d.textContent).toMatch(text);
  await user.click(within(d).getByRole("button", { name: button }));
  await waitFor(() =>
    expect(screen.queryByRole("dialog", { name })).toBeNull(),
  );
};
const fillEntry = async (
  user: ReturnType<typeof userEvent.setup>,
  amt: string,
  cp: string,
) => {
  fireEvent.change(screen.getByLabelText("Amount (EUR)"), {
    target: { value: amt },
  });
  fireEvent.change(screen.getByLabelText("Merchant"), {
    target: { value: cp },
  });
  await pickCategory(user, "Groceries");
};

type PostRec = {
  key: string | null;
  csrf: string | null;
  body: unknown;
  aborted: boolean;
};

function stubEntryApi(
  onPost: (req: Request, e: PostRec) => Response | Promise<Response>,
) {
  const state = { sessionCalls: 0, expireNext: 0, logoutCalls: 0 };
  const posts: PostRec[] = [];
  vi.stubGlobal("fetch", async (req: Request) => {
    const p = new URL(req.url).pathname;
    if (p === "/api/v1/session") {
      if (state.expireNext > 0) {
        state.expireNext -= 1;
        return new Response(null, { status: 401 });
      }
      return jsonRes({ csrf_token: `csrf-${++state.sessionCalls}` });
    }
    if (p === "/api/v1/categories")
      return jsonRes({ categories: [groceriesCat] });
    if (p === "/api/v1/entry-suggestions") return jsonRes(emptySuggestions);
    if (p === "/api/v1/logout") {
      state.logoutCalls += 1;
      return new Response(null, { status: 204 });
    }
    const entry: PostRec = {
      key: req.headers.get("idempotency-key"),
      csrf: req.headers.get("x-csrf-token"),
      body: (await req.json()) as unknown,
      aborted: false,
    };
    posts.push(entry);
    return onPost(req, entry);
  });
  return { state, posts };
}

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
  fetchMock
    .mockResolvedValueOnce(Response.json({ code: "csrf" }, { status: 403 }))
    .mockResolvedValueOnce(Response.json({ csrf_token: "csrf-4" }))
    .mockRejectedValueOnce(new Error("connection lost"))
    .mockResolvedValueOnce(new Response(null, { status: 401 }));
  vi.stubGlobal("fetch", (req: Request) => {
    const p = new URL(req.url).pathname;
    if (p === "/api/v1/categories")
      return Promise.resolve(Response.json({ categories: [] }));
    if (p === "/api/v1/entry-suggestions")
      return Promise.resolve(Response.json(emptySuggestions));
    return fetchMock(req);
  });

  const clickLogout = async () => {
    await userEvent.click(screen.getByRole("button", { name: "More" }));
    await userEvent.click(await screen.findByText("Log out"));
  };

  const { qc } = renderApp("/entry");
  await screen.findByRole("heading", { name: "New transaction" });
  qc.setQueryData(["transactions"], [{ id: 1 }]);

  await userEvent.click(screen.getByRole("link", { name: "Dashboard" }));
  await screen.findByRole("heading", { name: "Dashboard" });

  await userEvent.click(screen.getByRole("link", { name: "Entry" }));
  await waitFor(() => expect(document.activeElement?.tagName).toBe("H1"));
  window.dispatchEvent(new Event("focus"));
  await waitFor(() => expect(fetchMock).toHaveBeenCalledTimes(4));

  await clickLogout();
  await screen.findByRole("alert");

  await clickLogout();
  await screen.findByRole("heading", { name: "Signed out" });

  const headers = fetchMock.mock.calls.map(([r]) =>
    r.headers.get(
      r.method === "POST" ? "x-csrf-token" : "x-moneyrows-activity",
    ),
  );
  const want = ["1", "1", "1", null, "csrf-3", null, "csrf-4", null];
  expect(headers).toEqual(want);
  expect(qc.getQueryData(["transactions"])).toBeUndefined();
});

it("entry: five-type compatibility, draft preservation and gated category creation", async () => {
  const user = userEvent.setup();
  const c = (id: string, name: string, group: string) => ({ id, name, group });
  const categories = [
    c("11111111-1111-4111-8111-111111111111", "Groceries", "expense"),
    c("22222222-2222-4222-8222-222222222222", "Salary", "income"),
    c("33333333-3333-4333-8333-333333333333", "Index Fund", "investment"),
  ];
  const posts: Array<{ csrf: string | null; body: unknown }> = [];
  const ok = (body: unknown, status = 200) => Response.json(body, { status });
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
        return ok({ csrf_token: `csrf-${sessionCall}` });
      }
      if (p === "/api/v1/entry-suggestions") return ok(emptySuggestions);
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
        return ok({ categories: [...categories] });
      }
      const body = (await req.json()) as { name: string; group: string };
      posts.push({ csrf: req.headers.get("x-csrf-token"), body });
      if (posts.length <= 2) {
        if (posts.length === 2) await hold();
        return ok(
          {
            code: "category_exists",
            errors: [{ field: "name", code: "category_exists" }],
          },
          409,
        );
      }
      if (posts.length === 3) return ok({ code: "forbidden" }, 403);
      if (posts.length === 4) return ok({ code: "unauthorized" }, 401);
      if (posts.length === 5) return Promise.reject(new Error("network lost"));
      await hold();
      const created = c(
        "44444444-4444-4444-8444-444444444444",
        "Coffee",
        body.group,
      );
      categories.push(created);
      return ok(created, 201);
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
  const focus = () => window.dispatchEvent(new Event("focus"));
  const findBtn = (name: string) => screen.findByRole("button", { name });
  const expectAlert = async (re: RegExp) =>
    expect((await screen.findByRole("alert")).textContent).toMatch(re);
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

  focus();
  const retryBtn = await findBtn("Retry session check");
  expect([typeEl.value, createBtn.disabled]).toEqual(["refund", true]);
  await user.click(retryBtn);
  await waitEnabled();
  expect([typeEl.value, catEl.textContent]).toEqual(["refund", "Groceries"]);

  focus();
  await expectExpired();
  focus();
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
  focus();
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
  const set = (el: Element, value: string) =>
    fireEvent.change(el, { target: { value } });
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
  expect((await screen.findByRole("alert")).textContent).toMatch(
    /may have been saved.*reloading/i,
  );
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
  const clickLogout = async () => {
    await user.click(roleBtn("More"));
    await user.click(await screen.findByText("Log out"));
  };

  const { router } = renderApp(["/", "/entry"]);
  let amt = await screen.findByLabelText<HTMLInputElement>("Amount (EUR)");
  await waitFor(() => expect(roleBtn("Save transaction").disabled).toBe(false));
  expect(unloadPrevented()).toBe(false);

  fireEvent.change(amt, { target: { value: "14.50" } });
  expect(unloadPrevented()).toBe(true);
  await user.click(screen.getByRole("link", { name: "Dashboard" }));
  await actDialog(user, /discard unsaved changes/i, "Keep editing");
  expect(amt.value).toBe("14.50");
  await clickLogout();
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
  nextPost = () =>
    new Promise<Response>((res) => {
      finishPending = () =>
        res(jsonRes({ id: "93333333-3333-4333-8333-333333333333" }, 201));
    });
  await fillEntry(user, "6.00", "Corner Deli");
  await user.click(roleBtn("Save transaction"));
  await waitFor(() => expect(finishPending).toBeDefined());
  await clickLogout();
  await screen.findByRole("dialog", { name: /abandon uncertain save/i });
  finishPending!();
  await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
  fireEvent.change(amt, { target: { value: "9.00" } });
  expect(screen.queryByRole("dialog")).toBeNull();

  nextPost = () => jsonRes({ code: "service_unavailable" }, 503);
  await fillEntry(user, "9.00", "Bakery");
  await user.click(roleBtn("Save transaction"));
  await screen.findByRole("button", { name: "Retry" });
  expect(unloadPrevented()).toBe(true);
  await user.click(screen.getByRole("link", { name: "Dashboard" }));
  await actDialog(user, /abandon uncertain save/i, "Cancel", /check history/i);
  await clickLogout();
  await actDialog(user, /abandon uncertain save/i, "Abandon", /check history/i);
  await screen.findByRole("heading", { name: "Signed out" });
  expect(state.logoutCalls).toBe(1);
});

it("entry: timeout, 401/403/409/429, Retry-After and session expiry recovery", async () => {
  const now = Date.parse("2026-10-21T07:27:55Z");
  expect(parseRetryAfter("3", now)).toBe(3);
  expect(parseRetryAfter("0", now)).toBe(0);
  expect(parseRetryAfter("Wed, 21 Oct 2026 07:28:00 GMT", now)).toBe(5);
  expect(parseRetryAfter("Wed, 21 Oct 2026 07:27:50 GMT", now)).toBe(0);
  expect([parseRetryAfter("bad", now), parseRetryAfter(null, now)]).toEqual([
    null,
    null,
  ]);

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
  expect((await screen.findByRole("alert")).textContent).toMatch(/denied/i);
  expect([amt.disabled, posts.length]).toEqual([false, 1]);

  nextPost = res429("3");
  await user.click(save());
  expect((await screen.findByRole("alert")).textContent).toMatch(/3s/i);
  expect([amt.disabled, save().disabled]).toEqual([false, true]);
  expect(posts[1].key).toBe(posts[0].key);
  await vi.advanceTimersByTimeAsync(3_000);
  await waitFor(() => expect(save().disabled).toBe(false));
  expect(posts).toHaveLength(2);

  nextPost = () => jsonRes({ code: "idempotency_conflict" }, 409);
  await user.click(save());
  expect((await screen.findByRole("alert")).textContent).toMatch(/already/i);
  fireEvent.change(amt, { target: { value: "15.00" } });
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
  expect((await screen.findByRole("alert")).textContent).toMatch(/denied/i);
  expect([amt.disabled, retry().disabled]).toEqual([true, false]);
  expect(posts[5].key).toBe(timedOut.key);

  nextPost = res429("2");
  await user.click(retry());
  await waitFor(() => expect(posts).toHaveLength(7));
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

  fireEvent.change(amt, { target: { value: "9.00" } });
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
  const j = (b: unknown, s = 200) => Response.json(b, { status: s });

  vi.stubGlobal("fetch", async (req: Request) => {
    const p = new URL(req.url).pathname;
    if (p === "/api/v1/session") return j({ csrf_token: "csrf-1" });
    if (p === "/api/v1/categories")
      return j({ categories: [catAlpha, catCafe, catGroceries, catTravel] });
    if (p === "/api/v1/entry-suggestions") {
      sugFetches += 1;
      return j({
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
      return j(
        {
          code: "validation_failed",
          errors: [{ field: "counterparty_id", code: "invalid_counterparty" }],
        },
        422,
      );
    }
    return j({ id: `${posts.length}2222222-2222-4222-8222-222222222222` }, 201);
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
