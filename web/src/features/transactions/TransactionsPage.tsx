import { Button, Group, Stack, TextInput } from "@mantine/core";
import { useQuery } from "@tanstack/react-query";
import {
  Fragment,
  useRef,
  useState,
  type FormEvent,
  type ReactNode,
} from "react";
import { api } from "../../api/client.ts";
import type { components } from "../../api/generated/types.ts";
import { TYPES } from "../entry/EntryCategories.tsx";
import { formatEurCents, localToday, parseDate } from "../entry/EntryForm.tsx";

type S = components["schemas"];
type SortBy = S["TransactionSortBy"];
type SortDir = S["SortDirection"];

const PAGE_SIZE = 25;
const COLS: Array<readonly [SortBy, string, SortDir]> = [
  ["transaction_date", "Date", "desc"],
  ["type", "Type", "asc"],
  ["counterparty", "Counterparty", "asc"],
  ["category", "Category", "asc"],
  ["amount_cents", "Amount", "desc"],
];

class NonRetryableError extends Error {}

const formatCalendarDate = (iso: string): string => {
  const [y, m, d] = iso.split("-");
  return y && m && d ? `${d}/${m}/${y}` : iso;
};

const formatLocalInstant = (iso: string): string => {
  const d = new Date(iso);
  if (Number.isNaN(d.getTime())) return iso;
  const p = (n: number) => String(n).padStart(2, "0");
  return `${localToday(d)} ${p(d.getHours())}:${p(d.getMinutes())}`;
};

const Cat = ({ tx }: { tx: S["Transaction"] }) => (
  <>
    {tx.category_name}{" "}
    {tx.category_archived && <span className="archived-tag">Archived</span>}
  </>
);

function TxDetails({ tx }: { tx: S["Transaction"] }) {
  const t = (iso: string) => (
    <time dateTime={iso}>{formatLocalInstant(iso)}</time>
  );
  const items: Array<[string, ReactNode]> = [
    [TYPES[tx.type][2], tx.counterparty_name],
    ["Category", <Cat tx={tx} />],
    ...(tx.notes ? ([["Notes", tx.notes]] as Array<[string, ReactNode]>) : []),
    ["Recorded", t(tx.created_at)],
    ["Last modified", t(tx.updated_at)],
  ];
  return (
    <dl className="tx-meta">
      {items.map(([k, v]) => (
        <div key={k}>
          <dt>{k}</dt>
          <dd>{v}</dd>
        </div>
      ))}
    </dl>
  );
}

