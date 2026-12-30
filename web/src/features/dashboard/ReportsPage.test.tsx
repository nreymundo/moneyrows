import { screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, expect, it, vi } from "vitest";
import type { components } from "../../api/generated/types.ts";
import * as h from "../../test/harness.tsx";
import { pendingReport } from "./ReportsPage.tsx";

type Report = components["schemas"]["PeriodReport"];
type MK = keyof Omit<Report["averages"], "complete_month_count">;
const m7 = <T,>(v: readonly [T, T, T, T, T, T, T]) =>
  Object.fromEntries(
    "income gross_expenses refunds net_expenses savings net_investments net_cash_flow"
      .split(" ")
      .map((s, i) => [`${s}_cents`, v[i]]),
  ) as Record<MK, T>;
const N7 = m7<number | null>([null, null, null, null, null, null, null]);
const mkM = (
  m: string,
  c: boolean,
  i: number,
  e: number,
  s: number,
  u: number,
) => ({
  month: m,
  complete: c,
  income_cents: i,
  net_expenses_cents: e,
  savings_cents: s,
  cumulative_savings_cents: u,
});
const BASE: Report = {
  today: "2026-07-10",
  currency: "EUR",
  period: "year_to_date",
  state: "active",
  start_date: "2026-03-17",
  end_date: "2026-04-30",
  totals: {
    ...m7([103_000, 33_001, 2_500, 30_501, 72_499, 11_500, 60_999]),
    savings_rate_bps: 7_039,
    net_expenses_rate_bps: 2_961,
  },
  averages: {
    complete_month_count: 1,
    ...m7([3_000, 3_001, 2_500, 501, 2_499, 1_500, 999]),
  },
  months: [
    mkM("2026-03", false, 100_000, 30_000, 70_000, 70_000),
    mkM("2026-04", true, 3_000, 501, 2_499, 72_499),
  ],
};
const rep = (o: Partial<Report> = {}) =>
  h.jsonRes({
    ...BASE,
    ...(o.state && o.state !== "active"
      ? {
          start_date: null,
          end_date: null,
          averages: { complete_month_count: 0, ...N7 },
          months: [],
        }
      : {}),
    ...o,
  });

afterEach(() => {
  pendingReport("");
  h.cleanupAppTest();
});
it("reports: periods, bookmark, invalid input, overflow, midnight, expiry and privacy", async () => {
  vi.useFakeTimers({ shouldAdvanceTime: true });
  vi.setSystemTime(new Date(2026, 6, 10, 23, 55, 0, 0));
  const user = userEvent.setup();
  const calls: string[] = [];
  let reply: (u: URL) => Response = (u) =>
    rep({
      today: u.searchParams.get("today") ?? "2026-07-10",
      period:
        (u.searchParams.get("period") as Report["period"] | null) ??
        "year_to_date",
    });
  h.stubEntryApi(
    () => h.jsonRes({ id: "12345678-1234-4123-8123-123456789012" }, 201),
    undefined,
    (p, r) =>
      p === "/api/v1/reports"
        ? (calls.push(new URL(r.url).search), reply(new URL(r.url)))
        : null,
  );
  const bm = "?period=custom&start_date=2026-01-01&end_date=2026-04-30";
  pendingReport(`${bm}&extra=ignored`);
  const { qc, router } = h.renderApp("/reports");
  const tbl = await screen.findByRole("table", { name: /period totals/i });
  expect(router.state.location.search).toBe(bm);
  expect(calls).toEqual([`?today=2026-07-10&${bm.slice(1)}`]);
  expect(window.sessionStorage.getItem("moneyrows.pending_report")).toBeNull();
  const sel = screen.getByLabelText<HTMLSelectElement>("Reporting period");
  expect([...sel.options].map((o) => o.value).join(",")).toBe(
    "this_month,last_month,last_3_months,last_6_months,last_12_months,year_to_date,last_year,all_time,custom",
  );
  expect(tbl.textContent).toMatch(
    /Income.*€1,030\.00.*€30\.00.*Gross expenses.*€330\.01.*€30\.01.*Refunds.*€25\.00.*€25\.00.*Net expenses.*€305\.01.*€5\.01.*Savings.*€724\.99.*€24\.99.*Net investments.*€115\.00.*€15\.00.*Net cash flow.*€609\.99.*€9\.99/s,
  );
  for (const m of [
    /as of/i,
    "70.39%",
    "29.61%",
    /averages use 1 complete month/i,
  ])
    expect(screen.getByText(m)).toBeTruthy();
  h.set(screen.getByLabelText("Start date"), "30/06/2026");
  h.set(screen.getByLabelText("End date"), "01/01/2026");
  await user.click(h.roleBtn("Apply"));
  await screen.findByText(/end date must be on or after start date/i);
  await router.navigate(
    "/reports?period=custom&start_date=bad&end_date=2026-04-30",
  );
  await screen.findByText(/enter valid inclusive start and end dates/i);
  expect(calls).toHaveLength(1);
  reply = () => rep({ state: "no_overlap" });
  await user.selectOptions(sel, "last_year");
  await screen.findByText(/fall within the selected period/i);
  const big = 9_006_298_534_815_517;
  reply = () =>
    rep({
      period: "last_year",
      totals: {
        ...m7([9_999, 0, big, -big, big + 9_999, 0, big + 9_999]),
        savings_rate_bps: null,
        savings_rate_unavailable_reason: "overflow",
        net_expenses_rate_bps: -9_007_199_254_740_991,
      },
      averages: { complete_month_count: 0, ...N7 },
    });
  vi.setSystemTime(new Date(2026, 6, 10, 23, 59, 55, 0));
  h.focusWindow();
  await screen.findByText("€99.99");
  expect(screen.getByText(/exceeds supported limit/i)).toBeTruthy();
  expect(screen.getAllByText("—").length).toBeGreaterThanOrEqual(8);
  reply = (u) =>
    rep({ today: u.searchParams.get("today") ?? "2026-07-11", state: "empty" });
  await vi.advanceTimersByTimeAsync(5_500);
  await screen.findByText(/no active transactions recorded yet/i);
  expect(calls.at(-1)).toBe("?today=2026-07-11&period=last_year");
  reply = () => h.jsonRes({ code: "monetary_overflow" }, 422);
  h.focusWindow();
  await h.expectAlert(/precision limit/i);
  const n = calls.length;
  await user.click(screen.getByRole("link", { name: "Entry" }));
  await screen.findByLabelText("Amount (EUR)");
  expect(calls).toHaveLength(n);
  reply = () => new Response(null, { status: 401 });
  await router.navigate("/reports?period=last_3_months");
  await waitFor(() =>
    expect(window.sessionStorage.getItem("moneyrows.pending_report")).toContain(
      "?period=last_3_months",
    ),
  );
  expect(
    qc.getQueryData(["reports", "2026-07-11", "last_3_months", "", ""]),
  ).toBeUndefined();
});
