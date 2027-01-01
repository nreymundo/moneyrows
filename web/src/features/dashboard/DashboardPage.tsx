import {
  BarChart,
  LineChart,
  type ChartReferenceLineProps,
} from "@mantine/charts";
import { Box, Button, Group, Stack } from "@mantine/core";
import { IconTrendingDown, IconTrendingUp } from "@tabler/icons-react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { useEffect, useState } from "react";
import { Link } from "react-router";
import { api } from "../../api/client.ts";
import type { components } from "../../api/generated/types.ts";
import { Badge } from "../../components/ui.tsx";
import {
  formatAxisEurCents,
  formatAxisTick,
  formatCalendarDate,
  formatEurCents,
  formatOptionalEurCents,
  formatRateBps,
  formatYearMonth,
  localTodayISO,
  msUntilNextLocalMidnight,
} from "../../shared/formatting/format.ts";
import {
  TxAmount,
  TxCategoryBadge,
  TxTypeBadge,
} from "../../shared/transactions.tsx";

type S = components["schemas"];
type Period = S["DashboardPeriodSummary"];
type MonthPoint = S["DashboardMonth"];
type TooltipRow = {
  payload?: { raw?: MonthPoint; start?: boolean; cat?: number };
};
type ChartKind = "ie" | "sav" | "cum" | "cat";

export const completeCount = (n: number) =>
  `${n} complete ${n === 1 ? "month" : "months"}`;
const avgSummary = (ms: S["DashboardMonthlySeries"]) =>
  `Complete-month averages (${completeCount(ms.complete_month_count)}): Income ${formatOptionalEurCents(ms.average_income_cents)} · Net expenses ${formatOptionalEurCents(ms.average_net_expenses_cents)}`;
const yDomain = (vals: number[]): [number, number] => {
  const lo = Math.min(0, ...vals),
    hi = Math.max(0, ...vals);
  return lo === hi ? [0, 100] : [lo, hi];
};

export function MonthlyTooltip(p: {
  active?: boolean | undefined;
  payload?: readonly unknown[] | undefined;
  kind: ChartKind;
  startDate: string;
}) {
  const row = p.active
    ? (p.payload?.[0] as TooltipRow | undefined)?.payload
    : undefined;
  if (!row || (!row.start && !row.raw)) return null;
  const m = row.raw;
  const rows: Array<[string, number]> = !m
    ? [["Cumulative savings", 0]]
    : row.cat !== undefined && p.kind === "cat"
      ? [["Category amount", row.cat]]
      : p.kind === "ie"
        ? [
            ["Income", m.income_cents],
            ["Net expenses", m.net_expenses_cents],
          ]
        : p.kind === "sav"
          ? [["Monthly savings", m.savings_cents]]
          : [
              ["Monthly savings", m.savings_cents],
              ["Cumulative savings", m.cumulative_savings_cents],
            ];
  return (
    <div className="dash-tooltip">
      <p className="dash-val">
        {m
          ? `${formatYearMonth(m.month)} · ${m.complete ? "Complete" : "Incomplete"}`
          : `Start (${formatCalendarDate(p.startDate)})`}
      </p>
      {rows.map(([k, v]) => (
        <p key={k}>{`${k}: ${formatEurCents(v)}`}</p>
      ))}
    </div>
  );
}

function MonthTable(p: {
  id: string;
  caption: string;
  cols: string[];
  months: MonthPoint[];
  vals: (m: MonthPoint, i: number) => (number | string)[];
  foot?: [string, ...string[]];
}) {
  return (
    <Box
      className="dash-table-wrap"
      id={p.id}
      role="region"
      aria-label={p.caption}
      tabIndex={0}
    >
      <table className="tx-table">
        <caption>{p.caption}</caption>
        <thead>
          <tr>
            {["Month", "Status", ...p.cols].map((h) => (
              <th key={h} scope="col">
                {h}
              </th>
            ))}
          </tr>
        </thead>
        <tbody>
          {p.months.map((m, index) => {
            const vals = p.vals(m, index);
            return (
              <tr key={m.month}>
                <th scope="row">{formatYearMonth(m.month)}</th>
                <td>
                  {m.complete ? (
                    "Complete"
                  ) : (
                    <Badge variant="secondary">Incomplete</Badge>
                  )}
                </td>
                {vals.map((v, i) => (
                  <td key={p.cols[i]} className="tx-nowrap dash-val">
                    {typeof v === "number" ? formatEurCents(v) : v}
                  </td>
                ))}
              </tr>
            );
          })}
        </tbody>
        {p.foot && (
          <tfoot>
            <tr>
              <th scope="row" colSpan={2}>
                {p.foot[0]}
              </th>
              {p.foot.slice(1).map((v, i) => (
                <td key={p.cols[i]} className="tx-nowrap dash-val">
                  {v}
                </td>
              ))}
            </tr>
          </tfoot>
        )}
      </table>
    </Box>
  );
}

