import { fireEvent, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, expect, it, vi } from "vitest";
import type { components } from "../../api/generated/types.ts";
import * as h from "../../test/harness.tsx";
import { pendingReport } from "./ReportsPage.tsx";

type Report = components["schemas"]["PeriodReport"];
type MK = keyof Omit<Report["averages"], "complete_month_count">;
const m7 = <T,>(...v: T[]) =>
  Object.fromEntries(
    "income gross_expenses refunds net_expenses savings net_investments net_cash_flow"
      .split(" ")
      .map((s, i) => [`${s}_cents`, v[i]]),
  ) as Record<MK, T>;
const NO_AVG = {
  complete_month_count: 0,
  ...m7<number | null>(...Array<null>(7).fill(null)),
};
const rep = (o: Partial<Report> = {}) =>
  h.jsonRes({
    today: "2026-07-10",
    currency: "EUR",
    categories: [],
    period: "year_to_date",
    state: "active",
    start_date: "2026-03-17",
    end_date: "2026-04-30",
    totals: {
      ...m7(103_000, 33_001, 2_500, 30_501, 72_499, 11_500, 60_999),
      savings_rate_bps: 7_039,
      net_expenses_rate_bps: 2_961,
    },
    averages: {
      complete_month_count: 1,
      ...m7(3_000, 3_001, 2_500, 501, 2_499, 1_500, 999),
    },
    months: [
      h.mkMonth("2026-03", false, 100_000, 30_000, 70_000, 70_000),
      h.mkMonth("2026-04", true, 3_000, 501, 2_499, 72_499),
    ],
    ...(o.state && o.state !== "active"
      ? { start_date: null, end_date: null, averages: NO_AVG, months: [] }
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
    rep({ today: u.searchParams.get("today") ?? "2026-07-10" });
  const onRep = (p: string, r: Request) =>
    p === "/api/v1/reports"
      ? (calls.push(new URL(r.url).search), reply(new URL(r.url)))
      : null;
  h.stubEntryApi(() => h.jsonRes({}, 201), undefined, onRep);
  const bm = "?period=custom&start_date=2026-01-01&end_date=2026-04-30";
  const pend = () => sessionStorage.getItem("moneyrows.pending_report");
  pendingReport(`${bm}&extra=ignored`);
  const { qc, router } = h.renderApp("/reports");
  const tbl = await screen.findByRole("table", { name: /period totals/i });
  const sel = () =>
    screen.getByLabelText<HTMLSelectElement>("Reporting period");
  const sIn = () => screen.getByLabelText<HTMLInputElement>("Start date");
  const eIn = () => screen.getByLabelText<HTMLInputElement>("End date");
  const opts = [...sel().options].map((o) => o.value).join(",");
  expect([router.state.location.search, ...calls, pend(), opts]).toEqual([
    bm,
    `?today=2026-07-10&${bm.slice(1)}`,
    null,
    "this_month,last_month,last_3_months,last_6_months,last_12_months,year_to_date,last_year,all_time,custom",
  ]);
  expect(tbl.textContent).toMatch(
    /Income.*€1,030\.00.*€30\.00.*Gross expenses.*€330\.01.*€30\.01.*Refunds.*€25\.00.*€25\.00.*Net expenses.*€305\.01.*€5\.01.*Savings.*€724\.99.*€24\.99.*Net investments.*€115\.00.*€15\.00.*Net cash flow.*€609\.99.*€9\.99/s,
  );
  for (const m of [/as of/i, "70.39%", "29.61%", /averages use 1 complete/i])
    expect(screen.getByText(m)).toBeTruthy();
  h.set(sIn(), "bad");
  fireEvent.blur(sIn());
  await screen.findByText(/1900–2100/i);
  await user.click(h.roleBtn("Apply"));
  expect(sIn()).toBe(document.activeElement);
  h.set(sIn(), "30/06/2026");
  h.set(eIn(), "01/01/2026");
  fireEvent.blur(eIn());
  await screen.findByText(/end date must be on or after start date/i);
  await user.click(h.roleBtn("Apply"));
  expect(eIn()).toBe(document.activeElement);
  const to = (p: string) => router.navigate(p);
  await to("/reports?period=custom&start_date=bad&end_date=2026-04-30");
  await screen.findByText(/enter valid inclusive start and end dates/i);
  expect(calls).toHaveLength(1);
  reply = () => rep({ state: "no_overlap" });
  await user.selectOptions(sel(), "last_year");
  await screen.findByText(/fall within the selected period/i);
  expect(sel()).toBe(document.activeElement);
  await user.selectOptions(sel(), "custom");
  h.set(sIn(), "02/02/2026");
  await router.navigate(-1);
  await screen.findByText(/enter valid inclusive start and end dates/i);
  await router.navigate(1);
  await screen.findByText(/fall within the selected period/i);
  expect(sel().value).toBe("last_year");
  const big = 9_006_298_534_815_517;
  reply = () =>
    rep({
      period: "last_year",
      totals: {
        ...m7(9_999, 0, big, -big, big + 9_999, 0, big + 9_999),
        savings_rate_bps: null,
        savings_rate_unavailable_reason: "overflow",
        net_expenses_rate_bps: -9_007_199_254_740_991,
      },
      averages: NO_AVG,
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
  await user.click(screen.getByRole("link", { name: "Reports" }));
  await h.expectAlert(/precision limit/i);
  expect(calls.at(-1)).toBe("?today=2026-07-11&period=year_to_date");
  const n = calls.length;
  await user.click(screen.getByRole("link", { name: /entry/i }));
  await screen.findByLabelText("Amount (EUR)");
  expect(calls).toHaveLength(n);
  reply = () => new Response(null, { status: 401 });
  await to("/reports?period=last_3_months");
  await waitFor(() => expect(pend()).toContain("?period=last_3_months"));
  const key = ["reports", "2026-07-11", "last_3_months", "", "", ""];
  expect(qc.getQueryData(key)).toBeUndefined();
});
