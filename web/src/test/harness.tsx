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
import type userEvent from "@testing-library/user-event";
import { expect, vi } from "vitest";
import { createMemoryRouter, RouterProvider } from "react-router";
import App from "../app/App.tsx";

export function cleanupAppTest() {
  vi.useRealTimers();
  cleanup();
  vi.unstubAllGlobals();
}

export function renderApp(path: string | string[] = "/") {
  if (typeof globalThis.ResizeObserver === "undefined") {
    vi.stubGlobal(
      "ResizeObserver",
      class {
        observe = () => {};
        unobserve = () => {};
        disconnect = () => {};
      },
    );
  }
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

export const groceriesCat = {
  id: "11111111-1111-4111-8111-111111111111",
  name: "Groceries",
  group: "expense",
};

export const emptySuggestions = {
  recent_counterparty_ids: [],
  counterparties: [],
  recent_category_ids: { income: [], expense: [], investment: [] },
};

export const mkMonth = (month: string, complete: boolean, ...n: number[]) => ({
  month,
  complete,
  income_cents: n[0] ?? 0,
  net_expenses_cents: n[1] ?? 0,
  savings_cents: n[2] ?? 0,
  cumulative_savings_cents: n[3] ?? 0,
});

export const emptyDash = (
  today = "2026-06-12",
  history_state = "empty",
  mtd = {},
  ytd = {},
  monthly: Record<string, unknown> = {},
) => {
  const mk = (start: string, o: Record<string, unknown>) => ({
    start_date: start,
    end_date: today,
    income_cents: 0,
    net_expenses_cents: 0,
    savings_cents: 0,
    savings_rate_bps: null,
    savings_rate_unavailable_reason: "zero_denominator",
    net_investments_cents: 0,
    net_cash_flow_cents: 0,
    ...o,
  });
  return {
    today,
    currency: "EUR",
    history_state,
    month_to_date: mk(`${today.slice(0, 7)}-01`, mtd),
    year_to_date: mk(`${today.slice(0, 4)}-01-01`, ytd),
    monthly: {
      complete_month_count: 0,
      average_income_cents: null,
      average_net_expenses_cents: null,
      months: [],
      ...monthly,
    },
  };
};

export const openCategorySheet = async (
  user: ReturnType<typeof userEvent.setup>,
) => {
  await user.click(screen.getByLabelText("Category"));
  return screen.findByRole("dialog", { name: "Select category" });
};

export const waitCategorySheetClosed = () =>
  waitFor(() =>
    expect(
      screen.queryByRole("dialog", { name: "Select category" }),
    ).toBeNull(),
  );

export async function pickCategory(
  user: ReturnType<typeof userEvent.setup>,
  name: string,
) {
  const dialog = await openCategorySheet(user);
  await user.click(within(dialog).getByRole("button", { name }));
  await waitCategorySheetClosed();
}

type User = ReturnType<typeof userEvent.setup>;
export const roleBtn = (name: string) =>
  screen.getByRole<HTMLButtonElement>("button", { name });
export const typeBtn = (name: string, root: HTMLElement = document.body) =>
  within(
    within(root).getByRole("group", { name: "Transaction type" }),
  ).getByRole<HTMLButtonElement>("button", { name });
export const jsonRes = (b: unknown, s = 200, h?: HeadersInit) =>
  Response.json(b, h ? { status: s, headers: h } : { status: s });
export const focusWindow = () => window.dispatchEvent(new Event("focus"));
export const expectAlert = async (re: RegExp) =>
  expect((await screen.findByRole("alert")).textContent).toMatch(re);
export const clickLogout = (u: User) => u.click(roleBtn("Log out"));
export const unloadPrevented = () => {
  const ev = new Event("beforeunload", { cancelable: true });
  window.dispatchEvent(ev);
  return ev.defaultPrevented;
};
export const btnIn = (el: HTMLElement, name: string) =>
  within(el).getByRole<HTMLButtonElement>("button", { name });
export const noDlg = () =>
  waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
export const actDialog = async (
  u: User,
  name: RegExp,
  btn: string,
  text?: RegExp,
) => {
  const d = await screen.findByRole("dialog", { name });
  if (text) expect(d.textContent).toMatch(text);
  await u.click(btnIn(d, btn));
  await waitFor(() =>
    expect(screen.queryByRole("dialog", { name })).toBeNull(),
  );
};
export const set = (el: Element, value: string) =>
  fireEvent.change(el, { target: { value } });
export const fillEntry = async (
  u: User,
  amt: string,
  cp: string,
  cat = "Groceries",
) => {
  set(screen.getByLabelText("Amount (EUR)"), amt);
  set(screen.getByLabelText("Merchant"), cp);
  await pickCategory(u, cat);
};

export type PostRec = Record<"key" | "csrf", string | null> & {
  body: unknown;
  aborted: boolean;
};

export function stubEntryApi(
  onPost: (req: Request, e: PostRec) => Response | Promise<Response>,
  onDashboard?: (u: URL, req: Request) => Response | Promise<Response>,
  onOther?: (
    p: string,
    req: Request,
  ) => Response | null | Promise<Response | null>,
) {
  const state = { sessionCalls: 0, expireNext: 0, logoutCalls: 0 };
  const posts: PostRec[] = [];
  vi.stubGlobal("fetch", async (req: Request) => {
    const u = new URL(req.url);
    const p = u.pathname;
    if (p === "/api/v1/session") {
      if (state.expireNext > 0) {
        state.expireNext -= 1;
        return new Response(null, { status: 401 });
      }
      return jsonRes({ csrf_token: `csrf-${++state.sessionCalls}` });
    }
    const other = await onOther?.(p, req);
    if (other) return other;
    if (p === "/api/v1/categories")
      return jsonRes({ categories: [groceriesCat] });
    if (p === "/api/v1/entry-suggestions") return jsonRes(emptySuggestions);
    if (p === "/api/v1/dashboard")
      return onDashboard ? onDashboard(u, req) : jsonRes(emptyDash());
    if (p === "/api/v1/transactions" && req.method === "GET")
      return jsonRes({
        transactions: [],
        page: 1,
        page_size: 8,
        total_count: 0,
      });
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

export const sampleTx1 = {
  id: "11111111-1111-4111-8111-111111111111",
  type: "expense" as const,
  amount_cents: 4250,
  currency: "EUR" as const,
  transaction_date: "1999-12-31",
  counterparty_id: "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa",
  counterparty_name: "Corner Market",
  category_id: "22222222-2222-4222-8222-222222222222",
  category_name: "Old Groceries",
  category_group: "expense" as const,
  category_archived: true,
  notes: "Receipt #42",
  etag: '"2"',
  created_at: new Date(2026, 0, 15, 23, 30, 0).toISOString(),
  updated_at: new Date(2026, 0, 16, 8, 5, 0).toISOString(),
};
