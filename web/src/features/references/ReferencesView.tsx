import { Button, Group, Modal, Stack, TextInput } from "@mantine/core";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import type { QueryClient } from "@tanstack/react-query";
import { useEffect, useState, type FormEvent } from "react";
import { api } from "../../api/client.ts";
import type { components } from "../../api/generated/types.ts";
import { ACCESS_DENIED_MSG, validateName } from "../entry/EntryForm.tsx";
import type { DraftState } from "../entry/EntryForm.tsx";

type Kind = components["schemas"]["ReferenceKind"];
export type ManagedRef = components["schemas"]["ManagedReference"];
type Op = "rename" | "archive" | "restore" | "delete";
export type Cfl = { saved?: ManagedRef | undefined; reviewing?: boolean };
type Act = { kind: Kind; op: Op; item: ManagedRef; name?: string };
type Dialog = Act & {
  draft: string;
  error: string | null;
  match?: ManagedRef | null;
  conflict?: Cfl;
};
type Session = {
  csrf: string | null;
  onSessionRefresh: () => void;
  onSessionExpired: () => void;
};
const cap = (s: string) => s[0].toUpperCase() + s.slice(1);
const lbl = (k: Kind) => (k === "categories" ? "category" : "counterparty");
const ERR: Record<string, string> = {
  category_exists: "Category already exists in this group.",
  category_archived: "Archived category exists in this group.",
  counterparty_exists: "Counterparty already exists.",
};
const KEYS = ["categories", "entry-suggestions", "references", "transactions"];
export const invalidateReferenceViews = (qc: QueryClient) =>
  Promise.all(KEYS.map((k) => qc.invalidateQueries({ queryKey: [k] })));
export const fetchRef = async (kind: Kind, id: string) => {
  const r = await api.GET("/references").catch(() => null);
  const item = r?.data?.[kind].find((x) => x.id === id);
  return { st: r?.response.status ?? 0, item };
};
export const sendRef = async (
  csrf: string | null,
  kind: Kind,
  ref: Pick<ManagedRef, "id" | "etag">,
  body?: components["schemas"]["UpdateReferenceRequest"],
) => {
  const opt = {
    params: { path: { kind, id: ref.id }, header: { "If-Match": ref.etag } },
    headers: { "X-CSRF-Token": csrf ?? "" },
    signal: AbortSignal.timeout(15_000),
  };
  const r = body
    ? await api.PATCH("/references/{kind}/{id}", { ...opt, body })
    : await api.DELETE("/references/{kind}/{id}", opt);
  const e = r.error as components["schemas"]["Problem"] | undefined;
  return { st: r.response.status, code: e?.code ?? "", id: e?.category_id };
};
export const onAuth = (st: number, s: Session, forbid?: () => void) => {
  if (st === 401) s.onSessionExpired();
  else if (st === 403) {
    s.onSessionRefresh();
    forbid?.();
  } else return false;
  return true;
};
export const archivedMsg = (group: string, item?: ManagedRef | null) =>
  item
    ? `Archived category "${item.name}" exists in ${cap(item.group ?? group)}.`
    : ERR["category_archived"];
export const deletedMsg = (k: Kind) => `This ${lbl(k)} was deleted elsewhere.`;
const status = (r: ManagedRef) => (r.archived_at ? "Archived" : "Active");
const grp = (r: ManagedRef) => cap(r.group ?? "expense");
const refLbl = (k: Kind, r: ManagedRef) =>
  k === "categories" ? `${r.name} (${status(r)})` : r.name;
export const cflText = (k: Kind, i: ManagedRef, s?: ManagedRef, chg = "") =>
  s
    ? `Reviewed: ${refLbl(k, i)}. Saved: ${refLbl(k, s)} (${s.in_use ? "In use" : "Unused"}). Your change: ${chg}.`
    : `Your pending change (${chg}) is kept. Refresh to inspect the saved version.`;
export const btn = (
  label: string,
  onClick?: () => void,
  tone = "",
  disabled = false,
  loading = false,
) => (
  <Button
    type={tone === "submit" ? "submit" : "button"}
    variant={tone && tone !== "danger" ? "filled" : "default"}
    color={tone.startsWith("danger") ? "red" : "blue"}
    {...{ disabled, loading, onClick }}
  >
    {label}
  </Button>
);
export const ConflictActions = (p: {
  cfl: Cfl;
  retryOff: boolean;
  applyOff: boolean;
  pending: boolean;
  on: Record<"discard" | "review" | "apply" | "retry", () => void>;
}) => {
  const { cfl, on, pending } = p;
  return (
    <>
      {btn(cfl.saved ? "Use saved version" : "Cancel", on.discard, "", pending)}
      {!cfl.saved
        ? btn("Retry refresh", on.retry, "primary", p.retryOff || pending)
        : cfl.reviewing
          ? btn("Apply my changes", on.apply, "primary", p.applyOff, pending)
          : btn("Review my changes", on.review, "primary", pending)}
    </>
  );
};

