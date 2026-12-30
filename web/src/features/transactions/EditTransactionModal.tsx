import { Button, Group, Modal } from "@mantine/core";
import { useLayoutEffect, useRef, useState, type ComponentProps } from "react";
import { api } from "../../api/client.ts";
import type { components } from "../../api/generated/types.ts";
import EntryCategories, {
  TYPES,
  type EntrySessionProps,
} from "../entry/EntryCategories.tsx";
import {
  ACCESS_DENIED_MSG,
  ConfirmModal,
  formatCategoryLabel,
  leaveDraftConfirm,
  normName,
  parseAmount,
  retryAfterMsg,
  useRetryCooldown,
  withTimeout,
  type DraftState,
  type EditAdapter,
  type EditDraft,
  type SubmittedDraft,
} from "../entry/EntryForm.tsx";
import {
  formatAmountInput,
  formatCalendarDate,
  formatEurCents,
} from "../../shared/formatting/format.ts";

type S = components["schemas"];
type Body = S["CreateTransactionRequest"];
type Phase = "edit" | "uncertain" | "conflict" | "reapply" | "removed";
type Cfg = Omit<ComponentProps<typeof ConfirmModal>, "opened" | "onCancel">;
const formatNotes = (v: string) => (v ? `"${v}"` : "Empty");
const sameCounterparty = (
  tx: S["Transaction"],
  id?: string | null,
  name = "",
) =>
  id
    ? tx.counterparty_id === id
    : normName(tx.counterparty_name) === normName(name);
export const diffRows = (
  saved: S["Transaction"],
  draft: SubmittedDraft,
  txType: S["TransactionType"],
) => {
  const parsedAmount = parseAmount(draft.amt);
  const draftAmount =
    typeof parsedAmount === "number" ? formatEurCents(parsedAmount) : draft.amt;
  const catChanged =
    saved.category_id !== draft.cat ||
    saved.category_name !== draft.catName ||
    saved.category_archived !== draft.catArchived;
  const cpChanged =
    !sameCounterparty(saved, draft.cpId, draft.cpName) ||
    normName(saved.counterparty_name) !== normName(draft.cpName);
  const draftCp =
    cpChanged && normName(saved.counterparty_name) === normName(draft.cpName)
      ? `${draft.cpName} (different counterparty)`
      : draft.cpName;
  const rows: Array<[string, string, string, boolean?]> = [
    ["Amount", formatEurCents(saved.amount_cents), draftAmount],
    ["Type", TYPES[saved.type][0], TYPES[txType][0]],
    ["Date", formatCalendarDate(saved.transaction_date), draft.date.trim()],
    ["Counterparty", saved.counterparty_name, draftCp, cpChanged],
    [
      "Category",
      formatCategoryLabel(saved.category_name, saved.category_archived, true),
      formatCategoryLabel(draft.catName, draft.catArchived, true),
      catChanged,
    ],
    [
      "Notes",
      formatNotes(saved.notes),
      formatNotes(draft.notes),
      saved.notes !== draft.notes,
    ],
  ];
  return rows.filter(([, sv, dv, changed]) => changed ?? sv !== dv);
};
export const TxDiffs = (p: {
  diffs: Array<[string, string, string, boolean?]>;
  left: string;
  right: string;
}) =>
  p.diffs.length > 0 ? (
    <dl className="tx-meta">
      {p.diffs.map(([k, sv, dv]) => (
        <div key={k}>
          <dt>
            {k} <span className="archived-tag">Changed</span>
          </dt>
          <dd>
            {p.left}: {sv} · {p.right}: {dv}
          </dd>
        </div>
      ))}
    </dl>
  ) : null;
const sameBody = (tx: S["Transaction"], b: Body) =>
  tx.type === b.type &&
  tx.amount_cents === b.amount_cents &&
  tx.transaction_date === b.transaction_date &&
  tx.category_id === b.category_id &&
  tx.notes === (b.notes ?? "") &&
  sameCounterparty(tx, b.counterparty_id, b.counterparty_name);

