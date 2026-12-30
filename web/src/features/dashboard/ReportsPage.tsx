import * as M from "@mantine/core";
import { useForm } from "@mantine/form";
import { useEffect, useRef, useState, type FormEvent } from "react";
import { useSearchParams } from "react-router";
import { api } from "../../api/client.ts";
import type { components } from "../../api/generated/types.ts";
import * as f from "../../shared/formatting/format.ts";
import * as val from "../../shared/validation.ts";
import * as D from "./DashboardPage.tsx";

type S = components["schemas"];
type Period = S["ReportPeriod"];
type MK = keyof Omit<S["ReportAverages"], "complete_month_count">;
const PENDING_KEY = "moneyrows.pending_report";
const PERIODS: Array<{ value: Period; label: string }> = [
  { value: "this_month", label: "This month" },
  { value: "last_month", label: "Last month" },
  { value: "last_3_months", label: "Last 3 months" },
  { value: "last_6_months", label: "Last 6 months" },
  { value: "last_12_months", label: "Last 12 months" },
  { value: "year_to_date", label: "Year to date" },
  { value: "last_year", label: "Last year" },
  { value: "all_time", label: "All time" },
  { value: "custom", label: "Custom" },
];
const ROWS: ReadonlyArray<readonly [string, MK]> = [
  ["Income", "income_cents"],
  ["Gross expenses", "gross_expenses_cents"],
  ["Refunds", "refunds_cents"],
  ["Net expenses", "net_expenses_cents"],
  ["Savings", "savings_cents"],
  ["Net investments", "net_investments_cents"],
  ["Net cash flow", "net_cash_flow_cents"],
];
const fd = f.formatCalendarDate;
const iso = (v: string | null) => (v && val.parseDate(fd(v)) === v ? v : "");
const validSearch = (search: string): string => {
  const sp = new URLSearchParams(search);
  const p = PERIODS.find((x) => x.value === sp.get("period"))?.value;
  if (p !== "custom") return p ? `?period=${p}` : "";
  const [s, e] = [iso(sp.get("start_date")), iso(sp.get("end_date"))];
  return s && e && s <= e ? `?period=custom&start_date=${s}&end_date=${e}` : "";
};
export const pendingReport = (write?: string): string => {
  try {
    const s = sessionStorage;
    if (write !== undefined) {
      const q = validSearch(write);
      if (q) s.setItem(PENDING_KEY, JSON.stringify([q, Date.now() + 6e5]));
      else s.removeItem(PENDING_KEY);
      return "";
    }
    const [q, exp] = JSON.parse(s.getItem(PENDING_KEY) ?? "[]") as unknown[];
    const ok = typeof exp === "number" && Date.now() <= exp;
    const v = ok && typeof q === "string" ? validSearch(q) : "";
    if (!v) s.removeItem(PENDING_KEY);
    return v;
  } catch {
    return "";
  }
};
function ReportFilters(p: {
  period: Period;
  start: string;
  end: string;
  hidden: boolean;
  onApply: (next: Record<string, string>) => void;
}) {
  const [selected, setSelected] = useState(p.period);
  const refs = [useRef<HTMLInputElement>(null), useRef<HTMLInputElement>(null)];
  const form = useForm({
    mode: "controlled",
    initialValues: { start: fd(p.start), end: fd(p.end) },
    validateInputOnBlur: true,
    validate: {
      start: val.validateDate,
      end: (v, vals) => val.validateDateRangeEnd(vals.start, v, true),
    },
  });
  const onSubmit = (ev: FormEvent) => {
    ev.preventDefault();
    const r = form.validate();
    if (r.hasErrors) return refs[r.errors["start"] ? 0 : 1]?.current?.focus();
    const { start: sv, end: evl } = form.values;
    const [s, e] = [val.parseDate(sv), val.parseDate(evl)];
    if (s && e) p.onApply({ period: "custom", start_date: s, end_date: e });
  };
  return (
    <form
      id="report-filters"
      className="dash-card"
      hidden={p.hidden}
      onSubmit={onSubmit}
      noValidate
    >
      <M.Group align="flex-end">
        <M.NativeSelect
          label="Reporting period"
          data={PERIODS}
          value={selected}
          onChange={(e) => {
            const next = e.currentTarget.value as Period;
            setSelected(next);
            if (next !== "custom") p.onApply({ period: next });
          }}
        />
        {selected === "custom" && (
          <>
            {(["start", "end"] as const).map((k, i) => (
              <M.TextInput
                key={k}
                ref={refs[i]}
                label={i ? "End date" : "Start date"}
                placeholder="DD/MM/YYYY"
                {...form.getInputProps(k)}
              />
            ))}
            <M.Button type="submit">Apply</M.Button>
          </>
        )}
      </M.Group>
    </form>
  );
}
export default function ReportsPage(p: {
  isPhone: boolean;
  onSessionExpired: () => void;
}) {
  const [params, setParams] = useSearchParams();
  const [today, setToday] = useState(() => f.localTodayISO());
  const [pending] = useState(() => (params.toString() ? "" : pendingReport()));
  const restoring = Boolean(pending && !params.toString());
  const hit = PERIODS.find((x) => x.value === params.get("period"));
  const period: Period = hit ? hit.value : "year_to_date";
  const [start, end] =
    period === "custom"
      ? [iso(params.get("start_date")), iso(params.get("end_date"))]
      : ["", ""];
  const ready = period !== "custom" || Boolean(start && end && start <= end);
  const [open, setOpen] = useState(false);
  const show = !p.isPhone || open || !ready;
  useEffect(() => {
    pendingReport("");
    if (restoring) setParams(new URLSearchParams(pending), { replace: true });
  }, [restoring, pending, setParams]);
  const q =
    period === "custom"
      ? { today, period, start_date: start, end_date: end }
      : { today, period };
  const rep = D.useReportQuery(
    ["reports", today, period, start, end],
    today,
    setToday,
    p.onSessionExpired,
    (signal) => api.GET("/reports", { params: { query: q }, signal }),
    ready && !restoring,
  );
  const { data: d, error } = rep;
  const { totals: t, averages: a } = d ?? {};
  const ovf = error instanceof Error && error.message === "monetary_overflow";
  const title =
    period === "custom" && start && end
      ? `Custom (${fd(start)} – ${fd(end)})`
      : (hit?.label ?? "Year to date");
  return (
    <M.Stack gap="md">
      {p.isPhone && (
        <M.Group justify="space-between">
          <p className="dash-as-of">{`Period: ${title}`}</p>
          <M.Button
            variant="default"
            aria-expanded={show}
            aria-controls="report-filters"
            onClick={() => setOpen((o) => !o)}
          >
            {show ? "Hide filters" : "Filters"}
          </M.Button>
        </M.Group>
      )}
      <ReportFilters
        key={`${period}:${start}:${end}`}
        period={period}
        start={start}
        end={end}
        hidden={!show}
        onApply={setParams}
      />
      {!ready || rep.isLoading || restoring ? (
        <p role="status">
          {!ready
            ? "Enter valid inclusive start and end dates (DD/MM/YYYY, 1900–2100) and apply to view a custom report."
            : "Loading report…"}
        </p>
      ) : rep.isError ? (
        <div role="alert">
          <p>{ovf ? D.OVERFLOW_MSG : "Could not load report."}</p>
          {!ovf && (
            <M.Button onClick={() => void rep.refetch()}>Retry</M.Button>
          )}
        </div>
      ) : d && a && d.state !== "active" ? (
        <div role="status" className="dash-card">
          <p>
            {d.state === "empty"
              ? "No active transactions recorded yet."
              : "No active transactions fall within the selected period."}
          </p>
          <p className="dash-range">{`${D.completeCount(a.complete_month_count)} · Averages: —`}</p>
        </div>
      ) : d?.start_date && d.end_date && t && a ? (
        <>
          <section className="dash-card" aria-labelledby="rep-summary">
            <h2 id="rep-summary">{title}</h2>
            <p className="dash-range">{`${fd(d.start_date)} – ${fd(d.end_date)} · As of ${fd(d.today)}`}</p>
            <p className="dash-note">
              {`Monthly averages use ${D.completeCount(a.complete_month_count)}. Ratios are calculated from period totals.`}
            </p>
            <M.Box
              className="dash-table-wrap"
              role="region"
              aria-label="Period totals and monthly averages"
              tabIndex={0}
            >
              <table className="tx-table">
                <caption>Period totals and monthly averages</caption>
                <thead>
                  <tr>
                    <th scope="col">Measure</th>
                    <th scope="col">Period total</th>
                    <th scope="col">Monthly average</th>
                  </tr>
                </thead>
                <tbody>
                  {ROWS.map(([name, k]) => (
                    <tr key={k}>
                      <th scope="row">{name}</th>
                      <td className="tx-nowrap dash-val">
                        {f.formatEurCents(t[k])}
                      </td>
                      <td className="tx-nowrap dash-val">
                        {f.formatOptionalEurCents(a[k])}
                      </td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </M.Box>
            <dl className="dash-metrics">
              {(
                [
                  ["Savings rate", "savings"],
                  ["Net expenses (% of income)", "net_expenses"],
                ] as const
              ).map(([l, k]) => {
                const bps = t[`${k}_rate_bps`];
                const r = t[`${k}_rate_unavailable_reason`];
                return (
                  <div key={k} className="dash-row">
                    <dt>{l}</dt>
                    <dd>
                      <span className="dash-val">{f.formatRateBps(bps)}</span>
                      {bps === null && r && (
                        <span className="dash-note">{D.RATE_REASON[r]}</span>
                      )}
                    </dd>
                  </div>
                );
              })}
            </dl>
          </section>
          <D.DashboardCharts
            monthly={{
              ...a,
              average_income_cents: a.income_cents,
              average_net_expenses_cents: a.net_expenses_cents,
              months: d.months,
            }}
            avgSavings={a.savings_cents}
            startDate={d.start_date}
            endDate={d.end_date}
            isPhone={p.isPhone}
            scopeLabel="Selected period"
          />
        </>
      ) : null}
    </M.Stack>
  );
}
