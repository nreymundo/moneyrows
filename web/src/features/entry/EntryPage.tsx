import { Button, Group, Stack } from "@mantine/core";
import { useQueryClient } from "@tanstack/react-query";
import { useEffect, useRef, useState } from "react";
import { api } from "../../api/client.ts";
import type { components } from "../../api/generated/types.ts";
import {
  formatCalendarDate,
  formatEurCents,
} from "../../shared/formatting/format.ts";
import EditTransactionModal, {
  diffRows,
  TxDiffs,
} from "../transactions/EditTransactionModal.tsx";
import EntryCategories, {
  TYPES,
  type EntrySessionProps,
} from "./EntryCategories.tsx";
import {
  ACCESS_DENIED_MSG,
  ConfirmModal,
  invalidateTransactionViews,
  retryAfterMsg,
  useRetryCooldown,
  withTimeout,
  type ConfirmedEntry,
  type DraftState,
  type SubmittedDraft,
} from "./EntryForm.tsx";

type S = components["schemas"];
type Dialog = {
  mode: "edit-review" | "trash";
  tx: S["Transaction"];
  prev?: S["Transaction"];
  phase: "ready" | "stale" | "uncertain";
};
const UNAVAIL =
  "This transaction is no longer active. It was moved to trash or permanently removed and will not be recreated.";
const catLabel = (t: S["Transaction"]) =>
  `${t.category_name}${t.category_archived ? " (Archived)" : ""}`;
const txLine = (t: S["Transaction"]) =>
  `${formatEurCents(t.amount_cents)} ${TYPES[t.type][4]} ${t.counterparty_name} in ${catLabel(t)}`;
const draftFromTx = (t: S["Transaction"]): SubmittedDraft => ({
  amt: formatEurCents(t.amount_cents).replace(/[€,]/g, ""),
  date: formatCalendarDate(t.transaction_date),
  cpId: t.counterparty_id,
  cpName: t.counterparty_name,
  cat: t.category_id,
  catName: catLabel(t),
  notes: t.notes,
});