export default function EditTransactionModal(
  p: EntrySessionProps & {
    isPhone: boolean;
    tx: S["Transaction"];
    onInvalidate: () => void;
    onClose: (removed?: boolean) => void;
    onSaved: (msg: string, tx: S["Transaction"]) => void;
  },
) {
  const [baseTx, setBaseTx] = useState(p.tx);
  const [latestTx, setLatestTx] = useState<S["Transaction"] | null>(null);
  const [phase, setPhase] = useState<Phase>("edit");
  const [txType, setTxType] = useState<S["TransactionType"]>(p.tx.type);
  const [busy, setBusy] = useState(false);
  const [draft, setDraft] = useState<EditDraft | null>(null);
  const [lastBody, setLastBody] = useState<Body | null>(null);
  const cooldown = useRetryCooldown();
  const [msg, setMsg] = useState<["" | "info" | "err", string]>(["", ""]);
  const [confirm, setConfirm] = useState<Cfg | null>(null);
  const conflictRef = useRef<HTMLElement>(null);
  const mounted = useRef(true);
  useLayoutEffect(() => {
    mounted.current = true;
    return () => {
      mounted.current = false;
    };
  }, []);
  const valid = p.sessionState === "valid";
  const group = TYPES[txType][1];
  const targetTx = latestTx ?? baseTx;
  const retainedCat =
    targetTx.category_archived && targetTx.category_group === group
      ? { id: targetTx.category_id, name: targetTx.category_name, group }
      : null;
  const params = { path: { transaction_id: baseTx.id } };
  const err = (m: string) => setMsg(["err", m]);
  const run = async (fn: () => Promise<void>) => {
    setBusy(true);
    setMsg(["", ""]);
    try {
      await fn();
    } finally {
      if (mounted.current) setBusy(false);
    }
  };
  const common = (res: Response) => {
    const c = res.status;
    if (c === 200 || c === 404 || ((c === 412 || c >= 500) && !mounted.current))
      p.onInvalidate();
    if (!mounted.current) return true;
    if (c === 404) {
      setPhase("removed");
      return true;
    }
    if (c === 401) {
      p.onSessionExpired();
      return true;
    }
    if (c === 429) {
      if (!cooldown.start(res.headers.get("Retry-After")))
        err(retryAfterMsg(0));
      return true;
    }
    return false;
  };
  const markUncertain = (b: Body) => {
    p.onInvalidate();
    if (!mounted.current) return;
    setLastBody(b);
    setPhase("uncertain");
  };
  const fetchTx = async (pending: Body | null) => {
    try {
      const r = await api.GET("/transactions/{transaction_id}", { params });
      if (common(r.response)) return;
      if (r.response.status !== 200 || !r.data)
        return err("Could not refresh.");
      if (pending && sameBody(r.data, pending))
        return p.onSaved("Changes were already saved.", r.data);
      setLastBody(null);
      if (pending && r.data.etag === targetTx.etag) {
        setPhase(latestTx ? "reapply" : "edit");
        setMsg(["info", "Refreshed. Previous save did not apply."]);
        return;
      }
      setLatestTx(r.data);
      setPhase("conflict");
    } catch {
      if (mounted.current) err("Could not refresh.");
    }
  };
  const runSave = (
    etag: string,
    body: Body,
    onErr: (prob?: S["Problem"]) => boolean,
  ) =>
    run(async () => {
      try {
        const r = await withTimeout((signal) =>
          api.PUT("/transactions/{transaction_id}", {
            params: { ...params, header: { "If-Match": etag } },
            headers: { "X-CSRF-Token": p.csrf ?? "" },
            body,
            signal,
          }),
        );
        const c = r.response.status;
        if (common(r.response)) return;
        if (c === 200 && r.data)
          return p.onSaved("Transaction updated.", r.data);
        if (c === 412) {
          setLastBody(null);
          setPhase("uncertain");
          return fetchTx(null);
        }
        if (c >= 500 || c === 200) return markUncertain(body);
        if (c === 403) {
          p.onSessionRefresh();
          return err(ACCESS_DENIED_MSG);
        }
        if (!onErr(r.error)) err("Could not save changes.");
      } catch {
        markUncertain(body);
      }
    });
  useLayoutEffect(() => {
    if (phase === "conflict")
      conflictRef.current?.scrollIntoView?.({ block: "start" });
  }, [phase]);
  const loadingStale = phase === "uncertain" && lastBody === null;
  const uncertain = (phase === "uncertain" || busy) && !loadingStale;
  const draftState: DraftState = uncertain
    ? "uncertain"
    : draft?.dirty || txType !== baseTx.type || phase !== "edit"
      ? "dirty"
      : "clean";
  const editable = phase === "edit" || phase === "reapply";
  const close = () => p.onClose(phase === "removed");
  const requestClose = () =>
    draftState === "clean"
      ? close()
      : setConfirm({
          ...leaveDraftConfirm(uncertain, true),
          onConfirm: close,
        });
  const diffs = latestTx && draft ? diffRows(latestTx, draft, txType) : [];
  const phaseAlert =
    phase === "removed"
      ? "Removed in another session. Your draft is preserved and will not be recreated."
      : loadingStale && busy
        ? "Loading saved version…"
        : loadingStale
          ? "Changed in another session, but could not load saved version."
          : phase === "uncertain"
            ? "Save outcome is uncertain. Refresh before retrying."
            : "";
  const waitAlert =
    cooldown.seconds > 0
      ? retryAfterMsg(cooldown.seconds)
      : msg[0] === "err"
        ? msg[1]
        : "";
  const alertText = [phaseAlert, waitAlert].filter(Boolean).join(" ");
  const header = (
    <>
      {(phase === "conflict" || phase === "reapply") && latestTx && (
        <section ref={conflictRef} aria-label="Concurrent changes">
          <p role="alert">
            This transaction was changed in another session.{" "}
            {diffs.length
              ? "Review differences below."
              : "The saved version matches your draft."}
          </p>
          <TxDiffs diffs={diffs} left="Saved" right="Draft" />
          <Group gap="xs" mt="xs">
            <Button
              type="button"
              variant="default"
              disabled={!valid || busy}
              onClick={() => {
                setBaseTx(latestTx);
                setLatestTx(null);
                setTxType(latestTx.type);
                setPhase("edit");
                setMsg(["info", "Loaded the saved version."]);
              }}
            >
              Use saved version
            </Button>
            {phase === "conflict" && (
              <Button
                type="button"
                disabled={!valid}
                onClick={() => setPhase("reapply")}
              >
                Review my changes
              </Button>
            )}
          </Group>
        </section>
      )}
      {alertText && <p role="alert">{alertText}</p>}
      {msg[0] === "info" && msg[1] && <p role="status">{msg[1]}</p>}
    </>
  );
  const adapter: EditAdapter = {
    initial: {
      amt: formatAmountInput(baseTx.amount_cents),
      date: formatCalendarDate(baseTx.transaction_date),
      cp: baseTx.counterparty_name,
      cat: baseTx.category_id,
      notes: baseTx.notes,
    },
    initialCp: { id: baseTx.counterparty_id, name: baseTx.counterparty_name },
    retainedCat,
    locked: !editable || busy,
    canSubmit: cooldown.seconds === 0,
    saving: busy && editable,
    submitLabel: !editable
      ? ""
      : phase === "reapply"
        ? "Apply my changes"
        : "Save changes",
    onDraftChange: setDraft,
    onSubmitValues: (body, onErr) =>
      phase !== "reapply"
        ? void runSave(targetTx.etag, body, onErr)
        : setConfirm({
            title: "Apply your changes?",
            body: "Applying your changes will overwrite the newer saved version.",
            confirmLabel: "Confirm reapply",
            onConfirm: () =>
              void (latestTx && runSave(latestTx.etag, body, onErr)),
          }),
    extraFooter: (
      <>
        <Button type="button" variant="default" onClick={requestClose}>
          {phase === "removed" ? "Close" : "Cancel"}
        </Button>
        {phase === "uncertain" && (
          <Button
            type="button"
            disabled={!valid || busy || cooldown.seconds > 0}
            loading={busy}
            onClick={() => void run(() => fetchTx(lastBody))}
          >
            Refresh transaction
          </Button>
        )}
      </>
    ),
  };
  return (
    <Modal
      opened
      onClose={requestClose}
      title="Edit transaction"
      fullScreen={p.isPhone}
      centered={!p.isPhone}
      trapFocus
      returnFocus={false}
      transitionProps={{ duration: 0 }}
      closeButtonProps={{ "aria-label": "Close dialog" }}
    >
      <EntryCategories
        {...p}
        edit={{
          txType,
          onTypeChange: setTxType,
          formKey: `${baseTx.id}-${baseTx.etag}`,
          draftState,
          header,
          adapter,
        }}
      />
      {confirm && (
        <ConfirmModal
          opened
          {...confirm}
          onCancel={() => setConfirm(null)}
          onConfirm={() => {
            setConfirm(null);
            confirm.onConfirm();
          }}
        />
      )}
    </Modal>
  );
}
