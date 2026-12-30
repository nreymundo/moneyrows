import { Button, Group, Stack, TextInput } from "@mantine/core";
import { useForm } from "@mantine/form";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import {
  Fragment,
  useEffect,
  useRef,
  useState,
  type Dispatch,
  type FormEvent,
  type ReactNode,
  type SetStateAction,
} from "react";
import { NavLink } from "react-router";
import { api } from "../../api/client.ts";
import type { components } from "../../api/generated/types.ts";
import { TYPES, type EntrySessionProps } from "../entry/EntryCategories.tsx";
import {
  ACCESS_DENIED_MSG,
  ConfirmModal,
  parseDate,
  validateDate,
  withTimeout,
} from "../entry/EntryForm.tsx";
import EditTransactionModal from "./EditTransactionModal.tsx";
import {
  formatCalendarDate,
  formatEurCents,
  localToday,
} from "../../shared/formatting/format.ts";

export type TxUncertainState = "none" | "needs_refresh" | "refreshed";

type S = components["schemas"];
type SortBy = S["TransactionSortBy"];
type SortDir = S["SortDirection"];
type ConfirmAction =
  { kind: "delete"; tx: S["Transaction"] } | { kind: "empty_trash" };
type TxAction =
  ConfirmAction | { kind: "trash" | "restore"; tx: S["Transaction"] };

const PAGE_SIZE = 25;
const COLS: Array<readonly [SortBy, string, SortDir]> = [
  ["transaction_date", "Date", "desc"],
  ["type", "Type", "asc"],
  ["counterparty", "Counterparty", "asc"],
  ["category", "Category", "asc"],
  ["amount_cents", "Amount", "desc"],
];

const optDate = (v: string) => (v.trim() ? validateDate(v) : null);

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

type TransactionsPageProps = EntrySessionProps & {
  mode: "active" | "trash";
  isPhone: boolean;
  uncertain: TxUncertainState;
  onUncertain: Dispatch<SetStateAction<TxUncertainState>>;
  cooldown: number;
  onCooldown: (header: string | null) => number;
};

