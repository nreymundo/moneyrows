import { screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, expect, it, vi } from "vitest";
import {
  formatEurCents,
  formatRateBps,
  localTodayISO,
  msUntilNextLocalMidnight,
} from "../../shared/formatting/format.ts";
import {
  cleanupAppTest,
  emptyDash,
  expectAlert,
  fillEntry,
  focusWindow,
  jsonRes,
  renderApp,
  roleBtn,
  stubEntryApi,
} from "../../test/harness.tsx";

afterEach(cleanupAppTest);

it("dashboard: exact formatting, states, overflow, return and local midnight refresh, privacy and invalidation", async () => {
  expect([
    formatEurCents(-0),
    formatRateBps(9_007_199_254_740_991),
    formatRateBps(-1),
  ]).toEqual(["€0.00", "90,071,992,547,409.91%", "-0.01%"]);
  const startClock = new Date(2026, 5, 12, 23, 55, 0, 0);
  expect([
    localTodayISO(startClock),
    msUntilNextLocalMidnight(startClock),
  ]).toEqual(["2026-06-12", 300_000]);

  vi.useFakeTimers({ shouldAdvanceTime: true });
  vi.setSystemTime(startClock);
  const user = userEvent.setup();
  const dashCalls: string[] = [];
  const worked = {
    income_cents: 500_000,
    net_expenses_cents: 200_000,
    savings_cents: 300_000,
    savings_rate_bps: 6_000,
    savings_rate_unavailable_reason: undefined,
    net_investments_cents: 200_000,
    net_cash_flow_cents: 100_000,
  };
  let dashResponse: (req: Request) => Response | Promise<Response> = () =>
    jsonRes(
      emptyDash(
        "2026-06-12",
        "active",
        {
          income_cents: 10_000,
          net_expenses_cents: 25_000,
          savings_cents: -15_000,
          savings_rate_bps: -15_000,
          savings_rate_unavailable_reason: undefined,
          net_investments_cents: -1,
          net_cash_flow_cents: -14_999,
        },
        {
          income_cents: 9_999,
          net_expenses_cents: -9_007_199_254_730_992,
          savings_cents: 9_007_199_254_740_991,
          savings_rate_unavailable_reason: "overflow",
          net_investments_cents: -9_007_199_254_740_991,
          net_cash_flow_cents: 0,
        },
      ),
    );
  stubEntryApi(
    () => jsonRes({ id: "12345678-1234-4123-8123-123456789012" }, 201),
    (u, req) => {
      dashCalls.push(u.search);
      return dashResponse(req);
    },
  );

  const { qc, router } = renderApp("/?period=last_year&category_id=abc");
  await screen.findByRole("heading", { name: "Month to date" });
  expect(dashCalls).toEqual(["?today=2026-06-12"]);
  expect(screen.getAllByText("12/06/2026")).toHaveLength(3);
  expect(screen.getByText("-€150.00")).toBeTruthy();
  expect(screen.getByText("-€0.01")).toBeTruthy();
  expect(screen.getByText("-150.00%")).toBeTruthy();
  expect(screen.getByText("€0.00")).toBeTruthy();
  expect(screen.getByText("€90,071,992,547,409.91")).toBeTruthy();
  expect(screen.getByText("-€90,071,992,547,409.91")).toBeTruthy();
  expect(screen.getByText("—")).toBeTruthy();
  expect(screen.getByText(/percentage exceeds supported limit/i)).toBeTruthy();
  expect(screen.queryByRole("alert")).toBeNull();

  dashResponse = () => jsonRes(emptyDash("2026-06-12", "future_only"));
  vi.setSystemTime(new Date(2026, 5, 12, 23, 59, 55, 0));
  focusWindow();
  await screen.findByText(/only future-dated transactions/i);
  expect(dashCalls).toHaveLength(2);

  dashResponse = () => jsonRes(emptyDash("2026-06-13", "empty"));
  await vi.advanceTimersByTimeAsync(5_500);
  await screen.findByText(/no active transactions recorded yet/i);
  expect(dashCalls.at(-1)).toBe("?today=2026-06-13");

  dashResponse = () =>
    jsonRes(
      emptyDash(
        "2026-06-13",
        "active",
        {},
        {
          income_cents: 100,
          net_expenses_cents: 100,
          savings_cents: 0,
          savings_rate_bps: 0,
          savings_rate_unavailable_reason: undefined,
        },
      ),
    );
  focusWindow();
  await screen.findByText(/no income in this period/i);
  expect(screen.getByText("0.00%")).toBeTruthy();

  dashResponse = () => jsonRes({ code: "monetary_overflow" }, 422);
  focusWindow();
  await expectAlert(/precision limit/i);
  expect(screen.queryByRole("heading", { name: "Month to date" })).toBeNull();
  expect(screen.queryByText("0.00%")).toBeNull();

  const beforeNonRoot = dashCalls.length;
  await router.navigate("/other");
  await screen.findByRole("link", { name: "Entry" });
  expect(dashCalls).toHaveLength(beforeNonRoot);
  expect(screen.queryByRole("heading", { name: "Month to date" })).toBeNull();

  const stale = { income_cents: 99_900, savings_cents: 99_900 };
  const holdStale = () => {
    let release: (() => void) | undefined;
    dashResponse = (req) =>
      new Promise<Response>((res, rej) => {
        req.signal.addEventListener("abort", () =>
          rej(new DOMException("Aborted", "AbortError")),
        );
        release = () =>
          res(jsonRes(emptyDash("2026-06-13", "active", stale, stale)));
      });
    return () => release;
  };

  qc.removeQueries({ queryKey: ["dashboard"] });
  const releaseInit = holdStale();
  await user.click(screen.getByRole("link", { name: "Dashboard" }));
  await waitFor(() => expect(releaseInit()).toBeDefined());
  const postFocus = { income_cents: 250_000, savings_cents: 250_000 };
  dashResponse = () =>
    jsonRes(emptyDash("2026-06-13", "active", postFocus, postFocus));
  focusWindow();
  releaseInit()?.();
  await screen.findAllByText("€2,500.00");
  expect(screen.queryByText("€999.00")).toBeNull();

  const releaseNav = holdStale();
  focusWindow();
  await waitFor(() => expect(releaseNav()).toBeDefined());

  dashResponse = () =>
    jsonRes(emptyDash("2026-06-13", "active", worked, worked));
  const beforeEntry = dashCalls.length;
  await user.click(screen.getByRole("link", { name: "Entry" }));
  await screen.findByLabelText("Amount (EUR)");
  expect(dashCalls).toHaveLength(beforeEntry);
  await fillEntry(user, "20", "Bakery");
  await user.click(roleBtn("Save transaction"));
  await screen.findByRole("status");
  expect(dashCalls).toHaveLength(beforeEntry);
  expect(qc.getQueryState(["dashboard", "2026-06-13"])?.isInvalidated).toBe(
    true,
  );

  await user.click(screen.getByRole("link", { name: "Dashboard" }));
  releaseNav()?.();
  await screen.findAllByText("€3,000.00");
  expect(screen.queryByText("€999.00")).toBeNull();
  expect(screen.getAllByText("€1,000.00")).toHaveLength(2);
  expect(screen.getAllByText("60.00%")).toHaveLength(2);
});
