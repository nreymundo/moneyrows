import type { QueryClient } from "@tanstack/react-query";
import { api } from "../api/client.ts";
import type { components } from "../api/generated/types.ts";
import { formatCalendarDate, formatEurCents } from "./formatting/format.ts";
import { normName, parseAmount } from "./validation.ts";

type S = components["schemas"];
type CategoryGroup = S["CategoryGroup"];
type TransactionType = S["TransactionType"];

export const TYPES = {
  income: ["Income", "income", "Source", "Source", "from"],
  expense: ["Expense", "expense", "Merchant", "Merchant name", "at"],
  refund: ["Refund", "expense", "Refunded by", "Refunding party", "from"],
  investment_contribution: [
    "Investment contribution",
    "investment",
    "Investment provider",
    "Investment provider",
    "to",
  ],
  investment_withdrawal: [
    "Investment withdrawal",
    "investment",
    "Investment provider",
    "Investment provider",
    "from",
  ],
} as const satisfies Record<
  TransactionType,
  readonly [string, CategoryGroup, string, string, string]
>;

export type SubmittedDraft = {
  amt: string;
  date: string;
  cpId: string | null;
  cpName: string;
  cat: string;
  catName: string;
  catArchived: boolean;
  notes: string;
};

export const formatCategoryLabel = (
  name: string,
  archived: boolean,
  explicit = false,
) =>
  `${name}${explicit ? (archived ? " [Archived]" : " [Active]") : archived ? " (Archived)" : ""}`;

export const transitionTransaction = (
  kind: "trash" | "restore",
  tx: Pick<S["Transaction"], "id" | "etag">,
  csrf: string | null,
  signal: AbortSignal,
) =>
  api.POST(`/transactions/{id}/${kind}`, {
    params: { path: { id: tx.id }, header: { "If-Match": tx.etag } },
    headers: { "X-CSRF-Token": csrf ?? "" },
    signal,
  });

const TX_VIEWS = [
  "transactions",
  "entry-suggestions",
  "dashboard",
  "reports",
  "references",
];

export const invalidateTransactionViews = (qc: QueryClient) => {
  for (const k of TX_VIEWS)
    void qc
      .cancelQueries({ queryKey: [k] })
      .then(() => qc.invalidateQueries({ queryKey: [k] }));
};

const formatNotes = (v: string) => (v ? `"${v}"` : "Empty");

export const sameCounterparty = (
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
  txType: TransactionType,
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
