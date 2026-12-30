import { render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, expect, it, vi } from "vitest";
import {
  formatEurCents,
  formatRateBps,
  localTodayISO,
  msUntilNextLocalMidnight,
} from "../../shared/formatting/format.ts";
import { MonthlyTooltip } from "./DashboardPage.tsx";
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
  expect(screen.getByRole("status").textContent).toMatch(
    /0 complete months.*Income —.*Net expenses —/s,
  );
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
  const mk = (month: string, complete: boolean, ...n: number[]) => ({
    month,
    complete,
    income_cents: n[0] ?? 0,
    net_expenses_cents: n[1] ?? 0,
    savings_cents: n[2] ?? 0,
    cumulative_savings_cents: n[3] ?? 0,
  });
  const lim = 9_007_199_254_740_991;
  dashResponse = () =>
    jsonRes(
      emptyDash(
        "2026-06-12",
        "active",
        {},
        { start_date: "2026-03-17", savings_cents: 29_901 },
        {
          complete_month_count: 2,
          average_income_cents: 50_000,
          average_net_expenses_cents: -1_001,
          months: [
            mk("2026-03", false, 100_000, 80_000, 20_000, 20_000),
            mk("2026-04", true, 100_000, -2_001, 102_001, 122_001),
            mk("2026-05", true, 0, 0, 0, 122_001),
            mk("2026-06", false, 0, 92_100, -92_100, 29_901),
          ],
        },
      ),
    );
  focusWindow();
  const sec = async (name: string) =>
    (await screen.findByRole("heading", { name })).closest("section")!;
  const ieSec = await sec("Monthly income vs net expenses");
  const cumSec = await sec("Cumulative savings");
  expect(ieSec.textContent).toMatch(
    /2 complete months.*€500\.00.*-€10\.01.*Dashed line.*Incomplete month/s,
  );
  expect(cumSec.textContent).toMatch(
    /Starts at €0\.00 on 17\/03\/2026.*without an average line/i,
  );
  for (const [s, re] of [
    [ieSec, /Mar 2026.*Incomplete.*Apr 2026.*-€20\.01.*May 2026.*€0\.00/s],
    [cumSec, /€1,220\.01.*-€921\.00.*€299\.01/s],
  ] as const) {
    await user.click(within(s).getByRole("button", { name: /data table/i }));
    expect(within(s).getByRole("table").textContent).toMatch(re);
  }
  expect(within(ieSec).getByRole("table").textContent).not.toMatch(
    /Jan 2026|Feb 2026/,
  );
  const tip = render(
    <>
      <MonthlyTooltip
        active
        kind="ie"
        startDate="2026-03-17"
        payload={[{ payload: { raw: mk("2026-04", false, lim, -lim, 0, 0) } }]}
      />
      <MonthlyTooltip
        active
        kind="sav"
        startDate="2026-03-17"
        payload={[{ payload: { raw: mk("2026-04", true, 0, 0, -2_001, 0) } }]}
      />
      <MonthlyTooltip
        active
        kind="cum"
        startDate="2026-03-17"
        payload={[{ payload: { start: true } }]}
      />
    </>,
  );
  expect(tip.container.textContent).toMatch(
    /Apr 2026 · Incomplete.*€90,071,992,547,409\.91.*-€90,071,992,547,409\.91.*Apr 2026 · Complete.*-€20\.01.*Start \(17\/03\/2026\).*€0\.00/s,
  );

  dashResponse = () =>
    jsonRes(
      emptyDash(
        "2026-01-15",
        "active",
        {},
        { start_date: "2026-01-01" },
        {
          months: [mk("2026-01", false, 0, 1_500, -1_500, -1_500)],
        },
      ),
    );
  focusWindow();
  await within(ieSec).findByText(/average lines omitted/i);
  expect(ieSec.textContent).toMatch(/0 complete months.*—.*—/s);
  expect(within(ieSec).getByRole("table").textContent).toMatch(/Jan 2026/);
});
