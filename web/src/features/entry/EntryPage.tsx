import { Button, Stack } from "@mantine/core";
import {
  IconCircleCheckFilled,
  IconPencil,
  IconTrash,
} from "@tabler/icons-react";
import { useQueryClient } from "@tanstack/react-query";
import { useEffect, useRef, useState } from "react";
import { api } from "../../api/client.ts";
import type { components } from "../../api/generated/types.ts";
import { Badge } from "../../components/ui.tsx";
import {
  formatAmountInput,
  formatCalendarDate,
  formatEurCents,
} from "../../shared/formatting/format.ts";
import {
  ACCESS_DENIED_MSG,
  ConfirmModal,
  onAuth,
  retryAfterMsg,
  useRetryCooldown,
  withTimeout,
  type DraftState,
  type EntrySessionProps,
} from "../../shared/interactions.tsx";
import {
  diffRows,
  formatCategoryLabel,
  invalidateTransactionViews,
  transitionTransaction,
  TxDiffs,
  TYPES,
  type SubmittedDraft,
} from "../../shared/transactions.tsx";
import EditTransactionModal from "../transactions/EditTransactionModal.tsx";
import EntryCategories from "./EntryCategories.tsx";
import type { ConfirmedEntry } from "./EntryForm.tsx";

type S = components["schemas"];
type Banner = ["ok" | "err", string];
type Dialog = {
  mode: "edit-review" | "trash";
  tx: S["Transaction"];
  prev?: S["Transaction"] | undefined;
  phase: "ready" | "stale" | "uncertain";
};
const UNAVAIL =
  "This transaction is no longer active. It was moved to trash or permanently removed and will not be recreated.";
const txLine = (t: S["Transaction"]) =>
  `${formatEurCents(t.amount_cents)} ${TYPES[t.type][4]} ${t.counterparty_name} in ${formatCategoryLabel(t.category_name, t.category_archived)}`;
const draftFromTx = (t: S["Transaction"]): SubmittedDraft => ({
  amt: formatAmountInput(t.amount_cents),
  date: formatCalendarDate(t.transaction_date),
  cpId: t.counterparty_id,
  cpName: t.counterparty_name,
  cat: t.category_id,
  catName: t.category_name,
  catArchived: t.category_archived,
  notes: t.notes,
});

