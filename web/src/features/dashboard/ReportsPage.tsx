import * as M from "@mantine/core";
import { useForm } from "@mantine/form";
import { useEffect, useRef, useState, type FormEvent } from "react";
import { useSearchParams } from "react-router";
import { api } from "../../api/client.ts";
import type { components } from "../../api/generated/types.ts";
import * as f from "../../shared/formatting/format.ts";
import { cap } from "../../shared/references.tsx";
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
const parseSelection = (input: string | URLSearchParams) => {
  const sp = typeof input === "string" ? new URLSearchParams(input) : input;
  const hit = PERIODS.find((x) => x.value === sp.get("period"));
  const period: Period = hit ? hit.value : "year_to_date";
  const [start, end] =
    period === "custom"
      ? [iso(sp.get("start_date")), iso(sp.get("end_date"))]
      : ["", ""];
  const ready = period !== "custom" || Boolean(start && end && start <= end);
  const raw = sp.get("category_id") ?? "";
  const categoryId =
    /^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$/.test(
      raw,
    )
      ? raw
      : "";
  const base =
    !hit || !ready
      ? ""
      : period === "custom"
        ? `?period=custom&start_date=${start}&end_date=${end}`
        : `?period=${period}`;
  const query = base && categoryId ? `${base}&category_id=${categoryId}` : base;
  return { hit, period, start, end, ready, query, categoryId };
};
export const pendingReport = (write?: string): string => {
  try {
    const s = sessionStorage;
    if (write !== undefined) {
      const q = parseSelection(write).query;
      if (q) s.setItem(PENDING_KEY, JSON.stringify([q, Date.now() + 6e5]));
      else s.removeItem(PENDING_KEY);
      return "";
    }
    const [q, exp] = JSON.parse(s.getItem(PENDING_KEY) ?? "[]") as unknown[];
    const ok = typeof exp === "number" && Date.now() <= exp;
    const v = ok && typeof q === "string" ? parseSelection(q).query : "";
    if (!v) s.removeItem(PENDING_KEY);
    return v;
  } catch {
    return "";
  }
};
function CustomRangeForm(p: {
  start: string;
  end: string;
  onApply: (next: Record<string, string>) => void;
}) {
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
    const [s, e] = [form.values.start, form.values.end].map(val.parseDate);
    if (s && e) p.onApply({ period: "custom", start_date: s, end_date: e });
  };
  return (
    <form onSubmit={onSubmit} noValidate>
      <M.Group align="flex-end">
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
      </M.Group>
    </form>
  );
}
type Category = S["ReportCategory"];
const categoryName = (c: Category) =>
  c.archived ? `${c.name} (Archived)` : c.name;
const columns = [
  ["name", "Category"],
  ["total_cents", "Total"],
  ["average_cents", "Monthly average"],
  ["share_bps", "Share"],
  ["count", "Count"],
] as const;
type Column = (typeof columns)[number][0];

