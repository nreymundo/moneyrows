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

it("entry: five-type compatibility and accessible category creation", async () => {
  const user = userEvent.setup();
  const categories = [
    {
      id: "11111111-1111-4111-8111-111111111111",
      name: "Groceries",
      group: "expense",
    },
    {
      id: "22222222-2222-4222-8222-222222222222",
      name: "Salary",
      group: "income",
    },
    {
      id: "33333333-3333-4333-8333-333333333333",
      name: "Index Fund",
      group: "investment",
    },
  ];
  const posts: Array<{ csrf: string | null; body: unknown }> = [];
  let getCount = 0;
  let releaseFinalPost: (() => void) | undefined;
  vi.stubGlobal(
    "fetch",
    vi.fn<(req: Request) => Promise<Response>>(async (req) => {
      const p = new URL(req.url).pathname;
      if (p === "/api/v1/session")
        return Response.json({ csrf_token: "csrf-entry" });
      if (p === "/api/v1/categories" && req.method === "GET") {
        getCount += 1;
        return Response.json({ categories: [...categories] });
      }
      const body = (await req.json()) as { name: string; group: string };
      posts.push({ csrf: req.headers.get("x-csrf-token"), body });
      if (posts.length === 1) {
        return Response.json(
          {
            type: "about:blank",
            title: "Conflict",
            status: 409,
            code: "category_archived_conflict",
            errors: [{ field: "name", code: "category_archived_conflict" }],
          },
          { status: 409 },
        );
      }
      if (posts.length === 2)
        return Response.json({ code: "forbidden" }, { status: 403 });
      if (posts.length === 3) return Promise.reject(new Error("network lost"));
      await new Promise<void>((resolve) => {
        releaseFinalPost = resolve;
      });
      const created = {
        id: "44444444-4444-4444-8444-444444444444",
        name: "Coffee",
        group: body.group,
      };
      categories.push(created);
      return Response.json(created, { status: 201 });
    }),
  );

  renderApp("/entry");
  const typeSelect =
    await screen.findByLabelText<HTMLSelectElement>("Transaction type");
  const categorySelect = screen.getByLabelText<HTMLSelectElement>("Category");
  const options = () => Array.from(categorySelect.options).map((o) => o.text);

  expect(typeSelect.value).toBe("expense");
  await waitFor(() =>
    expect(options()).toEqual(["Select a category", "Groceries"]),
  );
  expect(categorySelect.value).toBe("");

  await user.selectOptions(categorySelect, categories[0].id);
  await user.selectOptions(typeSelect, "refund");
  expect(categorySelect.value).toBe(categories[0].id);
  await user.selectOptions(typeSelect, "income");
  expect(categorySelect.value).toBe("");
  expect(options()).toEqual(["Select a category", "Salary"]);
  await user.selectOptions(typeSelect, "investment_contribution");
  expect(options()).toEqual(["Select a category", "Index Fund"]);
  await user.selectOptions(categorySelect, categories[2].id);
  await user.selectOptions(typeSelect, "investment_withdrawal");
  expect(categorySelect.value).toBe(categories[2].id);
  await user.selectOptions(typeSelect, "expense");
  expect(categorySelect.value).toBe("");

  const nameInput = screen.getByLabelText<HTMLInputElement>("Category name");
  const groupSelect =
    screen.getByLabelText<HTMLSelectElement>("Category group");
  const createBtn = screen.getByRole("button", { name: "Create category" });

  await user.type(nameInput, " \u0085 ");
  await user.click(createBtn);
  expect(await screen.findByText("Enter a category name.")).toBeTruthy();
  expect(nameInput.value).toBe(" \u0085 ");
  expect(document.activeElement).toBe(nameInput);
  expect(posts).toHaveLength(0);

  await user.clear(nameInput);
  await user.type(nameInput, "Old Coffee");
  await user.selectOptions(groupSelect, "expense");
  await user.click(createBtn);
  expect(
    await screen.findByText(
      "An archived category with this name already exists in this group.",
    ),
  ).toBeTruthy();
  expect(nameInput.value).toBe("Old Coffee");
  expect(document.activeElement).toBe(nameInput);

  await user.clear(nameInput);
  await user.type(nameInput, "Coffee");
  await user.click(createBtn);
  expect(await screen.findByRole("alert")).toHaveProperty(
    "textContent",
    expect.stringMatching(/denied/i),
  );
  expect(nameInput.value).toBe("Coffee");

  const getsBeforeUncertain = getCount;
  await user.click(createBtn);
  expect(await screen.findByRole("alert")).toHaveProperty(
    "textContent",
    expect.stringMatching(/check the updated list/i),
  );
  await waitFor(() => expect(getCount).toBeGreaterThan(getsBeforeUncertain));
  expect(nameInput.value).toBe("Coffee");

  await user.click(createBtn);
  await waitFor(() => expect(releaseFinalPost).toBeDefined());
  await user.type(nameInput, " Beans");
  releaseFinalPost!();
  expect(await screen.findByText("Category created.")).toBeTruthy();
  expect(nameInput.value).toBe("Coffee Beans");
  expect(posts[3]).toEqual({
    csrf: "csrf-entry",
    body: { name: "Coffee", group: "expense" },
  });
  await waitFor(() => expect(options()).toContain("Coffee"));
  expect(categorySelect.value).toBe("");
  await user.selectOptions(
    categorySelect,
    "44444444-4444-4444-8444-444444444444",
  );
  expect(categorySelect.value).toBe("44444444-4444-4444-8444-444444444444");
});

it.each([
  ["https://evil.example", "/auth/login?return_to=/"],
  ["/entry", "/auth/login?return_to=/entry"],
])("sanitizes retry link for %s", (returnTo, expected) => {
  renderApp(`/sign-in-failed?return_to=${encodeURIComponent(returnTo)}`);
  const link = screen.getByRole("link", { name: "Retry" });
  expect(link.getAttribute("href")).toBe(expected);
});