export function DashboardCharts(p: {
  monthly: S["DashboardMonthlySeries"];
  startDate: string;
  endDate: string;
  isPhone: boolean;
  avgSavings?: number | null;
  category?:
    { label: string; expense: boolean; trend: S["CategoryTrend"] } | undefined;
  scopeLabel?: string;
}) {
  const [open, setOpen] = useState({
    ie: false,
    sav: false,
    cum: false,
    cat: false,
  });
  const { monthly: ms, startDate, endDate, isPhone } = p;
  const scope = p.scopeLabel ?? "Year-to-date";
  if (!ms.months.length) return null;
  const incomplete = ms.months.some((m) => !m.complete);
  const count = completeCount(ms.complete_month_count);
  const yWidth = isPhone ? 68 : 88;
  const shared = {
    h: isPhone ? 240 : 280,
    dataKey: "label",
    withLegend: true,
    textColor: "var(--muted-foreground)",
    valueFormatter: formatAxisEurCents,
    tooltipAnimationDuration: 0,
  };
  const yAxis = (vals: number[]) => ({
    domain: yDomain(vals),
    width: yWidth,
    tickFormatter: formatAxisTick,
  });
  const tip = (kind: ChartKind) => ({
    content: (tp: { active?: boolean; payload?: readonly unknown[] }) => (
      <MonthlyTooltip {...tp} kind={kind} startDate={startDate} />
    ),
  });
  const refLines = (
    items: ReadonlyArray<readonly [number | null | undefined, string, string]>,
  ): ChartReferenceLineProps[] =>
    items.flatMap(([y, color, strokeDasharray]) =>
      y == null ? [] : [{ y, color, strokeDasharray, strokeWidth: 2 }],
    );
  const avgLines = refLines([
    [ms.average_income_cents, "teal.8", "6 3"],
    [ms.average_net_expenses_cents, "orange.8", "2 2"],
  ]);
  const rows = ms.months.map((m, i) => ({
    label: `${formatYearMonth(m.month)}${m.complete ? "" : "*"}`,
    inc: m.income_cents,
    exp: m.net_expenses_cents,
    sav: m.savings_cents,
    cat: p.category?.trend.months[i].amount_cents,
    cum: m.cumulative_savings_cents,
    raw: m,
  }));
  const ieVals = [
    ...ms.months.flatMap((m) => [m.income_cents, m.net_expenses_cents]),
    ms.average_income_cents ?? 0,
    ms.average_net_expenses_cents ?? 0,
  ];
  const fmtStart = formatCalendarDate(startDate);
  const zeroLine = { y: 0, color: "gray.5" };
  const toggleBtn = (k: ChartKind) => (
    <Button
      type="button"
      variant="default"
      aria-expanded={open[k]}
      aria-controls={`dash-${k}-table`}
      onClick={() => setOpen((o) => ({ ...o, [k]: !o[k] }))}
    >
      {open[k] ? "Hide data table" : "Show data table"}
    </Button>
  );
  const signedChart = (k: "sav" | "cat", average: number | null) => {
    const category = k === "cat" ? p.category : undefined;
    const total = category?.trend.total;
    const label = category
      ? category.expense
        ? "Net expenses"
        : "Income"
      : "Monthly savings";
    const title = category ? `Category activity: ${category.label}` : label;
    const avg = formatOptionalEurCents(average);
    const values = rows.map((r) => r[k] ?? 0);
    const cols = category?.expense
      ? [label, "Gross expenses", "Expense count", "Refunds", "Refund count"]
      : [label];
    return (
      <section className="dash-card" aria-labelledby={`dash-monthly-${k}`}>
        <Group justify="space-between" align="flex-start" gap="sm" mb="sm">
          <div style={{ minWidth: 0, overflowWrap: "anywhere" }}>
            <h2 id={`dash-monthly-${k}`}>{title}</h2>
            <p className="dash-range">
              {`${fmtStart} – ${formatCalendarDate(endDate)} · ${total ? `Total: ${formatEurCents(total.amount_cents)} · ` : ""}Complete-month average (${count}): ${avg}`}
            </p>
            {category?.expense && total && (
              <p className="dash-range">{`Gross expenses: ${formatEurCents(total.gross_expenses_cents)} (${total.expense_count}) · Refunds: ${formatEurCents(total.refunds_cents)} (${total.refund_count})`}</p>
            )}
            <p className="dash-note">
              {`Bars above zero: positive ${label.toLowerCase()} · Bars below zero: negative ${label.toLowerCase()}. ${average !== null ? `Dashed line: ${label.toLowerCase()} average.` : "No complete elapsed months qualify; average line omitted."}${incomplete ? " * Incomplete month." : ""}`}
            </p>
          </div>
          {toggleBtn(k)}
        </Group>
        <div className="dash-chart-box">
          <BarChart
            {...shared}
            data={rows}
            series={[{ name: k, label, color: "blue.8" }]}
            yAxisProps={yAxis(values.concat(average ?? 0))}
            barProps={{ isAnimationActive: false }}
            tooltipProps={tip(k)}
            referenceLines={[
              zeroLine,
              ...refLines([[average, "indigo.8", "6 3"]]),
            ]}
          />
        </div>
        {open[k] && (
          <MonthTable
            id={`dash-${k}-table`}
            caption={
              category
                ? `Monthly ${label.toLowerCase()}: ${category.label}`
                : `${scope} monthly savings`
            }
            cols={cols}
            months={ms.months}
            vals={(_, i) => {
              const m = category?.trend.months[i];
              return category?.expense && m
                ? [
                    m.amount_cents,
                    m.gross_expenses_cents,
                    String(m.expense_count),
                    m.refunds_cents,
                    String(m.refund_count),
                  ]
                : [values[i]];
            }}
            foot={[`Complete-month average (${count})`, avg]}
          />
        )}
      </section>
    );
  };
  return (
    <Stack gap="md">
      {p.category && signedChart("cat", p.category.trend.average_cents)}
      <section className="dash-card" aria-labelledby="dash-monthly-ie">
        <Group justify="space-between" align="flex-start" gap="sm" mb="sm">
          <div>
            <h2 id="dash-monthly-ie">Monthly income vs net expenses</h2>
            <p className="dash-range">
              {`${fmtStart} – ${formatCalendarDate(endDate)} · ${avgSummary(ms)}`}
            </p>
            <p className="dash-note">
              {`Left bar: Income · Right bar: Net expenses. ${avgLines.length ? "Dashed line: income average · Dotted line: net expenses average." : "No complete elapsed months qualify; average lines omitted."}${incomplete ? " * Incomplete month." : ""}`}
            </p>
          </div>
          {toggleBtn("ie")}
        </Group>
        <div className="dash-chart-box">
          <BarChart
            {...shared}
            data={rows}
            series={[
              { name: "inc", label: "Income", color: "teal.8" },
              { name: "exp", label: "Net expenses", color: "orange.8" },
            ]}
            yAxisProps={yAxis(ieVals)}
            barProps={{ isAnimationActive: false }}
            tooltipProps={tip("ie")}
            referenceLines={[zeroLine, ...avgLines]}
          />
        </div>
        {open.ie && (
          <MonthTable
            id="dash-ie-table"
            caption={`${scope} monthly income and net expenses`}
            cols={["Income", "Net expenses"]}
            months={ms.months}
            vals={(m) => [m.income_cents, m.net_expenses_cents]}
            foot={[
              `Complete-month average (${count})`,
              formatOptionalEurCents(ms.average_income_cents),
              formatOptionalEurCents(ms.average_net_expenses_cents),
            ]}
          />
        )}
      </section>
      {p.avgSavings !== undefined && signedChart("sav", p.avgSavings)}
      <section className="dash-card" aria-labelledby="dash-monthly-cum">
        <Group justify="space-between" align="flex-start" gap="sm" mb="sm">
          <div>
            <h2 id="dash-monthly-cum">Cumulative savings</h2>
            <p className="dash-range">
              {`Starts at ${formatEurCents(0)} on ${fmtStart} · Running ${scope.toLowerCase()} total without an average line.`}
            </p>
            {incomplete && <p className="dash-note">* Incomplete month.</p>}
          </div>
          {toggleBtn("cum")}
        </Group>
        <div className="dash-chart-box">
          <LineChart
            {...shared}
            data={[{ label: "Start", cum: 0, start: true }, ...rows]}
            series={[
              { name: "cum", label: "Cumulative savings", color: "blue.8" },
            ]}
            curveType="linear"
            withDots
            dotProps={{ r: 4 }}
            xAxisProps={{ padding: { left: 12, right: 16 } }}
            yAxisProps={yAxis(ms.months.map((m) => m.cumulative_savings_cents))}
            lineProps={{ isAnimationActive: false }}
            tooltipProps={tip("cum")}
            referenceLines={[zeroLine]}
          />
        </div>
        {open.cum && (
          <MonthTable
            id="dash-cum-table"
            caption={`${scope} cumulative savings starting at ${formatEurCents(0)} on ${fmtStart}`}
            cols={["Monthly savings", "Cumulative savings"]}
            months={ms.months}
            vals={(m) => [m.savings_cents, m.cumulative_savings_cents]}
          />
        )}
      </section>
    </Stack>
  );
}