function EntryPostSave(
  p: EntrySessionProps & {
    confirmed: ConfirmedEntry;
    isPhone: boolean;
    onView: (next: ConfirmedEntry | Banner | null) => void;
  },
) {
  const qc = useQueryClient();
  const cooldown = useRetryCooldown();
  const [busy, setBusy] = useState<"edit" | "trash" | "confirm" | null>(null);
  const [msg, setMsg] = useState<["" | "info" | "err", string]>(["", ""]);
  const [dialog, setDialog] = useState<Dialog | null>(null);
  const [editTx, setEditTx] = useState<S["Transaction"] | null>(null);
  const [editDraft, setEditDraft] = useState<DraftState>("clean");
  const abortRef = useRef<AbortController | null>(null);
  const cardRef = useRef<HTMLDivElement>(null);
  const editRef = useRef<HTMLButtonElement>(null);
  const trashRef = useRef<HTMLButtonElement>(null);
  const focusRef = useRef<"edit" | "trash" | null>(null);
  const setDraft = p.onDraftStateChange;
  const postDraft: DraftState = editTx
    ? editDraft
    : dialog?.phase === "uncertain" || busy === "confirm"
      ? "uncertain"
      : "clean";

  useEffect(() => setDraft(postDraft), [postDraft, setDraft]);
  useEffect(() => () => abortRef.current?.abort(), []);
  useEffect(() => {
    cardRef.current?.scrollIntoView?.({ block: "start" });
  }, [p.confirmed.summary]);
  useEffect(() => {
    if (dialog || editTx || !focusRef.current) return;
    (focusRef.current === "edit" ? editRef : trashRef).current?.focus();
    focusRef.current = null;
  }, [dialog, editTx]);

  const valid = p.sessionState === "valid";
  const actOff = busy !== null || !valid || cooldown.seconds > 0;
  const begin = (k: "edit" | "trash" | "confirm") => {
    abortRef.current?.abort();
    const ac = new AbortController();
    abortRef.current = ac;
    setBusy(k);
    setMsg(["", ""]);
    return ac;
  };
  const err = (m: string) => setMsg(["err", m]);
  const authErr = (res: Response) => {
    if (res.status === 401 && dialog?.phase !== "uncertain") setDialog(null);
    if (onAuth(res.status, p, () => err(ACCESS_DENIED_MSG))) return true;
    if (res.status !== 429) return false;
    if (!cooldown.start(res.headers.get("Retry-After"))) err(retryAfterMsg(0));
    return true;
  };
  const loadTx = async (kind: "edit" | "trash", refresh = false) => {
    if (actOff) return;
    const ac = begin(kind);
    const r = await withTimeout(
      (signal) =>
        api.GET("/transactions/{transaction_id}", {
          params: { path: { transaction_id: p.confirmed.id } },
          signal,
        }),
      ac.signal,
    ).catch(() => null);
    if (ac.signal.aborted) return;
    setBusy(null);
    if (r?.response.status === 404) {
      invalidateTransactionViews(qc);
      return p.onView(["err", UNAVAIL]);
    }
    if (r && authErr(r.response)) return;
    if (r?.response.status !== 200 || !r.data)
      return err("Could not load current transaction details. Try again.");
    const tx = r.data;
    if (refresh && dialog) {
      const same = dialog.phase === "uncertain" && tx.etag === dialog.tx.etag;
      if (same) setMsg(["info", "Refreshed. The transaction is still active."]);
      return setDialog({
        mode: "trash",
        tx,
        prev: same ? dialog.prev : dialog.tx,
        phase: "ready",
      });
    }
    if (
      kind === "edit" &&
      !diffRows(tx, p.confirmed.draft, p.confirmed.type).length
    )
      return setEditTx(tx);
    setDialog({
      mode: kind === "edit" ? "edit-review" : "trash",
      tx,
      phase: "ready",
    });
  };
  const confirmTrash = async () => {
    if (!dialog || actOff) return;
    const ac = begin("confirm");
    const r = await withTimeout(
      (signal) => transitionTransaction("trash", dialog.tx, p.csrf, signal),
      ac.signal,
    ).catch(() => null);
    const c = r?.response.status ?? 0;
    if (!r || [204, 404, 409, 412].includes(c) || c >= 500)
      invalidateTransactionViews(qc);
    if (ac.signal.aborted) return;
    setBusy(null);
    if (!r || c >= 500) return setDialog({ ...dialog, phase: "uncertain" });
    if (c === 204) return p.onView(["ok", "Transaction moved to trash."]);
    if (c === 404 || c === 409)
      return p.onView([
        "err",
        `This transaction ${c === 409 ? "is already in trash" : "was permanently removed"} and will not be recreated.`,
      ]);
    if (authErr(r.response)) return;
    if (c === 412) return setDialog({ ...dialog, phase: "stale" });
    err("Could not move transaction to trash.");
  };
  const finishEdit = (next?: ConfirmedEntry | Banner) => {
    setEditTx(null);
    setEditDraft("clean");
    if (!Array.isArray(next)) focusRef.current = "edit";
    if (next) p.onView(next);
  };

  const diffs = dialog
    ? diffRows(
        dialog.tx,
        dialog.prev ? draftFromTx(dialog.prev) : p.confirmed.draft,
        (dialog.prev ?? p.confirmed).type,
      )
    : [];
  const waitMsg = cooldown.seconds
    ? retryAfterMsg(cooldown.seconds)
    : msg[0] === "err"
      ? msg[1]
      : "";
  const ready = dialog?.phase === "ready";
  const isEdit = dialog?.mode === "edit-review";
  const modalAlert = [
    !valid ? "Your session must be verified before continuing." : "",
    dialog?.phase === "stale"
      ? "This transaction was changed in another session. Refresh to review the latest version before moving it to trash."
      : dialog?.phase === "uncertain"
        ? "Could not confirm whether the transaction was moved to trash. Refresh before trying again."
        : ready && diffs.length > 0
          ? dialog.prev
            ? "This transaction was changed in another session. Review the current details before moving it to trash."
            : `Changed since submission. Review the current details before ${isEdit ? "editing." : "moving it to trash."}`
          : "",
    waitMsg,
  ]
    .filter(Boolean)
    .join(" ");

  return (
    <>
      <div
        ref={cardRef}
        className="rounded-xl border-2 border-emerald-500/80 bg-emerald-50 p-4 text-emerald-950 shadow-xs dark:border-emerald-500/60 dark:bg-emerald-950/55 dark:text-emerald-50"
      >
        <div className="flex items-start justify-between gap-3">
          <div className="flex items-center gap-2">
            <IconCircleCheckFilled
              className="size-5 shrink-0 text-emerald-700 dark:text-emerald-400"
              aria-hidden="true"
            />
            <span className="text-sm font-semibold">
              {p.confirmed.heading ?? "Transaction saved"}
            </span>
          </div>
          <span className="whitespace-nowrap text-lg font-bold tabular-nums text-emerald-950 dark:text-emerald-100">
            {formatEurCents(p.confirmed.amountCents)}
          </span>
        </div>
        <div className="mt-2 space-y-1 text-sm text-emerald-900 dark:text-emerald-100">
          <div className="flex flex-wrap items-center gap-1.5">
            <Badge variant="success">{TYPES[p.confirmed.type][0]}</Badge>
            <span className="line-clamp-2 font-semibold text-emerald-950 dark:text-white">
              {p.confirmed.draft.cpName}
            </span>
            <span aria-hidden="true">·</span>
            <span className="line-clamp-2">
              {formatCategoryLabel(
                p.confirmed.draft.catName,
                p.confirmed.draft.catArchived,
              )}
            </span>
          </div>
          <div className="line-clamp-2 text-xs text-emerald-900/90 dark:text-emerald-200/90">
            {p.confirmed.draft.date}
            {p.confirmed.draft.notes ? ` · ${p.confirmed.draft.notes}` : ""}
          </div>
        </div>
        <p tabIndex={-1} role="status" className="sr-only">
          {p.confirmed.summary}
        </p>
        {!dialog && waitMsg && (
          <p role="alert" className="mt-2 mb-0 text-xs text-destructive">
            {waitMsg}
          </p>
        )}
        <div className="mt-3 grid grid-cols-2 gap-2">
          {(["edit", "trash"] as const).map((kind) => (
            <Button
              key={kind}
              ref={kind === "edit" ? editRef : trashRef}
              type="button"
              variant="default"
              disabled={actOff}
              loading={busy === kind}
              leftSection={
                kind === "edit" ? (
                  <IconPencil className="size-4" aria-hidden="true" />
                ) : (
                  <IconTrash className="size-4" aria-hidden="true" />
                )
              }
              className={
                kind === "trash"
                  ? "border-emerald-600/35 bg-white/90 text-destructive hover:bg-white dark:bg-emerald-950/60"
                  : "border-emerald-600/35 bg-white/90 text-emerald-950 hover:bg-white dark:bg-emerald-950/60 dark:text-emerald-50"
              }
              onClick={() => void loadTx(kind)}
            >
              {kind === "edit" ? "Edit original" : "Delete to trash"}
            </Button>
          ))}
        </div>
      </div>
      {dialog && (
        <ConfirmModal
          opened
          title={
            isEdit
              ? "Review changes before editing"
              : dialog.phase === "uncertain"
                ? "Confirm trash outcome"
                : "Move transaction to trash?"
          }
          fullScreen={p.isPhone}
          returnFocus={false}
          busy={Boolean(busy)}
          cancelLabel={dialog.phase === "uncertain" ? "Close" : "Cancel"}
          confirmLabel={
            !valid
              ? "Check session"
              : isEdit
                ? "Continue to edit"
                : ready
                  ? "Confirm delete to trash"
                  : "Refresh transaction"
          }
          danger={valid && !isEdit && ready}
          confirmDisabled={valid && !isEdit && actOff}
          onCancel={() => {
            if (busy) return;
            focusRef.current = isEdit ? "edit" : "trash";
            setMsg(["", ""]);
            setDialog(null);
          }}
          onConfirm={() => {
            if (!valid) return p.onSessionRefresh();
            if (!isEdit)
              return void (ready ? confirmTrash() : loadTx("trash", true));
            setEditTx(dialog.tx);
            setDialog(null);
          }}
        >
          {modalAlert && <p role="alert">{modalAlert}</p>}
          {ready && diffs.length > 0 && (
            <TxDiffs
              diffs={diffs}
              left="Current"
              right={dialog.prev ? "Reviewed" : "Submitted"}
            />
          )}
          {ready && !diffs.length && (
            <p>
              {dialog.prev
                ? "Review the current transaction details before moving it to trash."
                : "Move this transaction to trash?"}
            </p>
          )}
          {ready && <p>{txLine(dialog.tx)}.</p>}
          {msg[0] === "info" && <p role="status">{msg[1]}</p>}
        </ConfirmModal>
      )}
      {editTx && (
        <EditTransactionModal
          {...p}
          onDraftStateChange={setEditDraft}
          tx={editTx}
          onInvalidate={() => invalidateTransactionViews(qc)}
          onClose={(removed) =>
            finishEdit(removed ? ["err", UNAVAIL] : undefined)
          }
          onSaved={(m, tx) =>
            finishEdit({
              id: tx.id,
              amountCents: tx.amount_cents,
              heading: m.replace(/\.$/, ""),
              summary: `${m} ${txLine(tx)}.`,
              type: tx.type,
              draft: draftFromTx(tx),
            })
          }
        />
      )}
    </>
  );
}

