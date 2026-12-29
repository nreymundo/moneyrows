import { Button, Group, Modal, Stack, TextInput } from "@mantine/core";
import {
  useMutation,
  useQuery,
  useQueryClient,
  type QueryClient,
} from "@tanstack/react-query";
import { useEffect, useState, type FormEvent } from "react";
import { api } from "../../api/client.ts";
import type { components } from "../../api/generated/types.ts";
import {
  ACCESS_DENIED_MSG,
  validateName,
  type DraftState,
} from "../entry/EntryForm.tsx";

type Kind = components["schemas"]["ReferenceKind"];
export type ManagedRef = components["schemas"]["ManagedReference"];
type Op = "rename" | "archive" | "restore" | "delete";
type Action = { kind: Kind; op: Op; item: ManagedRef; name?: string };
type Dialog = Action & {
  draft: string;
  error: string | null;
  match?: ManagedRef | null;
  conflict?: { saved?: ManagedRef; reviewing?: boolean };
};
type Session = {
  csrf: string | null;
  onSessionRefresh: () => void;
  onSessionExpired: () => void;
};
type Tone = "default" | "primary" | "danger" | "dangerFill" | "submit";
const cap = (s: string) => s[0].toUpperCase() + s.slice(1);
const LABEL = { categories: "category", counterparties: "counterparty" };
const UNCERTAIN = "Outcome uncertain. Refreshing references.";
const ERR: Record<string, string> = {
  category_exists: "Category already exists in this group.",
  category_archived: "Archived category exists in this group.",
  counterparty_exists: "Counterparty already exists.",
};
export const invalidateReferenceViews = (qc: QueryClient) =>
  Promise.all(
    ["categories", "entry-suggestions", "references", "transactions"].map((k) =>
      qc.invalidateQueries({ queryKey: [k] }),
    ),
  );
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
export const archivedMsg = (
  item: ManagedRef | undefined,
  group: string,
  c = false,
) =>
  !item
    ? ERR["category_archived"]
    : c
      ? `Archived category "${item.name}" changed elsewhere. Review and restore again.`
      : `Archived category "${item.name}" exists in ${cap(item.group ?? group)}.`;
export const deletedMsg = (k: Kind) =>
  `This ${LABEL[k]} was deleted elsewhere.`;
const usage = (r: ManagedRef) => (r.in_use ? "In use" : "Unused");
const statusOf = (r: ManagedRef) => (r.archived_at ? "Archived" : "Active");
const labeled = (k: Kind, r: ManagedRef) =>
  k === "categories" ? `${r.name} (${statusOf(r)})` : r.name;
