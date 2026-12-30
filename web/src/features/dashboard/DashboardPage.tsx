import { Button, Stack } from "@mantine/core";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { useEffect, useState } from "react";
import { api } from "../../api/client.ts";
import type { components } from "../../api/generated/types.ts";
import {
  formatCalendarDate,
  formatEurCents,
  formatRateBps,
  localTodayISO,
  msUntilNextLocalMidnight,
} from "../../shared/formatting/format.ts";

type S = components["schemas"];
type Period = S["DashboardPeriodSummary"];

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
        <p role="status">
          {data.history_state === "empty"
            ? `No active transactions recorded yet. Month-to-date and year-to-date summaries through ${fmtToday} will appear after your first transaction.`
            : `Only future-dated transactions are recorded after ${fmtToday}. Month-to-date and year-to-date summaries include activity through today.`}
        </p>
      )}
      {!dash.isError && data && data.history_state === "active" && (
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
      )}
    </Stack>
  );
}