export const OVERFLOW_MSG =
  "Financial totals exceed the supported precision limit (±€90,071,992,547,409.91) and cannot be displayed accurately.";
export const RATE_REASON: Record<S["RateUnavailableReason"], string> = {
  zero_denominator: "Unavailable: no income in this period.",
  overflow: "Unavailable: percentage exceeds supported limit.",
};

function PeriodCard({
  id,
  title,
  period,
}: {
  id: string;
  title: string;
  period: Period;
}) {
  const reason =
    period.savings_rate_bps === null && period.savings_rate_unavailable_reason
      ? RATE_REASON[period.savings_rate_unavailable_reason]
      : null;
  const rows: Array<[string, string]> = [
    ["Income", formatEurCents(period.income_cents)],
    ["Net expenses", formatEurCents(period.net_expenses_cents)],
    ["Net investments", formatEurCents(period.net_investments_cents)],
    ["Net cash flow", formatEurCents(period.net_cash_flow_cents)],
  ];
  return (
    <section className="dash-card dash-kpi-card" aria-labelledby={id}>
      <div className="flex flex-wrap items-start justify-between gap-2">
        <div>
          <h2 id={id}>{title}</h2>
          <p className="dash-range">
            <time dateTime={period.start_date}>
              {formatCalendarDate(period.start_date)}
            </time>
            {" – "}
            <time dateTime={period.end_date}>
              {formatCalendarDate(period.end_date)}
            </time>
          </p>
        </div>
        <div className="text-right">
          <div className="flex items-center justify-end gap-1.5">
            <span className="text-xs text-muted-foreground">Savings rate</span>
            <Badge variant="outline" className="tabular-nums">
              {period.savings_cents >= 0 ? (
                <IconTrendingUp aria-hidden="true" />
              ) : (
                <IconTrendingDown aria-hidden="true" />
              )}
              <span>{formatRateBps(period.savings_rate_bps)}</span>
            </Badge>
          </div>
          {reason && <span className="dash-note mt-1">{reason}</span>}
        </div>
      </div>
      <div className="mt-3">
        <div className="text-xs font-medium text-muted-foreground">Savings</div>
        <div className="mt-0.5 text-2xl font-semibold tracking-tight tabular-nums sm:text-3xl">
          {formatEurCents(period.savings_cents)}
        </div>
      </div>
      <dl className="mt-4 mb-0 grid grid-cols-2 gap-x-4 gap-y-2.5 border-t border-border pt-3 text-sm">
        {rows.map(([label, val]) => (
          <div key={label} className="min-w-0">
            <dt className="text-xs text-muted-foreground">{label}</dt>
            <dd className="m-0 mt-0.5 min-w-0 overflow-wrap-anywhere font-semibold tabular-nums">
              {val}
            </dd>
          </div>
        ))}
      </dl>
    </section>
  );
}

