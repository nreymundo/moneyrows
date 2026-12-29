import { MantineProvider } from "@mantine/core";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import {
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
} from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, expect, it, vi } from "vitest";
import { MemoryRouter } from "react-router";
import App from "./App.tsx";
import {
  localToday,
  parseAmount,
  parseDate,
  validateNotes,
} from "../features/entry/EntryForm.tsx";

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
});

function renderApp(path = "/") {
  const qc = new QueryClient();
  render(
    <MantineProvider>
      <QueryClientProvider client={qc}>
        <MemoryRouter initialEntries={[path]}>
          <App />
        </MemoryRouter>
      </QueryClientProvider>
    </MantineProvider>,
  );
  return qc;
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
  vi.stubGlobal("fetch", (req: Request) =>
    new URL(req.url).pathname === "/api/v1/categories"
      ? Promise.resolve(Response.json({ categories: [] }))
      : fetchMock(req),
  );

  const clickLogout = async () => {
    await userEvent.click(screen.getByRole("button", { name: "More" }));
    await userEvent.click(await screen.findByText("Log out"));
  };

  const qc = renderApp("/entry");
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

  const qc = renderApp("/entry");
  const typeEl =
    await screen.findByLabelText<HTMLSelectElement>("Transaction type");
  const catEl = screen.getByLabelText<HTMLSelectElement>("Category");
  const nameEl = screen.getByLabelText<HTMLInputElement>("Category name");
  const groupEl = screen.getByLabelText<HTMLSelectElement>("Category group");
  const createBtn = screen.getByRole<HTMLButtonElement>("button", {
    name: "Create category",
  });
  const opts = () => Array.from(catEl.options).map((o) => o.text);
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
      opts(),
      createBtn.disabled,
    ]).toEqual([0, undefined, ["Select a category"], true]);
  };

  await release(() => expect(createBtn.disabled).toBe(true));
  expect(typeEl.value).toBe("expense");
  await waitEnabled();
  await waitFor(() =>
    expect(opts()).toEqual(["Select a category", "Groceries"]),
  );
  expect(catEl.value).toBe("");

  await user.selectOptions(catEl, categories[0].id);
  await user.selectOptions(typeEl, "refund");
  expect(catEl.value).toBe(categories[0].id);

  focus();
  const retryBtn = await findBtn("Retry session check");
  expect([typeEl.value, createBtn.disabled]).toEqual(["refund", true]);
  await user.click(retryBtn);
  await waitEnabled();
  expect([typeEl.value, catEl.value]).toEqual(["refund", categories[0].id]);

  focus();
  await expectExpired();
  focus();
  await waitEnabled();
  await waitFor(() =>
    expect([typeEl.value, catEl.value, opts()]).toEqual([
      "refund",
      categories[0].id,
      ["Select a category", "Groceries"],
    ]),
  );

  await user.selectOptions(typeEl, "income");
  expect([catEl.value, opts()]).toEqual(["", ["Select a category", "Salary"]]);
  await user.selectOptions(typeEl, "investment_contribution");
  expect(opts()).toEqual(["Select a category", "Index Fund"]);
  await user.selectOptions(catEl, categories[2].id);
  await user.selectOptions(typeEl, "investment_withdrawal");
  expect(catEl.value).toBe(categories[2].id);
  await user.selectOptions(typeEl, "expense");
  expect(catEl.value).toBe("");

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
  await waitFor(() => expect(opts()).toContain("Coffee"));
  expect(catEl.value).toBe("");
  await user.selectOptions(catEl, "44444444-4444-4444-8444-444444444444");
  expect(catEl.value).toBe("44444444-4444-4444-8444-444444444444");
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
  const cid = "11111111-1111-4111-8111-111111111111";
  const incId = "22222222-2222-4222-8222-222222222222";
  const invId = "33333333-3333-4333-8333-333333333333";
  const posts: Array<{ key: string | null; body: unknown }> = [];
  let resume: (() => void) | undefined;
  let failNext = false;
  const j = (b: unknown, s = 200) => Response.json(b, { status: s });
  const set = (el: Element, value: string) =>
    fireEvent.change(el, { target: { value } });
  const lbl = <T extends HTMLElement>(l: string) => screen.getByLabelText<T>(l);
  const btn = (name: string) => screen.getByRole("button", { name });
  const cats = [
    { id: cid, name: "Groceries", group: "expense" },
    { id: incId, name: "Equity compensation", group: "income" },
    { id: invId, name: "Investments", group: "investment" },
  ];
  const err422 = {
    code: "validation_failed",
    errors: [{ field: "category_id", code: "invalid_category" }],
  };
  vi.stubGlobal("fetch", async (req: Request) => {
    const p = new URL(req.url).pathname;
    if (p === "/api/v1/session") return j({ csrf_token: "csrf-1" });
    if (p === "/api/v1/categories") return j({ categories: cats });
    const n = posts.push({
      key: req.headers.get("idempotency-key"),
      body: await req.json(),
    });
    if (n <= 2) await new Promise<void>((r) => (resume = r));
    if (n === 1) return j(err422, 422);
    return failNext
      ? j({ code: "service_unavailable" }, 503)
      : j({ id: `${n}2222222-2222-4222-8222-222222222222` }, 201);
  });

  renderApp("/entry");
  const amt = await screen.findByLabelText<HTMLInputElement>("Amount (EUR)");
  const typeEl = lbl<HTMLSelectElement>("Transaction type");
  const dateEl = lbl<HTMLInputElement>("Transaction date");
  const cp = lbl<HTMLInputElement>("Merchant");
  const cat = lbl<HTMLSelectElement>("Category");
  const save = btn("Save transaction") as HTMLButtonElement;
  expect(dateEl.value).toBe(localToday());
  expect(amt.inputMode).toBe("decimal");
  await waitFor(() => expect(cat.options).toHaveLength(2));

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
  await user.selectOptions(cat, cid);
  await user.click(btn("Add notes"));
  set(lbl("Notes"), "🍕".repeat(4001));
  await user.click(btn("Hide notes"));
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
  resume!();
  const status = await screen.findByRole("status");
  expect(status.textContent).toBe("Saved €1,234.56 at Café Shop in Groceries.");
  expect(posts[1].body).toEqual({
    type: "expense",
    amount_cents: 123456,
    currency: "EUR",
    transaction_date: parseDate(localToday()),
    category_id: cid,
    counterparty_name: "  Cafe\u0301   Shop  ",
  });
  expect(posts[1].key).toMatch(
    /^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$/,
  );

  for (const [typ, role, party, catId, prep, catName] of [
    ["income", "Source", "Northwind", incId, "from", "Equity compensation"],
    ["refund", "Refunded by", "Northwind", cid, "from", "Groceries"],
    [
      "investment_contribution",
      "Investment provider",
      "Broker",
      invId,
      "to",
      "Investments",
    ],
    [
      "investment_withdrawal",
      "Investment provider",
      "Broker",
      invId,
      "from",
      "Investments",
    ],
  ] as const) {
    await user.selectOptions(typeEl, typ);
    expect(lbl(role)).toBe(cp);
    set(amt, "100");
    set(dateEl, "15/06/2027");
    set(cp, party);
    await user.selectOptions(cat, catId);
    await user.click(save);
    expect((await screen.findByRole("status")).textContent).toBe(
      `Saved €100.00 ${prep} ${party} in ${catName}.`,
    );
    expect([typeEl.value, dateEl.value, cat.value]).toEqual([
      "expense",
      localToday(),
      "",
    ]);
    expect(lbl("Merchant")).toBe(cp);
    expect(posts.at(-1)?.body).toEqual({
      type: typ,
      amount_cents: 10000,
      currency: "EUR",
      transaction_date: "2027-06-15",
      category_id: catId,
      counterparty_name: party,
    });
  }

  const prevCount = posts.length;
  set(amt, "1234.56");
  set(cp, "Café Shop");
  await user.selectOptions(cat, cid);
  await user.click(save);
  await waitFor(() => expect(posts).toHaveLength(prevCount + 1));
  const repeatKey = posts.at(-1)?.key;
  failNext = true;
  set(amt, "5");
  set(cp, "Corner Market");
  await user.selectOptions(cat, cid);
  await user.click(save);
  await screen.findByRole("alert");
  expect(repeatKey).not.toBe(posts[1].key);
  expect([save.disabled, amt.disabled]).toEqual([true, true]);
});