const btn = (
  label: string,
  onClick?: () => void,
  tone: Tone = "default",
  disabled = false,
  loading = false,
) => (
  <Button
    type={tone === "submit" ? "submit" : "button"}
    variant={tone === "default" || tone === "danger" ? "default" : "filled"}
    color={tone === "danger" || tone === "dangerFill" ? "red" : "blue"}
    {...{ disabled, loading, onClick }}
  >
    {label}
  </Button>
);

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
  const { onDraftStateChange } = props;
  useEffect(() => {
    const isRen = dialog?.op === "rename" && dialog.draft !== dialog.item.name;
    onDraftStateChange(dialog?.conflict || isRen ? "dirty" : "clean");
    return () => onDraftStateChange("clean");
  }, [dialog, onDraftStateChange]);
  const refs = useQuery({
    queryKey: ["references"],
    enabled: props.csrf !== null,
    retry: false,
    queryFn: async () => {
      const r = await api.GET("/references");
      if (r.response.status === 200 && r.data) return r.data;
      if (r.response.status === 401) props.onSessionExpired();
      throw new Error("load");
    },
  });
  const finish = async (kind: string, text: string) => {
    setDialog(null);
    setBanner([kind, text]);
    await invalidateReferenceViews(qc);
  };
  const setErr = (error: string) => setDialog((c) => (c ? { ...c, error } : c));
  const refresh = async (act: Action, draft: string) => {
    const { st, item: saved } = await fetchRef(act.kind, act.item.id);
    if (st === 200 && saved)
      return setDialog({ ...act, draft, error: null, conflict: { saved } });
    if (st === 200) return void finish("err", deletedMsg(act.kind));
    onAuth(st, props);
    let error: string | null = "Could not load saved version.";
    if (st === 403) error = ACCESS_DENIED_MSG;
    else if (st === 401) error = null;
    setDialog({ ...act, draft, error, conflict: {} });
  };
  const mut = useMutation({
    mutationFn: ({ act, etag }: { act: Action; etag: string }) => {
      const b =
        act.op === "rename"
          ? { name: act.name ?? "" }
          : act.op === "delete"
            ? undefined
            : { archived: act.op === "archive" };
      return sendRef(props.csrf, act.kind, { id: act.item.id, etag }, b);
    },
    onSuccess: async ({ st, code, id }, { act }) => {
      const lbl = LABEL[act.kind];
      if (st === 200 || st === 204)
        return finish("ok", `${cap(lbl)} ${act.op}d.`);
      const deny = () =>
        (dialog ? setErr : (m: string) => setBanner(["err", m]))(
          ACCESS_DENIED_MSG,
        );
      if (onAuth(st, props, deny)) return;
      if (st === 404) return finish("err", deletedMsg(act.kind));
      if (st === 412) return refresh(act, act.name ?? act.item.name);
      if (st === 409 && code.endsWith("_in_use"))
        return finish("err", `This ${lbl} is in use and cannot be deleted.`);
      if (st === 409 && code === "category_archived" && id) {
        const { st: fSt, item } = await fetchRef("categories", id);
        if (onAuth(fSt, props, deny)) return;
        const arch = fSt === 200 && item?.archived_at ? item : null;
        const grp = act.item.group ?? "expense";
        const error = arch
          ? archivedMsg(arch, grp)
          : fSt === 200
            ? item
              ? ERR["category_exists"]
              : deletedMsg("categories")
            : archivedMsg(undefined, grp);
        return setDialog((c) =>
          c && c.draft === (act.name ?? c.draft)
            ? { ...c, error, match: arch }
            : c,
        );
      }
      if (st === 409 || st === 422)
        return setErr(ERR[code] ?? "Check this name.");
      return finish("err", UNCERTAIN);
    },
    onError: () => void finish("err", UNCERTAIN),
  });
  const run = (act: Action, etag = act.item.etag) => mut.mutate({ act, etag });
  const saveRename = (act: Action, name: string, etag: string) => {
    const err = validateName(name, `${LABEL[act.kind]} name`);
    if (err) setErr(err);
    else run({ ...act, op: "rename", name }, etag);
  };
  const valid = props.sessionState === "valid";
  const pending = mut.isPending;
  const off = !valid || pending;
  const cfl = dialog?.conflict;
  const saved = cfl?.saved;
  const delOff = Boolean(
    cfl && saved && dialog?.op === "delete" && saved.in_use,
  );
  const showName = Boolean(dialog?.op === "rename" && (!cfl || cfl.reviewing));
  const close = () => setDialog(null);
  const useSaved = () => void finish("ok", "Loaded saved version.");
  const review = () =>
    dialog && setDialog({ ...dialog, conflict: { ...cfl, reviewing: true } });
  const retry = () => dialog && void refresh(dialog, dialog.draft);
  const onDraft = (draft: string) =>
    dialog && setDialog({ ...dialog, draft, error: null, match: null });
  const apply = () =>
    dialog &&
    saved &&
    (dialog.op === "rename"
      ? saveRename(dialog, dialog.draft, saved.etag)
      : run({ ...dialog, item: saved }, saved.etag));
  const restore = () =>
    dialog?.match &&
    run(
      { kind: "categories", op: "restore", item: dialog.match },
      dialog.match.etag,
    );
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
            const meta = cat
              ? `${cap(item.group ?? "expense")} · ${statusOf(item)} · `
              : "";
            const toggle = () => run({ kind, op, item });
            const noDel = off || item.in_use;
            return (
              <li key={item.id} style={{ paddingBlock: 8 }}>
                <Group justify="space-between" wrap="wrap" gap="xs">
                  <div>
                    <strong>{item.name}</strong>
                    <div>{`${meta}${usage(item)}`}</div>
                  </div>
                  <Group gap="xs">
                    {btn("Rename", open("rename"), "default", off)}
                    {cat && btn(cap(op), toggle, "default", off)}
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
  let primary: ReturnType<typeof btn> | null = null;
  if (dialog) {
    const { op, kind, item, draft } = dialog;
    const chg = op === "rename" ? `Rename to "${draft}"` : cap(op);
    title = cfl
      ? "Concurrent change detected"
      : `${cap(op)} ${LABEL[kind]}${op === "delete" ? "?" : ""}`;
    if (cfl && saved) {
      body = `Reviewed: ${labeled(kind, item)}. Saved: ${labeled(kind, saved)} (${usage(saved)}). Your change: ${chg}.`;
      primary = cfl.reviewing
        ? btn("Apply my changes", apply, "primary", off || delOff, pending)
        : btn("Review my changes", review, "primary");
    } else if (cfl) {
      body = `Your pending change (${chg}) is kept. Refresh to inspect the saved version.`;
      primary = btn("Retry refresh", retry, "primary", !valid);
    } else if (op === "delete") {
      body = `Permanently delete "${item.name}"?`;
      primary = btn("Delete", () => run(dialog), "dangerFill", !valid, pending);
    } else {
      const grp = cap(item.group ?? "expense");
      body = kind === "categories" ? `Group: ${grp} (immutable).` : "";
      primary = btn("Save name", undefined, "submit", !valid, pending);
    }
  }
  const onSubmit = (e: FormEvent) => {
    e.preventDefault();
    if (dialog && !cfl && dialog.op === "rename")
      saveRename(dialog, dialog.draft, dialog.item.etag);
  };
  const leftLbl = cfl && saved ? "Use saved version" : "Cancel";
  const onLeft = cfl && saved ? useSaved : close;
  const retryLoad = () => void refs.refetch();
  return (
    <Stack gap="lg" maw={680} w="100%">
      {!dialog && sessionAlert}
      {banner[1] && (
        <p role={banner[0] === "ok" ? "status" : "alert"}>{banner[1]}</p>
      )}
      {valid && refs.status === "error" && (
        <div role="alert">
          Could not load references. {btn("Retry", retryLoad, "primary")}
        </div>
      )}
      {dir("categories", refs.data?.categories ?? [])}
      {dir("counterparties", refs.data?.counterparties ?? [])}
      <Modal
        opened={dialog !== null}
        onClose={close}
        title={title}
        trapFocus
        returnFocus
        transitionProps={{ duration: 0 }}
        closeButtonProps={{ "aria-label": "Close dialog" }}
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
                  onChange={(e) => onDraft(e.currentTarget.value)}
                />
              )}
              {!showName && dialog.error && <p role="alert">{dialog.error}</p>}
              {dialog.match && btn("Restore category", restore, "default", off)}
              {delOff && <p role="alert">In use; cannot delete.</p>}
              <Group gap="sm" justify="flex-end">
                {btn(leftLbl, onLeft)}
                {primary}
              </Group>
            </Stack>
          </form>
        )}
      </Modal>
    </Stack>
  );
}