export default function TransactionsPage(p: {
  isPhone: boolean;
  onSessionExpired: () => void;
}) {
  const [draft, setDraft] = useState({ from: "", to: "" });
  const [errs, setErrs] = useState({ from: "", to: "" });
  const [range, setRange] = useState({ from: "", to: "" });
  const [sort, setSort] = useState<{ by: SortBy; dir: SortDir }>({
    by: "transaction_date",
    dir: "desc",
  });
  const [page, setPage] = useState(1);
  const [openMap, setOpenMap] = useState<Record<string, boolean>>({});
  const fromRef = useRef<HTMLInputElement>(null);
  const toRef = useRef<HTMLInputElement>(null);

  const query = {
    ...(range.from ? { date_from: range.from } : {}),
    ...(range.to ? { date_to: range.to } : {}),
    sort_by: sort.by,
    sort_dir: sort.dir,
    page,
    page_size: PAGE_SIZE,
  };

  const txQuery = useQuery({
    queryKey: ["transactions", query],
    retry: (n, err) => !(err instanceof NonRetryableError) && n < 2,
    queryFn: async () => {
      const r = await api.GET("/transactions", { params: { query } });
      if (r.response.status === 200 && r.data) return r.data;
      if (r.response.status === 401) {
        p.onSessionExpired();
        throw new NonRetryableError("Session expired.");
      }
      if (r.response.status === 400 || r.response.status === 422)
        throw new NonRetryableError("Invalid filter parameters.");
      throw new Error("Could not load transactions.");
    },
  });

  const applyRange = (e: FormEvent<HTMLFormElement>) => {
    e.preventDefault();
    const pFrom = draft.from.trim() ? parseDate(draft.from) : "";
    const pTo = draft.to.trim() ? parseDate(draft.to) : "";
    const next = {
      from: draft.from.trim() && !pFrom ? "Enter DD/MM/YYYY (1900–2100)." : "",
      to:
        draft.to.trim() && !pTo
          ? "Enter DD/MM/YYYY (1900–2100)."
          : pFrom && pTo && pFrom > pTo
            ? "End date must be on or after start date."
            : "",
    };
    setErrs(next);
    if (next.from) return fromRef.current?.focus();
    if (next.to) return toRef.current?.focus();
    setRange({ from: pFrom || "", to: pTo || "" });
    setPage(1);
  };

  const clearRange = () => {
    setDraft({ from: "", to: "" });
    setErrs({ from: "", to: "" });
    setRange({ from: "", to: "" });
    setPage(1);
  };
  const toggleSort = (by: SortBy, def: SortDir) => {
    setSort((s) =>
      s.by === by
        ? { by, dir: s.dir === "asc" ? "desc" : "asc" }
        : { by, dir: def },
    );
    setPage(1);
  };
  const toggleRow = (id: string) => setOpenMap((m) => ({ ...m, [id]: !m[id] }));

  const hasFilter = Boolean(range.from || range.to);
  const data = txQuery.data;
  const rows = data?.transactions ?? [];
  const total = data?.total_count ?? 0;
  const ps = data?.page_size ?? PAGE_SIZE;
  const pages = Math.max(1, Math.ceil(total / ps));
  const start = total === 0 ? 0 : (page - 1) * ps + 1;
  const end = Math.min(total, start + rows.length - 1);
  const dateField = (k: "from" | "to", label: string, ref: typeof fromRef) => (
    <TextInput
      ref={ref}
      label={label}
      placeholder="DD/MM/YYYY"
      value={draft[k]}
      error={errs[k] || undefined}
      onChange={(e) => {
        const v = e.currentTarget.value;
        setDraft((d) => ({ ...d, [k]: v }));
        if (errs[k]) setErrs((x) => ({ ...x, [k]: "" }));
      }}
    />
  );

  return (
    <Stack gap="md" w="100%">
      <form
        role="search"
        aria-label="Filter transactions by date"
        noValidate
        onSubmit={applyRange}
      >
        <Group gap="sm" align="flex-end" wrap="wrap">
          {dateField("from", "From date", fromRef)}
          {dateField("to", "To date", toRef)}
          <Button type="submit">Apply</Button>
          {(draft.from || draft.to || hasFilter) && (
            <Button type="button" variant="default" onClick={clearRange}>
              Clear range
            </Button>
          )}
        </Group>
      </form>
      {txQuery.isLoading && <p role="status">Loading transactions…</p>}
      {txQuery.isError && (
        <div role="alert">
          <p>Could not load transactions.</p>
          <Button onClick={() => void txQuery.refetch()}>Retry</Button>
        </div>
      )}
      {data && total === 0 && (
        <p role="status">
          {hasFilter
            ? "No transactions in this date range."
            : "No active transactions yet."}
        </p>
      )}
      {data && total > 0 && (
        <>
          {p.isPhone ? (
            <Stack component="ul" gap="xs" className="tx-list">
              {rows.map((tx) => {
                const open = Boolean(openMap[tx.id]);
                const id = `tx-${tx.id}`;
                return (
                  <li key={tx.id} className="tx-card">
                    <Button
                      type="button"
                      variant="subtle"
                      className="entry-choice tx-row-btn"
                      aria-expanded={open}
                      aria-controls={open ? id : undefined}
                      onClick={() => toggleRow(tx.id)}
                    >
                      <span className="tx-row-main">
                        <span>
                          <time dateTime={tx.transaction_date}>
                            {formatCalendarDate(tx.transaction_date)}
                          </time>{" "}
                          · {TYPES[tx.type][0]}
                        </span>
                        <strong>{formatEurCents(tx.amount_cents)}</strong>
                      </span>
                      <span className="tx-row-sub">
                        {tx.counterparty_name} · <Cat tx={tx} />
                      </span>
                    </Button>
                    {open && (
                      <div id={id} className="tx-detail">
                        <TxDetails tx={tx} />
                      </div>
                    )}
                  </li>
                );
              })}
            </Stack>
          ) : (
            <table className="tx-table">
              <thead>
                <tr>
                  {COLS.map(([k, lbl, def]) => {
                    const active = sort.by === k;
                    const aria = active
                      ? sort.dir === "asc"
                        ? "ascending"
                        : "descending"
                      : "none";
                    return (
                      <th key={k} scope="col" aria-sort={aria}>
                        <button
                          type="button"
                          className="sort-btn"
                          onClick={() => toggleSort(k, def)}
                        >
                          {lbl}
                          {active && (
                            <span aria-hidden="true">
                              {sort.dir === "asc" ? " ↑" : " ↓"}
                            </span>
                          )}
                        </button>
                      </th>
                    );
                  })}
                  <th scope="col">Details</th>
                </tr>
              </thead>
              <tbody>
                {rows.map((tx) => {
                  const open = Boolean(openMap[tx.id]);
                  const id = `tx-${tx.id}`;
                  return (
                    <Fragment key={tx.id}>
                      <tr>
                        <td>
                          <time dateTime={tx.transaction_date}>
                            {formatCalendarDate(tx.transaction_date)}
                          </time>
                        </td>
                        <td>{TYPES[tx.type][0]}</td>
                        <td>{tx.counterparty_name}</td>
                        <td>
                          <Cat tx={tx} />
                        </td>
                        <td>{formatEurCents(tx.amount_cents)}</td>
                        <td>
                          <Button
                            type="button"
                            variant="default"
                            size="xs"
                            aria-expanded={open}
                            aria-controls={open ? id : undefined}
                            onClick={() => toggleRow(tx.id)}
                          >
                            {open ? "Hide" : "Details"}
                          </Button>
                        </td>
                      </tr>
                      {open && (
                        <tr id={id}>
                          <td colSpan={6} className="tx-detail">
                            <TxDetails tx={tx} />
                          </td>
                        </tr>
                      )}
                    </Fragment>
                  );
                })}
              </tbody>
            </table>
          )}
          <Group justify="space-between" align="center" wrap="wrap" gap="sm">
            <p role="status">
              {rows.length > 0
                ? `Showing ${start}–${end} of ${total} (Page ${page} of ${pages})`
                : `Page ${page} of ${pages} (${total} total)`}
            </p>
            <Group gap="sm">
              <Button
                type="button"
                variant="default"
                disabled={page <= 1 || txQuery.isFetching}
                onClick={() => setPage((n) => Math.max(1, n - 1))}
              >
                Previous
              </Button>
              <Button
                type="button"
                variant="default"
                disabled={page >= pages || txQuery.isFetching}
                onClick={() => setPage((n) => n + 1)}
              >
                Next
              </Button>
            </Group>
          </Group>
        </>
      )}
    </Stack>
  );
}
