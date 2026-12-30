import {
  BarChart,
  LineChart,
  type ChartReferenceLineProps,
} from "@mantine/charts";
import { Box, Button, Group, Stack } from "@mantine/core";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { useEffect, useState } from "react";
import { api } from "../../api/client.ts";
import type { components } from "../../api/generated/types.ts";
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

type S = components["schemas"];
type Period = S["DashboardPeriodSummary"];
type MonthPoint = S["DashboardMonth"];
type TooltipRow = { payload?: { raw?: MonthPoint; start?: boolean } };

const completeCount = (n: number) =>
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
  kind: "ie" | "cum";
  startDate: string;
}) {
  const row = p.active
    ? (p.payload?.[0] as TooltipRow | undefined)?.payload
    : undefined;
  if (!row || (!row.start && !row.raw)) return null;
  const m = row.raw;
  const rows: Array<[string, number]> = !m
    ? [["Cumulative savings", 0]]
    : p.kind === "ie"
      ? [
          ["Income", m.income_cents],
          ["Net expenses", m.net_expenses_cents],
        ]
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
  cols: [string, string];
  months: MonthPoint[];
  vals: (m: MonthPoint) => [number, number];
  foot?: [string, string, string];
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
          {p.months.map((m) => {
            const [a, b] = p.vals(m);
            return (
              <tr key={m.month}>
                <th scope="row">{formatYearMonth(m.month)}</th>
                <td>
                  <span className={m.complete ? undefined : "archived-tag"}>
                    {m.complete ? "Complete" : "Incomplete"}
                  </span>
                </td>
                <td className="tx-nowrap dash-val">{formatEurCents(a)}</td>
                <td className="tx-nowrap dash-val">{formatEurCents(b)}</td>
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
              <td className="tx-nowrap dash-val">{p.foot[1]}</td>
              <td className="tx-nowrap dash-val">{p.foot[2]}</td>
            </tr>
          </tfoot>
        )}
      </table>
    </Box>
  );
}

function DashboardCharts(p: {
  monthly: S["DashboardMonthlySeries"];
  startDate: string;
  endDate: string;
  isPhone: boolean;
}) {
  const [open, setOpen] = useState({ ie: false, cum: false });
  const { monthly: ms, startDate, endDate, isPhone } = p;
  if (!ms.months.length) return null;
  const incomplete = ms.months.some((m) => !m.complete);
  const count = completeCount(ms.complete_month_count);
  const yWidth = isPhone ? 68 : 88;
  const shared = {
    h: isPhone ? 240 : 280,
    dataKey: "label",
    withLegend: true,
    textColor: "gray.8",
    valueFormatter: formatAxisEurCents,
    tooltipAnimationDuration: 0,
  };
  const yAxis = (vals: number[]) => ({
    domain: yDomain(vals),
    width: yWidth,
    tickFormatter: formatAxisTick,
  });
  const tip = (kind: "ie" | "cum") => ({
    content: (tp: { active?: boolean; payload?: readonly unknown[] }) => (
      <MonthlyTooltip {...tp} kind={kind} startDate={startDate} />
    ),
  });
  const avgLines: ChartReferenceLineProps[] = (
    [
      [ms.average_income_cents, "teal.8", "6 3"],
      [ms.average_net_expenses_cents, "orange.8", "2 2"],
    ] as const
  ).flatMap(([y, color, strokeDasharray]) =>
    y === null ? [] : [{ y, color, strokeDasharray, strokeWidth: 2 }],
  );
  const rows = ms.months.map((m) => ({
    label: `${formatYearMonth(m.month)}${m.complete ? "" : "*"}`,
    inc: m.income_cents,
    exp: m.net_expenses_cents,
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
  const toggleBtn = (k: "ie" | "cum") => (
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
  return (
    <Stack gap="md">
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
            caption="Year-to-date monthly income and net expenses"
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
      <section className="dash-card" aria-labelledby="dash-monthly-cum">
        <Group justify="space-between" align="flex-start" gap="sm" mb="sm">
          <div>
            <h2 id="dash-monthly-cum">Cumulative savings</h2>
            <p className="dash-range">
              {`Starts at ${formatEurCents(0)} on ${fmtStart} · Running year-to-date total without an average line.`}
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
            caption={`Year-to-date cumulative savings starting at ${formatEurCents(0)} on ${fmtStart}`}
            cols={["Monthly savings", "Cumulative savings"]}
            months={ms.months}
            vals={(m) => [m.savings_cents, m.cumulative_savings_cents]}
          />
        )}
      </section>
    </Stack>
  );
}

const RATE_REASON: Record<S["RateUnavailableReason"], string> = {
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
  const rows: Array<[string, string, string | null]> = [
    ["Income", formatEurCents(period.income_cents), null],
    ["Net expenses", formatEurCents(period.net_expenses_cents), null],
    ["Savings", formatEurCents(period.savings_cents), null],
    ["Savings rate", formatRateBps(period.savings_rate_bps), reason],
    ["Net investments", formatEurCents(period.net_investments_cents), null],
    ["Net cash flow", formatEurCents(period.net_cash_flow_cents), null],
  ];
  return (
    <section className="dash-card" aria-labelledby={id}>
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
      <dl className="dash-metrics">
        {rows.map(([label, val, note]) => (
          <div key={label} className="dash-row">
            <dt>{label}</dt>
            <dd>
              <span className="dash-val">{val}</span>
              {note && <span className="dash-note">{note}</span>}
            </dd>
          </div>
        ))}
      </dl>
    </section>
  );
}

export default function DashboardPage(p: {
  isPhone: boolean;
  onSessionExpired: () => void;
}) {
  const qc = useQueryClient();
  const [today, setToday] = useState(() => localTodayISO());
  const dash = useQuery({
    queryKey: ["dashboard", today],
    retry: false,
    staleTime: 0,
    refetchOnWindowFocus: false,
    queryFn: async ({ signal }) => {
      const r = await api.GET("/dashboard", {
        params: { query: { today } },
        signal,
      });
      if (r.response.status === 200 && r.data) return r.data;
      if (r.response.status === 401) {
        p.onSessionExpired();
        throw new Error("unauthorized");
      }
      if (
        r.response.status === 422 &&
        (r.error as S["Problem"] | undefined)?.code === "monetary_overflow"
      )
        throw new Error("monetary_overflow");
      throw new Error("unavailable");
    },
  });

  const { refetch } = dash;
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
        void qc
          .cancelQueries({ queryKey: ["dashboard", today], exact: true })
          .then(() => {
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
  }, [today, refetch, qc]);

  const data = dash.data;
  const overflow =
    dash.error instanceof Error && dash.error.message === "monetary_overflow";
  const shownToday = data?.today ?? today;
  const fmtToday = formatCalendarDate(shownToday);

  return (
    <Stack gap="md" w="100%">
      <p className="dash-as-of">
        Through <time dateTime={shownToday}>{fmtToday}</time>
      </p>
      {dash.isLoading && <p role="status">Loading dashboard…</p>}
      {dash.isError && (
        <div role="alert">
          <p>
            {overflow
              ? "Financial totals exceed the supported precision limit (±€90,071,992,547,409.91) and cannot be displayed accurately."
              : "Could not load dashboard summary."}
          </p>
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
        </>
      )}
    </Stack>
  );
}