type ApiFetch<T> = (signal: AbortSignal) => Promise<{
  response: Response;
  data?: T | undefined;
  error?: unknown;
}>;

async function fetchReportData<T>(
  fetchFn: ApiFetch<T>,
  signal: AbortSignal,
  onSessionExpired: () => void,
) {
  const r = await fetchFn(signal);
  if (r.response.status === 200 && r.data) return r.data;
  if (r.response.status === 401) {
    onSessionExpired();
    throw new Error("unauthorized");
  }
  if (
    r.response.status === 422 &&
    (r.error as S["Problem"] | undefined)?.code === "monetary_overflow"
  )
    throw new Error("monetary_overflow");
  throw new Error("unavailable");
}

export function useReportQuery<T>(
  queryKey: readonly unknown[],
  today: string,
  setToday: (next: string) => void,
  onSessionExpired: () => void,
  fetchFn: ApiFetch<T>,
  enabled = true,
) {
  const qc = useQueryClient();
  const keyJson = JSON.stringify(queryKey);
  const q = useQuery({
    queryKey,
    enabled,
    retry: false,
    staleTime: 0,
    refetchOnWindowFocus: false,
    queryFn: ({ signal }) => fetchReportData(fetchFn, signal, onSessionExpired),
  });
  const { refetch } = q;
  useEffect(() => {
    let mounted = true;
    let timer = 0;
    const arm = () => {
      window.clearTimeout(timer);
      timer = window.setTimeout(() => {
        const next = localTodayISO();
        if (next !== today) setToday(next);
        else arm();
      }, msUntilNextLocalMidnight());
    };
    const refresh = () => {
      const next = localTodayISO();
      if (next !== today) setToday(next);
      else {
        arm();
        if (!enabled) return;
        const k = JSON.parse(keyJson) as unknown[];
        void qc.cancelQueries({ queryKey: k, exact: true }).then(() => {
          if (mounted) void refetch({ cancelRefetch: true });
        });
      }
    };
    const onVisible = () => {
      if (document.visibilityState === "visible") refresh();
    };
    arm();
    window.addEventListener("focus", refresh);
    document.addEventListener("visibilitychange", onVisible);
    return () => {
      mounted = false;
      window.clearTimeout(timer);
      window.removeEventListener("focus", refresh);
      document.removeEventListener("visibilitychange", onVisible);
    };
  }, [today, setToday, refetch, qc, keyJson, enabled]);
  return q;
}