export default function TransactionsPage(p: TransactionsPageProps) {
  const qc = useQueryClient();
  const isTrash = p.mode === "trash";
  const [range, setRange] = useState({ from: "", to: "" });
  const [sort, setSort] = useState<{ by: SortBy; dir: SortDir }>({
    by: "transaction_date",
    dir: "desc",
  });
  const [page, setPage] = useState(1);
  const [openMap, setOpenMap] = useState<Record<string, boolean>>({});
  const [editingTx, setEditingTx] = useState<S["Transaction"] | null>(null);
  const [confirmAct, setConfirmAct] = useState<ConfirmAction | null>(null);
  const [statusMsg, setStatusMsg] = useState("");
  const [alertMsg, setAlertMsg] = useState("");
  const [conflictMsg, setConflictMsg] = useState("");
  const editOpenerRef = useRef<HTMLButtonElement | null>(null);
  const fromRef = useRef<HTMLInputElement>(null);
  const toRef = useRef<HTMLInputElement>(null);
  const statusRef = useRef<HTMLParagraphElement>(null);
  const sortBtnsRef = useRef<Partial<Record<SortBy, HTMLButtonElement | null>>>(
    {},
  );
  const focusAfterRef = useRef<SortBy | "status" | null>(null);

  const form = useForm({
    mode: "controlled",
    initialValues: { from: "", to: "" },
    validateInputOnBlur: true,
    validate: {
      from: optDate,
      to: (v, vals) => {
        const err = optDate(v);
        if (err) return err;
        const f = vals.from.trim() ? parseDate(vals.from) : null;
        const t = v.trim() ? parseDate(v) : null;
        return f && t && f > t
          ? "End date must be on or after start date."
          : null;
      },
    },
  });

  const query = {
    ...(range.from ? { date_from: range.from } : {}),
    ...(range.to ? { date_to: range.to } : {}),
    sort_by: sort.by,
    sort_dir: sort.dir,
    page,
    page_size: PAGE_SIZE,
  };

  const txQueryKey = isTrash
    ? (["transactions", "trash", page, PAGE_SIZE] as const)
    : (["transactions", query] as const);
  const keyId = JSON.stringify(txQueryKey);
  const activeKeyRef = useRef("");
  useEffect(() => {
    activeKeyRef.current = keyId;
    return () => {
      activeKeyRef.current = "";
    };
  }, [keyId]);

  const txQuery = useQuery({
    queryKey: txQueryKey,
    enabled: p.csrf !== null,
    retry: false,
    queryFn: async ({ signal }) => {
      const r = isTrash
        ? await api.GET("/transactions/trash", {
            params: { query: { page, page_size: PAGE_SIZE } },
            signal,
          })
        : await api.GET("/transactions", { params: { query }, signal });
      if (signal.aborted) throw new DOMException("Aborted", "AbortError");
      if (r.response.status === 200 && r.data) {
        if (activeKeyRef.current === keyId) {
          p.onUncertain((u) => (u === "needs_refresh" ? "refreshed" : u));
          const maxPage = Math.max(
            1,
            Math.ceil(r.data.total_count / r.data.page_size),
          );
          if (page > maxPage) setPage(maxPage);
        }
        return r.data;
      }
      if (r.response.status === 401) {
        p.onSessionExpired();
        throw new Error("Session expired.");
      }
      throw new Error("Could not load transactions.");
    },
  });

  const invalidateAffected = () => {
    for (const queryKey of [
      ["transactions"],
      ["entry-suggestions"],
      ["dashboard"],
      ["references"],
    ])
      void qc
        .cancelQueries({ queryKey })
        .then(() => qc.invalidateQueries({ queryKey }));
  };

  const mut = useMutation({
    networkMode: "always",
    retry: false,
    mutationFn: async (act: TxAction) => {
      try {
        const r = await withTimeout((signal) => {
          const headers = { "X-CSRF-Token": p.csrf ?? "" };
          if (act.kind === "empty_trash")
            return api.DELETE("/transactions/trash", { headers, signal });
          if (act.kind === "delete")
            return api.DELETE("/transactions/{transaction_id}", {
              params: {
                path: { transaction_id: act.tx.id },
                header: { "If-Match": act.tx.etag },
              },
              headers,
              signal,
            });
          const opts = {
            params: {
              path: { id: act.tx.id },
              header: { "If-Match": act.tx.etag },
            },
            headers,
            signal,
          };
          return act.kind === "restore"
            ? api.POST("/transactions/{id}/restore", opts)
            : api.POST("/transactions/{id}/trash", opts);
        });
        const code = r.response.status;
        if (code === 204 || [404, 409, 412, 428].includes(code)) {
          p.onUncertain("none");
          invalidateAffected();
        } else if (code >= 500) {
          p.onUncertain("needs_refresh");
          invalidateAffected();
        }
        return r;
      } catch (e) {
        p.onUncertain("needs_refresh");
        invalidateAffected();
        throw e;
      }
    },
    onMutate: () => {
      setStatusMsg("");
      setAlertMsg("");
      setConflictMsg("");
    },
    onSuccess: (r, act) => {
      const code = r.response.status;
      if (code === 204) {
        focusAfterRef.current = "status";
        const okMsgs: Record<TxAction["kind"], string> = {
          trash: "Transaction moved to trash.",
          restore: "Transaction restored.",
          delete: "Transaction permanently deleted.",
          empty_trash: "Trash emptied.",
        };
        setStatusMsg(okMsgs[act.kind]);
        if (act.kind === "empty_trash") setOpenMap({});
        else setOpenMap((m) => ({ ...m, [act.tx.id]: false }));
        return;
      }
      if (code >= 500) return;
      if (code === 401) return p.onSessionExpired();
      if (code === 403) {
        p.onSessionRefresh();
        return setAlertMsg(ACCESS_DENIED_MSG);
      }
      if (code === 429) {
        if (!p.onCooldown(r.response.headers.get("retry-after")))
          setAlertMsg("Too many requests. Wait before trying again.");
        return;
      }
      const msgs: Record<number, string> = {
        404: "This transaction no longer exists.",
        409:
          act.kind === "delete"
            ? "This transaction is active and cannot be permanently deleted from trash."
            : `This transaction is already ${isTrash ? "active" : "in trash"}.`,
        412: "This transaction changed since you loaded it.",
        428: "Missing transaction revision.",
      };
      if (code in msgs) setConflictMsg(msgs[code]);
      else setAlertMsg("Could not update transaction. Try again.");
    },
    onSettled: () => setConfirmAct(null),
  });

  const data = txQuery.data;
  const rows = data?.transactions ?? [];
  const total = data?.total_count ?? 0;
  const ps = data?.page_size ?? PAGE_SIZE;
  const pages = Math.max(1, Math.ceil(total / ps));

  useEffect(() => {
    const target = focusAfterRef.current;
    if (!target || txQuery.isFetching) return;
    focusAfterRef.current = null;
    if (txQuery.isError) return;
    if (target === "status") statusRef.current?.focus();
    else sortBtnsRef.current[target]?.focus();
  }, [txQuery.isFetching, txQuery.isError, txQuery.data, page, sort]);

  useEffect(() => {
    if (editingTx) return;
    const el = editOpenerRef.current;
    editOpenerRef.current = null;
    if (el?.isConnected) el.focus();
    else if (el) statusRef.current?.focus();
  }, [editingTx]);

  const applyRange = (e: FormEvent<HTMLFormElement>) => {
    e.preventDefault();
    const res = form.validate();
    if (res.hasErrors)
      return (res.errors["from"] ? fromRef : toRef).current?.focus();
    const v = form.getValues();
    setRange({
      from: v.from.trim() ? (parseDate(v.from) ?? "") : "",
      to: v.to.trim() ? (parseDate(v.to) ?? "") : "",
    });
    setPage(1);
  };

  const clearRange = () => {
    form.reset();
    setRange({ from: "", to: "" });
    setPage(1);
  };
  const toggleSort = (by: SortBy, def: SortDir) => {
    focusAfterRef.current = by;
    setSort((s) =>
      s.by === by
        ? { by, dir: s.dir === "asc" ? "desc" : "asc" }
        : { by, dir: def },
    );
    setPage(1);
  };
  const goPage = (next: number) => {
    setStatusMsg("");
    focusAfterRef.current = "status";
    setPage(next);
  };
  const toggleRow = (id: string) => setOpenMap((m) => ({ ...m, [id]: !m[id] }));

  const hasFilter = Boolean(range.from || range.to);
  const start = total === 0 ? 0 : (page - 1) * ps + 1;
  const end = Math.min(total, start + rows.length - 1);
  const actionsDisabled =
    p.csrf === null ||
    mut.isPending ||
    p.cooldown > 0 ||
    p.uncertain === "needs_refresh" ||
    !txQuery.isSuccess ||
    txQuery.isFetching;
  const editBtn = (tx: S["Transaction"]) =>
    !isTrash && (
      <Button
        type="button"
        variant="default"
        size="xs"
        disabled={mut.isPending || p.uncertain === "needs_refresh"}
        onClick={(e) => {
          editOpenerRef.current = e.currentTarget;
          setStatusMsg("");
          setEditingTx(tx);
        }}
      >
        Edit
      </Button>
    );
  const actionLabel = isTrash ? "Restore" : "Move to trash";
  const actionBtn = (tx: S["Transaction"]) => (
    <Button
      type="button"
      variant={isTrash ? "filled" : "default"}
      size="xs"
      disabled={actionsDisabled}
      onClick={() => mut.mutate({ kind: isTrash ? "restore" : "trash", tx })}
    >
      {actionLabel}
    </Button>
  );
  const deleteBtn = (tx: S["Transaction"]) =>
    isTrash && (
      <Button
        type="button"
        variant="default"
        color="red"
        size="xs"
        disabled={actionsDisabled}
        onClick={() => setConfirmAct({ kind: "delete", tx })}
      >
        Delete permanently
      </Button>
    );
  const uncertainMsg =
    p.uncertain === "needs_refresh"
      ? txQuery.isFetching
        ? "Could not confirm the change. Refreshing list to check current state…"
        : "Could not confirm the change. Refresh the list to verify current state before trying again."
      : "Could not confirm the previous change. Review the refreshed list before trying again.";
  const conflictFull = !conflictMsg
    ? ""
    : txQuery.isFetching
      ? `${conflictMsg} Refreshing list…`
      : txQuery.isError
        ? `${conflictMsg} Could not refresh the list.`
        : `${conflictMsg} Review the latest list before trying again.`;
  const dateField = (k: "from" | "to", label: string, ref: typeof fromRef) => (
    <TextInput
      ref={ref}
      label={label}
      placeholder="DD/MM/YYYY"
      {...form.getInputProps(k)}
    />
  );

  return (
    <Stack gap="md" w="100%">
      <nav aria-label="Transaction views" className="tx-subnav">
        <NavLink to="/transactions" end>
          Active
        </NavLink>
        <NavLink to="/transactions/trash">Trash</NavLink>
      </nav>
      {isTrash && (
        <Group justify="space-between" align="center" wrap="wrap" gap="sm">
          <p>
            Deleted transactions are read-only and excluded from active history
            and suggestions.
          </p>
          {data && total > 0 && (
            <Button
              type="button"
              variant="default"
              color="red"
              disabled={actionsDisabled}
              onClick={() => setConfirmAct({ kind: "empty_trash" })}
            >
              Empty trash
            </Button>
          )}
        </Group>
      )}
      {!isTrash && (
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
            {(form.values.from || form.values.to || hasFilter) && (
              <Button type="button" variant="default" onClick={clearRange}>
                Clear range
              </Button>
            )}
          </Group>
        </form>
      )}
      {p.uncertain !== "none" &&
        (p.uncertain === "needs_refresh" || !txQuery.isError) && (
          <div role="alert">
            <p>{uncertainMsg}</p>
            {p.uncertain === "needs_refresh" && !txQuery.isFetching && (
              <Button onClick={() => void txQuery.refetch()}>
                Refresh list
              </Button>
            )}
          </div>
        )}
      {p.cooldown > 0 && (
        <p role="alert">
          Too many requests. Wait {p.cooldown}s before trying again.
        </p>
      )}
      {conflictFull && <p role="alert">{conflictFull}</p>}
      {alertMsg && <p role="alert">{alertMsg}</p>}
      {statusMsg && <p role="status">{statusMsg}</p>}
      {txQuery.isLoading && <p role="status">Loading transactions…</p>}
      {txQuery.isError && p.uncertain !== "needs_refresh" && (
        <div role="alert">
          <p>Could not load transactions.</p>
          <Button onClick={() => void txQuery.refetch()}>Retry</Button>
        </div>
      )}
      {data && total === 0 && (
        <p ref={statusRef} tabIndex={-1} role="status">
          {isTrash
            ? "Trash is empty."
            : hasFilter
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
                        {isTrash && tx.deleted_at && (
                          <> · Deleted {formatLocalInstant(tx.deleted_at)}</>
                        )}
                      </span>
                    </Button>
                    {open && (
                      <div id={id} className="tx-detail">
                        <TxDetails tx={tx} />
                        <Group gap="xs" mt="sm">
                          {editBtn(tx)}
                          {actionBtn(tx)}
                          {deleteBtn(tx)}
                        </Group>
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
                  {isTrash && <th scope="col">Deleted</th>}
                  {COLS.map(([k, lbl, def]) => {
                    if (isTrash)
                      return (
                        <th key={k} scope="col">
                          {lbl}
                        </th>
                      );
                    const active = sort.by === k;
                    const aria = active
                      ? sort.dir === "asc"
                        ? "ascending"
                        : "descending"
                      : "none";
                    return (
                      <th key={k} scope="col" aria-sort={aria}>
                        <button
                          ref={(el) => {
                            sortBtnsRef.current[k] = el;
                          }}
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
                  <th scope="col">Actions</th>
                </tr>
              </thead>
              <tbody>
                {rows.map((tx) => {
                  const open = Boolean(openMap[tx.id]);
                  const id = `tx-${tx.id}`;
                  return (
                    <Fragment key={tx.id}>
                      <tr>
                        {isTrash && (
                          <td className="tx-word">
                            {tx.deleted_at && (
                              <time dateTime={tx.deleted_at}>
                                {formatLocalInstant(tx.deleted_at)}
                              </time>
                            )}
                          </td>
                        )}
                        <td className="tx-nowrap">
                          <time dateTime={tx.transaction_date}>
                            {formatCalendarDate(tx.transaction_date)}
                          </time>
                        </td>
                        <td className="tx-word">{TYPES[tx.type][0]}</td>
                        <td>{tx.counterparty_name}</td>
                        <td>
                          <Cat tx={tx} />
                        </td>
                        <td className="tx-nowrap">
                          {formatEurCents(tx.amount_cents)}
                        </td>
                        <td className="tx-actions">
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
                          {editBtn(tx)}
                          {actionBtn(tx)}
                          {deleteBtn(tx)}
                        </td>
                      </tr>
                      {open && (
                        <tr id={id}>
                          <td colSpan={isTrash ? 7 : 6} className="tx-detail">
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
            <p ref={statusRef} tabIndex={-1} role="status">
              {rows.length > 0
                ? `Showing ${start}–${end} of ${total} (Page ${page} of ${pages})`
                : `Page ${page} of ${pages} (${total} total)`}
            </p>
            <Group gap="sm">
              <Button
                type="button"
                variant="default"
                disabled={page <= 1 || txQuery.isFetching}
                onClick={() => goPage(Math.max(1, page - 1))}
              >
                Previous
              </Button>
              <Button
                type="button"
                variant="default"
                disabled={page >= pages || txQuery.isFetching}
                onClick={() => goPage(page + 1)}
              >
                Next
              </Button>
            </Group>
          </Group>
        </>
      )}
      {!isTrash && editingTx && (
        <EditTransactionModal
          {...p}
          tx={editingTx}
          onInvalidate={invalidateAffected}
          onClose={() => setEditingTx(null)}
          onSaved={(msg) => {
            setEditingTx(null);
            setStatusMsg(msg);
          }}
        />
      )}
      {isTrash && (
        <ConfirmModal
          opened={confirmAct !== null}
          title={
            confirmAct?.kind === "delete"
              ? "Delete transaction permanently?"
              : "Empty trash?"
          }
          body={
            confirmAct?.kind === "delete"
              ? `Permanently delete ${formatEurCents(confirmAct.tx.amount_cents)} (${TYPES[confirmAct.tx.type][0]}, ${formatCalendarDate(confirmAct.tx.transaction_date)}) at ${confirmAct.tx.counterparty_name} in ${confirmAct.tx.category_name}? This cannot be undone. Categories and counterparties are not removed.`
              : "Permanently delete all transactions in trash at the time of deletion across all pages, including any newly trashed items? This cannot be undone. Active transactions, categories, and counterparties are not removed."
          }
          confirmLabel={
            confirmAct?.kind === "delete" ? "Delete permanently" : "Empty trash"
          }
          danger
          busy={mut.isPending}
          confirmDisabled={actionsDisabled}
          onCancel={() => setConfirmAct(null)}
          onConfirm={() =>
            confirmAct && !actionsDisabled && mut.mutate(confirmAct)
          }
        />
      )}
    </Stack>
  );
}
