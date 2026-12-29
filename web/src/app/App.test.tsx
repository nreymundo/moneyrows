import { MantineProvider } from "@mantine/core";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { cleanup, render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, expect, it, vi } from "vitest";
import { MemoryRouter } from "react-router";
import App from "./App.tsx";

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
  const ok = (body: unknown, status = 200) =>
    Promise.resolve(Response.json(body, { status }));
  const empty = (status: number) =>
    Promise.resolve(new Response(null, { status }));
  const sessions: Array<string | number> = [
    "csrf-1",
    500,
    "csrf-2",
    401,
    "csrf-3",
    "csrf-4",
    "csrf-5",
    "csrf-6",
  ];
  let releaseInitialGet: (() => void) | undefined;
  let releasePendingRefresh: (() => void) | undefined;
  let releaseFinalPost: (() => void) | undefined;
  const getQueue: Array<() => Promise<Response>> = [
    () =>
      new Promise<Response>((r) => {
        releaseInitialGet = () =>
          r(Response.json({ categories: [...categories] }));
      }),
  ];
  const assignSpy = vi.fn();
  vi.stubGlobal("location", { ...window.location, assign: assignSpy });

  const conflict = {
    type: "about:blank",
    title: "Conflict",
    status: 409,
    code: "category_exists",
    errors: [{ field: "name", code: "category_exists" }],
  };
  vi.stubGlobal(
    "fetch",
    vi.fn<(req: Request) => Promise<Response>>(async (req) => {
      const p = new URL(req.url).pathname;
      if (p === "/api/v1/session") {
        const next = sessions.shift() ?? "csrf-fallback";
        return typeof next === "number"
          ? empty(next)
          : ok({ csrf_token: next });
      }
      if (p === "/api/v1/categories" && req.method === "GET")
        return getQueue.shift()?.() ?? ok({ categories: [...categories] });
      const body = (await req.json()) as { name: string; group: string };
      posts.push({ csrf: req.headers.get("x-csrf-token"), body });
      if (posts.length === 1) return ok(conflict, 409);
      if (posts.length === 2) return ok({ code: "forbidden" }, 403);
      if (posts.length === 3) return ok({ code: "unauthorized" }, 401);
      if (posts.length === 4) {
        getQueue.push(
          () =>
            new Promise<Response>((r) => {
              releasePendingRefresh = () =>
                r(new Response(null, { status: 500 }));
            }),
          () => empty(401),
        );
        return Promise.reject(new Error("network lost"));
      }
      await new Promise<void>((r) => {
        releaseFinalPost = r;
      });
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
    expect(link).toHaveProperty(
      "href",
      expect.stringContaining("/auth/login?return_to=/entry"),
    );
    expect([
      assignSpy.mock.calls.length,
      qc.getQueryData(["categories"]),
      opts(),
      createBtn.disabled,
    ]).toEqual([0, undefined, ["Select a category"], true]);
  };

  await waitFor(() => expect(releaseInitialGet).toBeDefined());
  expect(createBtn.disabled).toBe(true);
  releaseInitialGet!();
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
  expect(await screen.findByText("Enter a category name.")).toBeTruthy();
  expect([nameEl.value, document.activeElement, posts.length]).toEqual([
    " \u0085 ",
    nameEl,
    0,
  ]);

  await setName("Old Coffee");
  await user.selectOptions(groupEl, "expense");
  await user.click(createBtn);
  expect(
    await screen.findByText(
      "A category with this name already exists in this group.",
    ),
  ).toBeTruthy();
  expect([nameEl.value, document.activeElement]).toEqual([
    "Old Coffee",
    nameEl,
  ]);

  await setName("Coffee");
  await user.click(createBtn);
  expect(await screen.findByRole("alert")).toHaveProperty(
    "textContent",
    expect.stringMatching(/denied/i),
  );
  expect(nameEl.value).toBe("Coffee");

  await user.click(createBtn);
  await expectExpired();
  await user.click(await findBtn("Check session"));
  await waitEnabled();
  expect(posts).toHaveLength(3);

  await user.click(createBtn);
  await waitFor(() => expect(releasePendingRefresh).toBeDefined());
  expect(createBtn.disabled).toBe(true);
  releasePendingRefresh!();
  const refreshBtn = await findBtn("Refresh categories");
  expect(createBtn.disabled).toBe(true);
  await user.click(refreshBtn);
  await expectExpired();
  focus();
  await waitEnabled();
  expect(await screen.findByRole("alert")).toHaveProperty(
    "textContent",
    expect.stringMatching(/check the updated list/i),
  );
  expect(nameEl.value).toBe("Coffee");

  await user.click(createBtn);
  await waitFor(() => expect(releaseFinalPost).toBeDefined());
  await user.type(nameEl, " Beans");
  releaseFinalPost!();
  expect(await screen.findByText("Category created.")).toBeTruthy();
  expect(nameEl.value).toBe("Coffee Beans");
  expect(posts[4]).toEqual({
    csrf: "csrf-6",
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