export default function ReferencesView(
  props: Session & {
    sessionState: "valid" | "expired" | "error";
    loginHref: string;
    onDraftStateChange: (state: DraftState) => void;
  },
) {
  const qc = useQueryClient();
  const [banner, setBanner] = useState<[string, string]>(["", ""]);
  const [dialog, setDialog] = useState<Dialog | null>(null);
  const [stale, setStale] = useState(false);
  const { onDraftStateChange } = props;
  useEffect(() => {
    const ren = dialog?.op === "rename" && dialog.draft !== dialog.item.name;
    onDraftStateChange(dialog?.conflict || ren ? "dirty" : "clean");
    return () => onDraftStateChange("clean");
  }, [dialog, onDraftStateChange]);
  const refs = useQuery({
    queryKey: ["references"],
    enabled: props.csrf !== null,
    retry: false,
    queryFn: async () => {
      const r = await api.GET("/references");
      if (r.response.status === 200 && r.data) {
        setStale(false);
        return r.data;
      }
      if (r.response.status === 401) props.onSessionExpired();
      throw new Error("load");
    },
  });
  const finish = async (kind: string, text: string, unc = false) => {
    setDialog(null);
    if (unc) setStale(true);
    setBanner([kind, text]);
    await invalidateReferenceViews(qc);
  };
  const onUnc = () =>
    void finish("err", "Outcome uncertain. Refreshing references.", true);
  const setErr = (error: string) => setDialog((c) => (c ? { ...c, error } : c));
  const refresh = async (act: Act, draft: string) => {
    const { st, item: saved } = await fetchRef(act.kind, act.item.id);
    if (st === 200)
      return saved
        ? setDialog({ ...act, draft, error: null, conflict: { saved } })
        : void finish("err", deletedMsg(act.kind));
    onAuth(st, props);
    let error: string | null = "Could not load saved version.";
    if (st === 401) error = null;
    else if (st === 403) error = ACCESS_DENIED_MSG;
    setDialog({ ...act, draft, error, conflict: {} });
  };
  const mut = useMutation({
    networkMode: "always",
    retry: false,
    mutationFn: ({ act, etag }: { act: Act; etag: string }) => {
      const b =
        act.op === "rename"
          ? { name: act.name ?? "" }
          : act.op === "delete"
            ? undefined
            : { archived: act.op === "archive" };
      return sendRef(props.csrf, act.kind, { id: act.item.id, etag }, b);
    },
    onSuccess: async ({ st, code, id }, { act }) => {
      const name = lbl(act.kind);
      if (st === 200 || st === 204)
        return finish("ok", `${cap(name)} ${act.op}d.`);
      const deny = () =>
        dialog
          ? setErr(ACCESS_DENIED_MSG)
          : setBanner(["err", ACCESS_DENIED_MSG]);
      if (onAuth(st, props, deny)) return;
      if (st === 404) return finish("err", deletedMsg(act.kind));
      if (st === 412) return refresh(act, act.name ?? act.item.name);
      if (st === 409 && code.endsWith("_in_use"))
        return finish("err", `This ${name} is in use and cannot be deleted.`);
      if (st === 409 && code === "category_archived" && id) {
        const { st: fSt, item } = await fetchRef("categories", id);
        if (onAuth(fSt, props, deny)) return;
        const arch = fSt === 200 && item?.archived_at ? item : null;
        let error = archivedMsg(act.item.group ?? "expense", arch);
        if (!arch && fSt === 200)
          error = item ? ERR["category_exists"] : deletedMsg("categories");
        return setDialog((c) =>
          c && c.draft === (act.name ?? c.draft)
            ? { ...c, error, match: arch }
            : c,
        );
      }
      if (st === 409 || st === 422)
        return setErr(ERR[code] ?? "Check this name.");
      onUnc();
    },
    onError: onUnc,
  });
  const run = (act: Act, etag = act.item.etag) =>
    !mut.isPending && mut.mutate({ act, etag });
  const saveRename = (act: Act, name: string, etag: string) => {
    const err = validateName(name, `${lbl(act.kind)} name`);
    if (err) setErr(err);
    else run({ ...act, op: "rename", name }, etag);
  };
  const [valid, pending] = [props.sessionState === "valid", mut.isPending];
  const actOff = !valid || pending;
  const off = actOff || stale || !refs.isSuccess || refs.fetchStatus !== "idle";
  const cfl = dialog?.conflict;
  const saved = cfl?.saved;
  const del = dialog?.op === "delete";
  const delOff = Boolean(saved?.in_use && del);
  const showName = Boolean(dialog?.op === "rename" && (!cfl || cfl.reviewing));
  const close = () => !pending && setDialog(null);
  const sessionAlert = !valid && (
    <div role="alert">
      Session unavailable.{" "}
      {props.sessionState === "expired" && (
        <a href={props.loginHref} target="_blank" rel="noopener noreferrer">
          Sign in in a new tab
        </a>
      )}{" "}
      {btn("Check session", props.onSessionRefresh)}
    </div>
  );
  const dir = (kind: Kind, items: ManagedRef[]) => (
    <section aria-labelledby={`${kind}-heading`}>
      <h2 id={`${kind}-heading`}>{cap(kind)}</h2>
      {!items.length ? (
        <p>{`No ${kind} yet.`}</p>
      ) : (
        <ul style={{ listStyle: "none", margin: 0, padding: 0 }}>
          {items.map((item) => {
            const op: Op = item.archived_at ? "restore" : "archive";
            const cat = kind === "categories";
            const open = (o: Op) => () =>
              setDialog({ kind, op: o, item, draft: item.name, error: null });
            const meta = cat ? `${grp(item)} · ${status(item)} · ` : "";
            const tog = () => run({ kind, op, item });
            const noDel = off || item.in_use;
            return (
              <li key={item.id} style={{ paddingBlock: 8 }}>
                <Group justify="space-between" wrap="wrap" gap="xs">
                  <div>
                    <strong>{item.name}</strong>
                    <div>{`${meta}${item.in_use ? "In use" : "Unused"}`}</div>
                  </div>
                  <Group gap="xs">
                    {btn("Rename", open("rename"), "", off)}
                    {cat && btn(cap(op), tog, "", off)}
                    {btn("Delete", open("delete"), "danger", noDel)}
                  </Group>
                </Group>
              </li>
            );
          })}
        </ul>
      )}
    </section>
  );
  let [title, body] = ["", ""];
  if (dialog) {
    const { op, kind, item, draft } = dialog;
    const chg = op === "rename" ? `Rename to "${draft}"` : cap(op);
    title = cfl
      ? "Concurrent change detected"
      : `${cap(op)} ${lbl(kind)}${del ? "?" : ""}`;
    body = cfl
      ? cflText(kind, item, saved, chg)
      : del
        ? `Permanently delete "${item.name}"?`
        : kind === "categories"
          ? `Group: ${grp(item)} (immutable).`
          : "";
  }
  const onSubmit = (e: FormEvent) => {
    e.preventDefault();
    if (dialog && !pending && !cfl && dialog.op === "rename")
      saveRename(dialog, dialog.draft, dialog.item.etag);
  };
  const onDraft = (draft: string) =>
    dialog && setDialog({ ...dialog, draft, error: null, match: null });
  const m = dialog?.match;
  const onRestore = () =>
    m && run({ kind: "categories", op: "restore", item: m }, m.etag);
  const onDel = () => dialog && run(dialog);
  const loadErr = stale
    ? "Outcome uncertain. Could not refresh references."
    : "Could not load references.";
  const closeBtn = { "aria-label": "Close dialog", disabled: pending };
  const onCfl = {
    discard: saved ? () => void finish("ok", "Loaded saved version.") : close,
    review: () =>
      dialog && setDialog({ ...dialog, conflict: { ...cfl, reviewing: true } }),
    apply: () => {
      if (!dialog || !saved) return;
      if (dialog.op === "rename") saveRename(dialog, dialog.draft, saved.etag);
      else run({ ...dialog, item: saved }, saved.etag);
    },
    retry: () => dialog && void refresh(dialog, dialog.draft),
  };
  return (
    <Stack gap="lg" maw={680} w="100%">
      {!dialog && sessionAlert}
      {valid && refs.status === "error" ? (
        <div role="alert">
          {loadErr} {btn("Retry", () => void refs.refetch(), "primary")}
        </div>
      ) : (
        banner[1] && (
          <p role={banner[0] === "ok" ? "status" : "alert"}>{banner[1]}</p>
        )
      )}
      {dir("categories", refs.data?.categories ?? [])}
      {dir("counterparties", refs.data?.counterparties ?? [])}
      <Modal
        opened={dialog !== null}
        onClose={close}
        title={title}
        trapFocus
        returnFocus
        closeOnEscape={!pending}
        closeOnClickOutside={!pending}
        transitionProps={{ duration: 0 }}
        closeButtonProps={closeBtn}
      >
        {dialog && (
          <form noValidate onSubmit={onSubmit}>
            <Stack gap="sm">
              {sessionAlert}
              {body && <p>{body}</p>}
              {showName && (
                <TextInput
                  label="New name"
                  value={dialog.draft}
                  error={dialog.error}
                  disabled={pending}
                  onChange={(e) => !pending && onDraft(e.currentTarget.value)}
                />
              )}
              {!showName && dialog.error && <p role="alert">{dialog.error}</p>}
              {m && btn("Restore category", onRestore, "", off)}
              {delOff && <p role="alert">In use; cannot delete.</p>}
              <Group gap="sm" justify="flex-end">
                {cfl ? (
                  <ConflictActions
                    cfl={cfl}
                    retryOff={!valid}
                    applyOff={off || delOff}
                    pending={pending}
                    on={onCfl}
                  />
                ) : (
                  <>
                    {btn("Cancel", close, "", pending)}
                    {del
                      ? btn("Delete", onDel, "dangerFill", actOff, pending)
                      : btn("Save name", undefined, "submit", actOff, pending)}
                  </>
                )}
              </Group>
            </Stack>
          </form>
        )}
      </Modal>
    </Stack>
  );
}