function CategoryBreakdown({
  title,
  rows,
}: {
  title: string;
  rows: Category[];
}) {
  const [sort, setSort] = useState<{ key: Column; asc: boolean }>({
    key: "total_cents",
    asc: false,
  });
  if (!rows.length) return <p>{title}: No activity in this period.</p>;
  const ranked = [...rows].sort((a, b) => b.total_cents - a.total_cents);
  const min = Math.min(0, ranked[ranked.length - 1].total_cents);
  const range = Math.max(0, ranked[0].total_cents) - min || 1;
  const scale = (value: number) => `${(value * 100) / range}%`;
  const sorted = [...ranked].sort((a, b) => {
    const x = a[sort.key],
      y = b[sort.key];
    if (x === y) return 0;
    if (x === null) return 1;
    if (y === null) return -1;
    const order =
      typeof x === "string" ? x.localeCompare(b.name) : x - Number(y);
    return sort.asc ? order : -order;
  });
  return (
    <section className="dash-card" aria-label={title}>
      <h2>{title}</h2>
      <ol className="category-ranking" aria-label={`${title} by total`}>
        {ranked.map((c) => (
          <li key={c.id}>
            <M.Group justify="space-between" gap="xs">
              <span>{categoryName(c)}</span>
              <span className="dash-val">
                {f.formatEurCents(c.total_cents)}
              </span>
            </M.Group>
            <div className="category-bar" aria-hidden="true">
              <span
                style={{
                  left: scale(Math.min(0, c.total_cents) - min),
                  width: scale(Math.abs(c.total_cents)),
                }}
              />
              <i style={{ left: scale(-min) }} />
            </div>
          </li>
        ))}
      </ol>
      <M.Box
        className="dash-table-wrap"
        role="region"
        aria-label={`${title} table`}
        tabIndex={0}
      >
        <table className="tx-table">
          <caption>{title} · Select a column to sort</caption>
          <thead>
            <tr>
              {columns.map(([key, text]) => (
                <th
                  scope="col"
                  key={key}
                  aria-sort={
                    sort.key !== key
                      ? undefined
                      : sort.asc
                        ? "ascending"
                        : "descending"
                  }
                >
                  <button
                    type="button"
                    className="sort-btn"
                    onClick={() =>
                      setSort({
                        key,
                        asc: key === sort.key ? !sort.asc : key === "name",
                      })
                    }
                  >
                    {text}{" "}
                    <span aria-hidden="true">
                      {sort.key !== key ? "↕" : sort.asc ? "↑" : "↓"}
                    </span>
                  </button>
                </th>
              ))}
            </tr>
          </thead>
          <tbody>
            {sorted.map((c) => (
              <tr key={c.id}>
                <th scope="row">{categoryName(c)}</th>
                <td className="tx-nowrap">{f.formatEurCents(c.total_cents)}</td>
                <td className="tx-nowrap">
                  {f.formatOptionalEurCents(c.average_cents)}
                </td>
                <td className="tx-nowrap">{f.formatRateBps(c.share_bps)}</td>
                <td>{c.count}</td>
              </tr>
            ))}
          </tbody>
        </table>
      </M.Box>
    </section>
  );
}

