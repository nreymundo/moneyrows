import { screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, expect, it, vi } from "vitest";
import {
  actDialog,
  cleanupAppTest,
  clickLogout,
  emptyDash,
  emptySuggestions,
  expectAlert,
  focusWindow,
  jsonRes,
  renderApp,
  set,
} from "../test/harness.tsx";

afterEach(cleanupAppTest);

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

  await userEvent.click(screen.getByRole("link", { name: /entry/i }));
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

it.each([
  ["https://evil.example", "/auth/login?return_to=/"],
  ["/entry", "/auth/login?return_to=/entry"],
  ["/transactions", "/auth/login?return_to=/transactions"],
  ["/transactions/trash", "/auth/login?return_to=/transactions/trash"],
  ["/tokens", "/auth/login?return_to=/tokens"],
  ["/reports", "/auth/login?return_to=/reports"],
])("sanitizes retry link for %s", (returnTo, expected) => {
  renderApp(`/sign-in-failed?return_to=${encodeURIComponent(returnTo)}`);
  const link = screen.getByRole("link", { name: "Retry" });
  expect(link.getAttribute("href")).toBe(expected);
});