function EntryPostSave(
  p: EntrySessionProps & {
    confirmed: ConfirmedEntry;
    isPhone: boolean;
    onDone: (kind: "ok" | "err", text: string) => void;
    onUpdated: (next: ConfirmedEntry) => void;
  },
) {
  const qc = useQueryClient();
  const cooldown = useRetryCooldown();
  const [busy, setBusy] = useState<"edit" | "trash" | "confirm" | null>(null);
  const [msg, setMsg] = useState<["" | "info" | "err", string]>(["", ""]);
  const [dialog, setDialog] = useState<Dialog | null>(null);
  const [editTx, setEditTx] = useState<S["Transaction"] | null>(null);
  const [editDraft, setEditDraft] = useState<DraftState>("clean");
  const removedRef = useRef(false);
  const abortRef = useRef<AbortController | null>(null);
  const statusRef = useRef<HTMLParagraphElement>(null);
  const btnRef = useRef<Record<"edit" | "trash", HTMLButtonElement | null>>({
    edit: null,
    trash: null,
  });
  const focusRef = useRef<"edit" | "trash" | null>(null);
  const { onDraftStateChange } = p;
  const postDraft: DraftState = editTx
    ? editDraft
    : dialog?.phase === "uncertain"
      ? "uncertain"
      : "clean";

  useEffect(
    () => onDraftStateChange(postDraft),
    [postDraft, onDraftStateChange],
  );
  useEffect(
    () => () => {
      abortRef.current?.abort();
      onDraftStateChange("clean");
    },
    [onDraftStateChange],
  );
  useEffect(() => {
    statusRef.current?.scrollIntoView?.({ block: "nearest" });
  }, [p.confirmed.summary]);
  useEffect(() => {
    if (dialog || editTx || !focusRef.current) return;
    btnRef.current[focusRef.current]?.focus();
    focusRef.current = null;
  }, [dialog, editTx]);

  const valid = p.sessionState === "valid";
  const actOff = busy !== null || !valid || cooldown.seconds > 0;
  const authErr = (res: Response) => {
    if (res.status === 401) {
      if (dialog?.phase !== "uncertain") setDialog(null);
      p.onSessionExpired();
      return true;
    }
    if (res.status === 403) {
      p.onSessionRefresh();
      setMsg(["err", ACCESS_DENIED_MSG]);
      return true;
    }
    if (res.status !== 429) return false;
    if (!cooldown.start(res.headers.get("Retry-After")))
      setMsg(["err", retryAfterMsg(0)]);
    return true;
  };
  const runReq = async <T,>(
    k: "edit" | "trash" | "confirm",
    fn: (signal: AbortSignal) => Promise<T>,
  ) => {
    abortRef.current?.abort();
    const ac = new AbortController();
    abortRef.current = ac;
    setBusy(k);
    setMsg(["", ""]);
    const res = await withTimeout(fn, undefined, ac.signal).catch(() => null);
    if (ac.signal.aborted) return null;
    setBusy(null);
    return { res };
  };
  const loadTx = async (kind: "edit" | "trash", refresh = false) => {
    if (actOff) return;
    const out = await runReq(kind, (signal) =>
      api.GET("/transactions/{transaction_id}", {
        params: { path: { transaction_id: p.confirmed.id } },
        signal,
      }),
    );
    if (!out) return;
    const r = out.res;
    if (r?.response.status === 404) {
      invalidateTransactionViews(qc);
      p.onDone("err", UNAVAIL);
      return;
    }
    if (r && authErr(r.response)) return;
    if (r?.response.status !== 200 || !r.data)
      return setMsg([
        "err",
        "Could not load current transaction details. Try again.",
      ]);
    const tx = r.data;
    if (refresh && dialog) {
      if (dialog.phase === "uncertain" && tx.etag === dialog.tx.etag) {
        setDialog({ ...dialog, tx, phase: "ready" });
        return setMsg(["info", "Refreshed. The transaction is still active."]);
      }
      return setDialog({ mode: "trash", tx, prev: dialog.tx, phase: "ready" });
    }
    if (
      kind === "edit" &&
      !diffRows(tx, p.confirmed.draft, p.confirmed.type).length
    ) {
      removedRef.current = false;
      return setEditTx(tx);
    }
    setDialog({
      mode: kind === "edit" ? "edit-review" : "trash",
      tx,
      phase: "ready",
    });
  };
  const confirmTrash = async () => {
    if (!dialog || actOff) return;
    const out = await runReq("confirm", (signal) =>
      api.POST("/transactions/{id}/trash", {
        params: {
          path: { id: dialog.tx.id },
          header: { "If-Match": dialog.tx.etag },
        },
        headers: { "X-CSRF-Token": p.csrf ?? "" },
        signal,
      }),
    );
    const r = out?.res ?? null;
    const c = r?.response.status ?? 0;
    if (!r || [204, 404, 409, 412].includes(c) || c >= 500)
      invalidateTransactionViews(qc);
    if (!out) return;
    if (!r || c >= 500) return setDialog({ ...dialog, phase: "uncertain" });
    if (c === 204) return p.onDone("ok", "Transaction moved to trash.");
    if (c === 404 || c === 409)
      return p.onDone(
        "err",
        `This transaction ${c === 409 ? "is already in trash" : "was permanently removed"} and will not be recreated.`,
      );
    if (authErr(r.response)) return;
    if (c === 412) return setDialog({ ...dialog, phase: "stale" });
    setMsg(["err", "Could not move transaction to trash."]);
  };
  const closeDialog = () => {
    if (busy) return;
    focusRef.current = dialog?.mode === "trash" ? "trash" : "edit";
    setMsg(["", ""]);
    setDialog(null);
  };
  const finishEdit = (next?: ConfirmedEntry) => {
    setEditTx(null);
    setEditDraft("clean");
    if (!next && removedRef.current) return p.onDone("err", UNAVAIL);
    focusRef.current = "edit";
    if (next) p.onUpdated(next);
  };

  const diffs = dialog
    ? dialog.prev
      ? diffRows(dialog.tx, draftFromTx(dialog.prev), dialog.prev.type)
      : diffRows(dialog.tx, p.confirmed.draft, p.confirmed.type)
    : [];
  const waitMsg =
    cooldown.seconds > 0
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
      <p ref={statusRef} tabIndex={-1} role="status">
        {p.confirmed.summary}
      </p>
      {!dialog && waitMsg && <p role="alert">{waitMsg}</p>}
      <Group gap="xs" wrap="wrap">
        {(
          [
            ["edit", "Edit original"],
            ["trash", "Delete to trash"],
          ] as const
        ).map(([k, lbl]) => (
          <Button
            key={k}
            ref={(el) => {
              btnRef.current[k] = el;
            }}
            type="button"
            variant="default"
            disabled={actOff}
            loading={busy === k}
            onClick={() => void loadTx(k)}
          >
            {lbl}
          </Button>
        ))}
      </Group>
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
          onCancel={closeDialog}
          onConfirm={() => {
            if (!valid) return p.onSessionRefresh();
            if (!isEdit)
              return void (ready ? confirmTrash() : loadTx("trash", true));
            const tx = dialog.tx;
            setDialog(null);
            removedRef.current = false;
            setEditTx(tx);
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
          onRemoved={() => {
            removedRef.current = true;
          }}
          onClose={() => finishEdit()}
          onSaved={(m, tx) =>
            finishEdit({
              id: tx.id,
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
  const [confirmed, setConfirmed] = useState<ConfirmedEntry | null>(null);
  const [banner, setBanner] = useState<["ok" | "err", string] | null>(null);
  const [entryDraft, setEntryDraft] = useState<DraftState>("clean");
  const [postDraft, setPostDraft] = useState<DraftState>("clean");
  const bannerRef = useRef<HTMLParagraphElement>(null);
  const { onDraftStateChange } = p;
  const setView = (
    c: ConfirmedEntry | null,
    b: ["ok" | "err", string] | null = null,
  ) => {
    setConfirmed(c);
    setBanner(b);
  };

  useEffect(() => {
    onDraftStateChange(
      entryDraft === "uncertain" || postDraft === "uncertain"
        ? "uncertain"
        : entryDraft === "dirty" || postDraft === "dirty"
          ? "dirty"
          : "clean",
    );
  }, [entryDraft, postDraft, onDraftStateChange]);
  useEffect(() => () => onDraftStateChange("clean"), [onDraftStateChange]);
  useEffect(() => {
    if (!confirmed && banner) bannerRef.current?.focus();
  }, [confirmed, banner]);

  return (
    <Stack gap="sm" maw={480} w="100%">
      {confirmed ? (
        <EntryPostSave
          {...p}
          confirmed={confirmed}
          onDraftStateChange={setPostDraft}
          onDone={(k, t) => setView(null, [k, t])}
          onUpdated={setView}
        />
      ) : (
        banner && (
          <p
            ref={bannerRef}
            tabIndex={-1}
            role={banner[0] === "ok" ? "status" : "alert"}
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