export default function ReportsPage(p: {
  isPhone: boolean;
  onSessionExpired: () => void;
}) {
  const [params, setParams] = useSearchParams();
  const [today, setToday] = useState(() => f.localTodayISO());
  const pending = params.toString() ? "" : pendingReport();
  const { hit, period, start, end, ready, categoryId } = parseSelection(params);
  const appliedKey = `${period}:${start}:${end}`;
  const [sel, setSel] = useState({ key: appliedKey, period });
  if (sel.key !== appliedKey) setSel({ key: appliedKey, period });
  const [open, setOpen] = useState(false);
  const [inactive, setInactive] = useState(false);
  const show = !p.isPhone || open || !ready;
  useEffect(() => {
    pendingReport("");
    if (pending) setParams(new URLSearchParams(pending), { replace: true });
  }, [pending, setParams]);
  const range =
    period === "custom"
      ? { period, start_date: start, end_date: end }
      : { period };
  const withCategory = <T extends Record<string, string>>(
    selection: T,
    id = categoryId,
  ) => (id ? { ...selection, category_id: id } : selection);
  const q = withCategory({ today, ...range });
  const rep = D.useReportQuery(
    ["reports", today, period, start, end, categoryId],
    today,
    setToday,
    p.onSessionExpired,
    (signal) => api.GET("/reports", { params: { query: q }, signal }),
    ready && !pending,
  );
  const { error } = rep;
  const d = rep.isFetchedAfterMount ? rep.data : undefined;
  const { totals: t, averages: a } = d ?? {};
  const selected = d?.categories.find((c) => c.id === categoryId);
  const label = (c: Category) => `${cap(c.group)}: ${categoryName(c)}`;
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
          {ready && (
            <M.Button
              variant="default"
              aria-expanded={show}
              aria-controls="report-filters"
              onClick={() => setOpen((o) => !o)}
            >
              {show ? "Hide filters" : "Filters"}
            </M.Button>
          )}
        </M.Group>
      )}
      <div id="report-filters" className="dash-card" hidden={!show}>
        <M.Group align="flex-end">
          <M.NativeSelect
            label="Reporting period"
            data={PERIODS}
            value={sel.period}
            onChange={(e) => {
              const next = e.currentTarget.value as Period;
              setSel({ key: appliedKey, period: next });
              if (next !== "custom") setParams(withCategory({ period: next }));
            }}
          />
          {sel.period === "custom" && (
            <CustomRangeForm
              key={appliedKey}
              start={start}
              end={end}
              onApply={(next) => setParams(withCategory(next))}
            />
          )}
          <M.NativeSelect
            label="Inspect category"
            maw="100%"
            miw={0}
            data={[
              { value: "", label: "None" },
              ...(d?.categories ?? []).map((c) => ({
                value: c.id,
                label: label(c),
              })),
            ]}
            disabled={!ready}
            value={selected?.id ?? ""}
            onChange={(e) =>
              setParams(withCategory(range, e.currentTarget.value))
            }
          />
        </M.Group>
      </div>
      {categoryId && d && !selected && (
        <p role="status">
          This category is unavailable. Choose another category.
        </p>
      )}
      {!ready || !rep.isFetchedAfterMount || pending ? (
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
            <dl className="mt-4 mb-0 grid grid-cols-1 gap-3 sm:grid-cols-2">
              {(
                [
                  ["Savings rate", "savings"],
                  ["Net expenses (% of income)", "net_expenses"],
                ] as const
              ).map(([l, k]) => {
                const bps = t[`${k}_rate_bps`];
                const r = t[`${k}_rate_unavailable_reason`];
                return (
                  <div
                    key={k}
                    className="dash-kpi-card rounded-lg border border-border p-3.5"
                  >
                    <dt className="text-xs font-medium text-muted-foreground">
                      {l}
                    </dt>
                    <dd className="m-0 mt-1">
                      <span className="text-xl font-semibold tabular-nums">
                        {f.formatRateBps(bps)}
                      </span>
                      {bps === null && r && (
                        <span className="dash-note mt-1">
                          {D.RATE_REASON[r]}
                        </span>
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
            category={
              selected && d.category
                ? {
                    label: label(selected),
                    expense: selected.group === "expense",
                    trend: d.category,
                  }
                : undefined
            }
            startDate={d.start_date}
            endDate={d.end_date}
            isPhone={p.isPhone}
            scopeLabel="Selected period"
          />
        </>
      ) : null}
      {ready && !pending && !rep.isError && d && d.categories.length > 0 && (
        <>
          <div className="dash-card">
            <h2>Category breakdowns</h2>
            <p>
              Each share divides the category total by the sum of positive
              totals in its group. Expenses are net of refunds. Shares round
              independently and may not add up to 100%. A dash means a negative
              total or no positive totals in the group.
            </p>
            <p className="dash-note">
              Counts include every transaction, even in partial months. Monthly
              averages use {D.completeCount(d.averages.complete_month_count)}.
            </p>
            <label className="category-toggle">
              <input
                type="checkbox"
                checked={inactive}
                onChange={(e) => setInactive(e.currentTarget.checked)}
              />
              Show categories without activity
            </label>
          </div>
          {(["income", "expense"] as const).map((group) => (
            <CategoryBreakdown
              key={group}
              title={
                group === "income" ? "Income categories" : "Expense categories"
              }
              rows={d.categories.filter(
                (c) =>
                  c.group === group &&
                  (c.count > 0 || (inactive && !c.archived)),
              )}
            />
          ))}
        </>
      )}
    </M.Stack>
  );
}