export default function DashboardPage(p: {
  isPhone: boolean;
  onSessionExpired: () => void;
}) {
  const [today, setToday] = useState(() => localTodayISO());
  const dash = useReportQuery(
    ["dashboard", today],
    today,
    setToday,
    p.onSessionExpired,
    (signal) => api.GET("/dashboard", { params: { query: { today } }, signal }),
  );

  const data = dash.data;
  const active = !dash.isError && data?.history_state === "active";
  const shownToday = data?.today ?? today;
  const recent = useQuery({
    queryKey: ["transactions", "dashboard-recent", shownToday],
    enabled: active,
    retry: false,
    queryFn: async ({ signal }) =>
      (
        await fetchReportData(
          (s) =>
            api.GET("/transactions", {
              params: {
                query: {
                  date_to: shownToday,
                  page: 1,
                  page_size: 8,
                  sort_by: "transaction_date",
                  sort_dir: "desc",
                },
              },
              signal: s,
            }),
          signal,
          p.onSessionExpired,
        )
      ).transactions,
  });
  const overflow =
    dash.error instanceof Error && dash.error.message === "monetary_overflow";
  const fmtToday = formatCalendarDate(shownToday);

  return (
    <Stack gap="md" w="100%">
      <p className="dash-as-of">
        Through <time dateTime={shownToday}>{fmtToday}</time>
      </p>
      {dash.isLoading && <p role="status">Loading dashboard…</p>}
      {dash.isError && (
        <div role="alert">
          <p>{overflow ? OVERFLOW_MSG : "Could not load dashboard summary."}</p>
          {!overflow && (
            <Button onClick={() => void dash.refetch()}>Retry</Button>
          )}
        </div>
      )}
      {!dash.isError && data && data.history_state !== "active" && (
        <div role="status">
          <p>
            {data.history_state === "empty"
              ? `No active transactions recorded yet. Month-to-date and year-to-date summaries through ${fmtToday} will appear after your first transaction.`
              : `Only future-dated transactions are recorded after ${fmtToday}. Month-to-date and year-to-date summaries include activity through today.`}
          </p>
          <p className="dash-range">{avgSummary(data.monthly)}</p>
        </div>
      )}
      {!dash.isError && data && data.history_state === "active" && (
        <>
          <div
            className="dash-grid"
            data-layout={p.isPhone ? "stacked" : "side-by-side"}
          >
            <PeriodCard
              id="dash-mtd"
              title="Month to date"
              period={data.month_to_date}
            />
            <PeriodCard
              id="dash-ytd"
              title="Year to date"
              period={data.year_to_date}
            />
          </div>
          <DashboardCharts
            monthly={data.monthly}
            startDate={data.year_to_date.start_date}
            endDate={data.year_to_date.end_date}
            isPhone={p.isPhone}
          />
          {!recent.isError && recent.data && recent.data.length > 0 && (
            <section className="dash-card" aria-labelledby="dash-recent">
              <div className="mb-3 flex flex-wrap items-center justify-between gap-2">
                <h2 id="dash-recent">Recent activity</h2>
                <Button
                  component={Link}
                  to="/transactions"
                  variant="default"
                  size="xs"
                >
                  View all
                </Button>
              </div>
              {p.isPhone ? (
                <ul className="tx-list space-y-2">
                  {recent.data.map((tx) => (
                    <li
                      key={tx.id}
                      className="rounded-lg border border-border p-3"
                    >
                      <div className="flex flex-wrap items-baseline justify-between gap-x-2 gap-y-1">
                        <span className="min-w-0 font-medium">
                          {tx.counterparty_name}
                        </span>
                        <TxAmount tx={tx} />
                      </div>
                      <div className="mt-1.5 flex flex-wrap items-center gap-1.5 text-xs text-muted-foreground">
                        <span className="tabular-nums">
                          {formatCalendarDate(tx.transaction_date)}
                        </span>
                        <TxCategoryBadge tx={tx} />
                        <TxTypeBadge type={tx.type} />
                      </div>
                    </li>
                  ))}
                </ul>
              ) : (
                <Box
                  className="dash-table-wrap"
                  role="region"
                  aria-label="Recent activity table"
                  tabIndex={0}
                >
                  <table className="tx-table">
                    <thead>
                      <tr>
                        <th scope="col">Date</th>
                        <th scope="col">Counterparty</th>
                        <th scope="col">Category</th>
                        <th scope="col">Type</th>
                        <th scope="col">Amount</th>
                      </tr>
                    </thead>
                    <tbody>
                      {recent.data.map((tx) => (
                        <tr key={tx.id}>
                          <td className="tx-nowrap text-muted-foreground tabular-nums">
                            {formatCalendarDate(tx.transaction_date)}
                          </td>
                          <td className="font-medium">
                            {tx.counterparty_name}
                          </td>
                          <td>
                            <TxCategoryBadge tx={tx} />
                          </td>
                          <td>
                            <TxTypeBadge type={tx.type} />
                          </td>
                          <td className="tx-nowrap">
                            <TxAmount tx={tx} />
                          </td>
                        </tr>
                      ))}
                    </tbody>
                  </table>
                </Box>
              )}
            </section>
          )}
        </>
      )}
    </Stack>
  );
}
