import { Button } from "@mantine/core";
import type { QueryClient } from "@tanstack/react-query";
import { api } from "../api/client.ts";
import type { components } from "../api/generated/types.ts";

export type RefKind = components["schemas"]["ReferenceKind"];
export type ManagedRef = components["schemas"]["ManagedReference"];
export type Cfl = { saved?: ManagedRef | undefined; reviewing?: boolean };

export const cap = (s: string) => s[0].toUpperCase() + s.slice(1);
export const lbl = (k: RefKind) =>
  k === "categories" ? "category" : "counterparty";
export const REF_ERR: Record<string, string> = {
  category_exists: "Category already exists in this group.",
  category_archived: "Archived category exists in this group.",
  counterparty_exists: "Counterparty already exists.",
};
const KEYS = [
  "categories",
  "entry-suggestions",
  "references",
  "transactions",
  "reports",
];

export const invalidateReferenceViews = (qc: QueryClient) =>
  Promise.all(KEYS.map((k) => qc.invalidateQueries({ queryKey: [k] })));

export const fetchRef = async (kind: RefKind, id: string) => {
  const r = await api.GET("/references").catch(() => null);
  const item = r?.data?.[kind].find((x) => x.id === id);
  return { st: r?.response.status ?? 0, item };
};

export const sendRef = async (
  csrf: string | null,
  kind: RefKind,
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

export const archivedMsg = (group: string, item?: ManagedRef | null) =>
  item
    ? `Archived category "${item.name}" exists in ${cap(item.group ?? group)}.`
    : REF_ERR["category_archived"];

export const deletedMsg = (k: RefKind) =>
  `This ${lbl(k)} was deleted elsewhere.`;

export const refStatus = (r: ManagedRef) =>
  r.archived_at ? "Archived" : "Active";

const refLbl = (k: RefKind, r: ManagedRef) =>
  k === "categories" ? `${r.name} (${refStatus(r)})` : r.name;

export const cflText = (k: RefKind, i: ManagedRef, s?: ManagedRef, chg = "") =>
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