export default function EntryPage(p: EntrySessionProps & { isPhone: boolean }) {
  const [view, setView] = useState<ConfirmedEntry | Banner | null>(null);
  const [entryDraft, setEntryDraft] = useState<DraftState>("clean");
  const [postDraft, setPostDraft] = useState<DraftState>("clean");
  const bannerRef = useRef<HTMLParagraphElement>(null);
  const setDraft = p.onDraftStateChange;
  const banner = Array.isArray(view) ? view : null;
  const confirmed = view && !Array.isArray(view) ? view : null;
  const activePost: DraftState = confirmed ? postDraft : "clean";

  useEffect(() => {
    const rank = { clean: 0, dirty: 1, uncertain: 2 };
    setDraft(rank[entryDraft] >= rank[activePost] ? entryDraft : activePost);
  }, [entryDraft, activePost, setDraft]);
  useEffect(() => () => setDraft("clean"), [setDraft]);
  useEffect(() => {
    if (banner) bannerRef.current?.focus();
  }, [banner]);

  return (
    <Stack gap="md" className="mx-auto w-full max-w-[480px]">
      {confirmed ? (
        <EntryPostSave
          {...p}
          confirmed={confirmed}
          onDraftStateChange={setPostDraft}
          onView={setView}
        />
      ) : (
        banner && (
          <p
            ref={bannerRef}
            tabIndex={-1}
            role={banner[0] === "ok" ? "status" : "alert"}
            className="m-0 rounded-lg border border-border bg-muted/60 px-3.5 py-2.5 text-sm"
          >
            {banner[1]}
          </p>
        )
      )}
      <EntryCategories
        {...p}
        onDraftStateChange={setEntryDraft}
        onConfirmed={setView}
        onNextDraft={() => setView(null)}
      />
    </Stack>
  );
}
