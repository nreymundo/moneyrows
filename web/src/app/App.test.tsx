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
  vi.stubGlobal("fetch", fetchMock);
  for (const t of ["csrf-1", "csrf-2", "csrf-3"])
    fetchMock.mockResolvedValueOnce(Response.json({ csrf_token: t }));
  fetchMock
    .mockResolvedValueOnce(Response.json({ code: "csrf" }, { status: 403 }))
    .mockResolvedValueOnce(new Response(null, { status: 204 }));

  const clickLogout = async () => {
    await userEvent.click(screen.getByRole("button", { name: "More" }));
    await userEvent.click(await screen.findByText("Log out"));
  };

  const qc = renderApp("/entry");
  await screen.findByRole("heading", { name: "New transaction" });
  qc.setQueryData(["transactions"], [{ id: 1 }]);

  await userEvent.click(screen.getByRole("link", { name: "Dashboard" }));
  await screen.findByRole("heading", { name: "Dashboard" });

  window.dispatchEvent(new Event("focus"));
  await waitFor(() => expect(fetchMock).toHaveBeenCalledTimes(3));

  const activity = fetchMock.mock.calls.map(([r]) =>
    r.headers.get("x-moneyrows-activity"),
  );
  expect(activity).toEqual(["1", "1", null]);

  await clickLogout();
  await screen.findByRole("alert");

  await clickLogout();
  await screen.findByRole("heading", { name: "Signed out" });

  const post = fetchMock.mock.calls.find(([r]) => r.method === "POST");
  expect(post?.[0].headers.get("x-csrf-token")).toBe("csrf-3");
  expect(qc.getQueryData(["transactions"])).toBeUndefined();
});

it.each([
  ["https://evil.example", "/auth/login?return_to=/"],
  ["/entry", "/auth/login?return_to=/entry"],
])("sanitizes retry link for %s", (returnTo, expected) => {
  renderApp(`/sign-in-failed?return_to=${encodeURIComponent(returnTo)}`);
  const link = screen.getByRole("link", { name: "Retry" });
  expect(link.getAttribute("href")).toBe(expected);
});
