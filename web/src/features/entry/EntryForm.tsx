import {
  Button,
  Combobox,
  Drawer,
  Group,
  Input,
  Modal,
  NativeSelect,
  Stack,
  Textarea,
  TextInput,
  useCombobox,
} from "@mantine/core";
import { useForm } from "@mantine/form";
import {
  useMutation,
  useQueryClient,
  type QueryClient,
} from "@tanstack/react-query";
import {
  useCallback,
  useEffect,
  useId,
  useRef,
  useState,
  type FormEvent,
  type ReactNode,
} from "react";
import { api } from "../../api/client.ts";
import type { components } from "../../api/generated/types.ts";
import {
  formatAmountInput,
  formatCalendarDate,
  formatEurCents,
  localToday,
} from "../../shared/formatting/format.ts";

export type DraftState = "clean" | "dirty" | "uncertain";

const ABANDON_WARNING =
  "This transaction may already have been saved. Leaving or abandoning clears this entry and its submission key from memory. Check history before re-entering to avoid a duplicate.";

const EDIT_ABANDON_WARNING =
  "Your edit may already have been saved. Leaving clears your unsaved changes from memory. Check transaction history before editing again.";

export const abandonWarning = (isEdit: boolean) =>
  isEdit ? EDIT_ABANDON_WARNING : ABANDON_WARNING;

export const leaveDraftConfirm = (uncertain: boolean, isEdit: boolean) => ({
  title: uncertain ? "Abandon uncertain save?" : "Discard unsaved changes?",
  body: uncertain
    ? abandonWarning(isEdit)
    : "Your draft is kept only in memory and will be lost if you leave or reload this page.",
  cancelLabel: uncertain ? "Cancel" : "Keep editing",
  confirmLabel: uncertain ? "Abandon" : "Discard",
  danger: true,
});

export const ACCESS_DENIED_MSG =
  "Access denied for this request. Confirm your session and origin before trying again.";

export function ConfirmModal(p: {
  opened: boolean;
  title: string;
  body?: string;
  children?: ReactNode;
  cancelLabel?: string;
  confirmLabel: string;
  danger?: boolean;
  busy?: boolean;
  confirmDisabled?: boolean;
  fullScreen?: boolean;
  returnFocus?: boolean;
  onCancel: () => void;
  onConfirm: () => void;
}) {
  const busy = Boolean(p.busy);
  return (
    <Modal
      opened={p.opened}
      onClose={() => !busy && p.onCancel()}
      title={p.title}
      fullScreen={Boolean(p.fullScreen)}
      centered={p.fullScreen === false}
      trapFocus
      returnFocus={p.returnFocus ?? true}
      closeOnEscape={!busy}
      closeOnClickOutside={!busy}
      transitionProps={{ duration: 0 }}
      closeButtonProps={{ "aria-label": "Close dialog", disabled: busy }}
    >
      <Stack gap="sm" style={{ overflowWrap: "anywhere" }}>
        {p.body && <p>{p.body}</p>}
        {p.children}
        <Group gap="sm" justify="flex-end">
          <Button
            type="button"
            variant="default"
            disabled={busy}
            onClick={p.onCancel}
          >
            {p.cancelLabel ?? "Cancel"}
          </Button>
          <Button
            type="button"
            color={p.danger ? "red" : undefined}
            disabled={Boolean(p.confirmDisabled) || busy}
            loading={busy}
            onClick={p.onConfirm}
          >
            {p.confirmLabel}
          </Button>
        </Group>
      </Stack>
    </Modal>
  );
}

type S = components["schemas"];
type F = "amt" | "date" | "cp" | "cat" | "notes";
type Submission = {
  key: string;
  body: S["CreateTransactionRequest"];
  summary: string;
  draft: SubmittedDraft;
};
export type SubmittedDraft = Omit<EditDraft, "dirty" | "cp">;
export type ConfirmedEntry = {
  id: string;
  summary: string;
  type: S["TransactionType"];
  draft: SubmittedDraft;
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
  "references",
];
export const invalidateTransactionViews = (qc: QueryClient) => {
  for (const k of TX_VIEWS)
    void qc
      .cancelQueries({ queryKey: [k] })
      .then(() => qc.invalidateQueries({ queryKey: [k] }));
};

const SAVE_TIMEOUT_MS = 15_000;
const UNCERTAIN_MSG =
  "Save outcome is uncertain. This transaction may have been saved; reloading or closing loses this retry. Retry sends the exact same entry safely.";

export async function withTimeout<T>(
  fn: (signal: AbortSignal) => Promise<T>,
  outer?: AbortSignal,
): Promise<T> {
  const c = new AbortController();
  const t = window.setTimeout(() => c.abort(), SAVE_TIMEOUT_MS);
  try {
    return await fn(outer ? AbortSignal.any([c.signal, outer]) : c.signal);
  } finally {
    window.clearTimeout(t);
  }
}

export function useRetryCooldown() {
  const [seconds, setSeconds] = useState(0);
  useEffect(() => {
    if (seconds <= 0) return;
    const t = window.setTimeout(() => setSeconds(0), seconds * 1000);
    return () => window.clearTimeout(t);
  }, [seconds]);
  const start = useCallback((header: string | null) => {
    const w = parseRetryAfter(header) ?? 0;
    setSeconds(w);
    return w;
  }, []);
  const clear = useCallback(() => setSeconds(0), []);
  return { seconds, start, clear };
}

const ORDER: F[] = ["amt", "date", "cp", "cat", "notes"];
const FMAP: Record<string, F> = {
  amount_cents: "amt",
  transaction_date: "date",
  category_id: "cat",
  counterparty_id: "cp",
  counterparty_name: "cp",
  notes: "notes",
};

export type EditDraft = Record<F, string> & {
  dirty: boolean;
  cpId: string | null;
  cpName: string;
  catName: string;
  catArchived: boolean;
};
export type EditAdapter = {
  initial: Record<F, string>;
  initialCp: S["Counterparty"];
  retainedCat: S["ActiveCategory"] | null;
  locked: boolean;
  canSubmit: boolean;
  saving: boolean;
  submitLabel: string;
  onDraftChange: (d: EditDraft) => void;
  onSubmitValues: (
    b: S["CreateTransactionRequest"],
    onErr: (p?: S["Problem"]) => boolean,
  ) => void;
  extraFooter?: ReactNode;
};

export const normName = (raw: string) =>
  raw
    .replace(/^\p{White_Space}+|\p{White_Space}+$/gu, "")
    .replace(/\p{White_Space}+/gu, " ")
    .normalize("NFC");

const foldSearch = (raw: string) => normName(raw).toLocaleLowerCase();

export const validateName = (raw: string, label: string): string | null => {
  const s = normName(raw);
  if (!s)
    return `Enter ${/^[aeiou]/i.test(label) ? "an" : "a"} ${label.toLowerCase()}.`;
  return [...s].length > 200
    ? `${label} must be 200 characters or fewer.`
    : null;
};

export const parseAmount = (raw: string): number | string => {
  const s = raw.trim();
  const m = /^(?:(\d+)(?:[.,](\d+))?|[.,](\d+))$/.exec(s);
  const f = m?.[2] ?? m?.[3] ?? "";
  if (!s) return "Enter an amount.";
  if (!m) return "Enter €0.01–€9,999,999.99.";
  if (f.length > 2) return "Use at most two decimal places.";
  const w = (m[1] ?? "0").replace(/^0+/, "") || "0";
  const c = w.length > 7 ? 0 : Number(w) * 100 + Number(f.padEnd(2, "0"));
  return c >= 1 && c <= 999_999_999 ? c : "Must be €0.01–€9,999,999.99.";
};

export const parseDate = (raw: string): string | null => {
  const m = /^(\d{2})\/(\d{2})\/(\d{4})$/.exec(raw.trim());
  if (!m) return null;
  const iso = `${m[3]}-${m[2]}-${m[1]}`;
  const dt = new Date(`${iso}T00:00:00Z`);
  if (Number.isNaN(dt.getTime()) || !dt.toISOString().startsWith(iso))
    return null;
  return iso >= "1900-01-01" && iso <= "2100-12-31" ? iso : null;
};

export const validateDate = (raw: string): string | null =>
  parseDate(raw) ? null : "Enter DD/MM/YYYY (1900–2100).";

export const validateNotes = (raw: string): string | null =>
  [...raw].length > 4000 ? "Max 4,000 chars." : null;

export const parseRetryAfter = (
  header: string | null,
  now = Date.now(),
): number | null => {
  const raw = header?.trim();
  if (!raw) return null;
  if (/^\d+$/.test(raw)) return Number(raw);
  const ms = Date.parse(raw);
  return Number.isNaN(ms) ? null : Math.max(0, Math.ceil((ms - now) / 1000));
};

export const retryAfterMsg = (w: number) =>
  w
    ? `Too many requests. Wait ${w}s before retrying.`
    : "Too many requests. Wait a moment and try again.";

const blank = (): Record<F, string> => ({
  amt: "",
  date: localToday(),
  cp: "",
  cat: "",
  notes: "",
});

export default function EntryForm(p: {
  csrf: string | null;
  valid: boolean;
  categoriesReady: boolean;
  categories: S["ActiveCategory"][];
  recentCategories: S["ActiveCategory"][];
  recentCounterparties: S["Counterparty"][];
  counterparties: S["Counterparty"][];
  txType: S["TransactionType"];
  typeMeta: { role: string; roleErr: string; prep: string };
  typeOptions: Array<{ value: string; label: string }>;
  emptyDesc: string | undefined;
  onTypeChange: (next: S["TransactionType"], clearCat: () => void) => void;
  onTypeReset: () => void;
  onDraftStateChange: (state: DraftState) => void;
  onSessionRefresh: () => void;
  onSessionExpired: () => void;
  onConfirmed?: ((c: ConfirmedEntry) => void) | undefined;
  onNextDraft?: (() => void) | undefined;
  edit?: EditAdapter | undefined;
}) {
  const qc = useQueryClient();
  const catFieldId = useId();
  const [notesOpen, setNotesOpen] = useState(Boolean(p.edit));
  const [sheetOpen, setSheetOpen] = useState(false);
  const [catSearch, setCatSearch] = useState("");
  const [selectedCp, setSelectedCp] = useState<S["Counterparty"] | null>(
    p.edit ? p.edit.initialCp : null,
  );
  const [uncertainSub, setUncertainSub] = useState<Submission | null>(null);
  const [conflict, setConflict] = useState(false);
  const cooldown = useRetryCooldown();
  const [abandonOpen, setAbandonOpen] = useState(false);
  const [errMsg, setErrMsg] = useState("");
  const [focusField, setFocusField] = useState<F | null>(null);
  const keyRef = useRef<string | null>(null);
  const sheetOpenRef = useRef(false);
  const formRef = useRef<HTMLFormElement>(null);
  const setSheet = (open: boolean) => {
    sheetOpenRef.current = open;
    setSheetOpen(open);
  };
  const combobox = useCombobox({
    onDropdownClose: () => combobox.resetSelectedOption(),
  });

  const form = useForm<Record<F, string>>({
    mode: "controlled",
    initialValues: p.edit ? p.edit.initial : blank(),
    validateInputOnBlur: true,
    validate: {
      amt: (v) => {
        const r = parseAmount(v);
        return typeof r === "string" ? r : null;
      },
      date: validateDate,
      cp: (v) => validateName(v, p.typeMeta.roleErr),
      cat: (v) =>
        p.categories.some((c) => c.id === v) || p.edit?.retainedCat?.id === v
          ? null
          : "Select a category.",
      notes: validateNotes,
    },
  });

  const uncertain = uncertainSub !== null;

  const retainedCat = p.edit?.retainedCat ?? null;
  const catId =
    p.categories.some((c) => c.id === form.values.cat) ||
    retainedCat?.id === form.values.cat
      ? form.values.cat
      : "";
  const focusOn = (f?: F) => {
    if (!f) return;
    if (f === "notes") setNotesOpen(true);
    setFocusField(f);
  };
  const resetDraft = () => {
    keyRef.current = null;
    setUncertainSub(null);
    setConflict(false);
    cooldown.clear();
    setAbandonOpen(false);
    setNotesOpen(false);
    setSheet(false);
    setCatSearch("");
    setSelectedCp(null);
    setFocusField(null);
    form.setInitialValues(blank());
    form.reset();
    p.onTypeReset();
  };
  const failUncertain = (v: Submission) => {
    setUncertainSub(v);
    setConflict(false);
    setErrMsg("");
  };

  const save = useMutation({
    networkMode: "always",
    retry: false,
    mutationFn: (v: Submission) =>
      withTimeout((signal) =>
        api.POST("/transactions", {
          params: { header: { "Idempotency-Key": v.key } },
          headers: { "X-CSRF-Token": p.csrf ?? "" },
          body: v.body,
          signal,
        }),
      ),
    onSuccess: (r, v) => {
      const code = r.response.status;
      if ((code === 201 || code === 200) && r.data?.id) {
        resetDraft();
        invalidateTransactionViews(qc);
        setErrMsg("");
        return p.onConfirmed?.({
          id: r.data.id,
          summary: v.summary,
          type: v.body.type,
          draft: v.draft,
        });
      }
      if (code >= 500 || code === 201 || code === 200) return failUncertain(v);
      if (code === 401) return p.onSessionExpired();
      if (code === 403) {
        p.onSessionRefresh();
        return setErrMsg(ACCESS_DENIED_MSG);
      }
      if (code === 429)
        return setErrMsg(
          retryAfterMsg(cooldown.start(r.response.headers.get("Retry-After"))),
        );
      if (code === 409) {
        setUncertainSub(null);
        setConflict(true);
        return setErrMsg(
          "This submission key was already saved with different details. Check history before re-entering, or abandon this draft to start a new entry.",
        );
      }
      setUncertainSub(null);
      setConflict(false);
      setErrMsg("");
      if (applyProblemErrors(r.error)) return;
      setErrMsg("Could not save transaction.");
    },
    onError: (_err, v) => failUncertain(v),
  });

  const { onDraftStateChange } = p;
  const draftState: DraftState =
    uncertain || save.isPending
      ? "uncertain"
      : form.isDirty() || conflict
        ? "dirty"
        : "clean";
  useEffect(() => {
    onDraftStateChange(draftState);
  }, [draftState, onDraftStateChange]);

  const applyProblemErrors = (prob?: S["Problem"]) => {
    let first: F | undefined;
    const msgs: Record<string, string> = {
      invalid_category: "Selected category is unavailable.",
      invalid_counterparty: "Selected counterparty is unavailable.",
    };
    for (const e of prob?.errors ?? []) {
      const f = FMAP[e.field];
      if (!f) continue;
      form.setFieldError(f, msgs[e.code] ?? "Check this value.");
      if (!first || ORDER.indexOf(f) < ORDER.indexOf(first)) first = f;
      if (f === "cat") void qc.invalidateQueries({ queryKey: ["categories"] });
      if (e.code === "invalid_counterparty")
        void qc.invalidateQueries({ queryKey: ["entry-suggestions"] });
    }
    if (first) focusOn(first);
    return Boolean(first);
  };

  const locked =
    !p.valid || (p.edit ? p.edit.locked : uncertain || save.isPending);
  const canSubmit =
    p.valid && p.csrf !== null && !save.isPending && cooldown.seconds === 0;
  const canSave = p.edit
    ? !locked && p.edit.canSubmit && canSubmit && p.categoriesReady
    : !uncertain && canSubmit && p.categoriesReady;
  const canRetry = uncertain && canSubmit;
  const alertText = uncertain ? `${errMsg} ${UNCERTAIN_MSG}`.trim() : errMsg;

  useEffect(() => {
    if (!focusField || locked) return;
    const el = formRef.current?.elements.namedItem(focusField);
    if (el instanceof HTMLElement) {
      el.focus();
      setFocusField(null);
    }
  }, [focusField, locked, notesOpen]);

  const clearNotice = () => {
    setErrMsg("");
    p.onNextDraft?.();
  };
  const fp = (f: F) => ({
    ...form.getInputProps(f),
    name: f,
    disabled: locked,
    onChange: (e: { currentTarget: { value: string } }) => {
      clearNotice();
      form.setFieldValue(f, e.currentTarget.value);
    },
  });

  const onSubmit = (e: FormEvent<HTMLFormElement>) => {
    e.preventDefault();
    if (uncertainSub) {
      if (!canRetry) return;
      setErrMsg("");
      return save.mutate(uncertainSub);
    }
    if (!canSave) return;
    clearNotice();
    const res = form.validate();
    if (res.hasErrors)
      return focusOn(ORDER.find((k) => Boolean(res.errors[k])));
    const v = form.getValues();
    const cents = parseAmount(v.amt) as number;
    const cpBody = selectedCp
      ? { counterparty_id: selectedCp.id }
      : { counterparty_name: v.cp };
    const body: S["CreateTransactionRequest"] = {
      type: p.txType,
      amount_cents: cents,
      currency: "EUR",
      transaction_date: parseDate(v.date) ?? "",
      category_id: catId,
      ...cpBody,
      ...(v.notes ? { notes: v.notes } : {}),
    };
    if (p.edit) return p.edit.onSubmitValues(body, applyProblemErrors);
    keyRef.current ??= crypto.randomUUID();
    const cat = p.categories.find((c) => c.id === catId)?.name ?? "";
    const cpName = selectedCp?.name ?? normName(v.cp);
    save.mutate({
      key: keyRef.current,
      body,
      summary: `Saved ${formatEurCents(cents)} ${p.typeMeta.prep} ${cpName} in ${cat}.`,
      draft: {
        amt: formatAmountInput(cents),
        date: formatCalendarDate(body.transaction_date),
        cpId: selectedCp?.id ?? null,
        cpName,
        cat: catId,
        catName: cat,
        catArchived: false,
        notes: v.notes,
      },
    });
  };

  const recentCpIds = new Set(p.recentCounterparties.map((c) => c.id));
  const orderedCps = [
    ...p.recentCounterparties,
    ...p.counterparties.filter((c) => !recentCpIds.has(c.id)),
  ];
  const matchCp = (q: string) =>
    q
      ? orderedCps.filter((c) => foldSearch(c.name).includes(q)).slice(0, 8)
      : [];
  const cpMatches = selectedCp ? [] : matchCp(foldSearch(form.values.cp));

  const selectCp = (cp: S["Counterparty"]) => {
    clearNotice();
    setSelectedCp(cp);
    form.setFieldValue("cp", cp.name);
    form.clearFieldError("cp");
    combobox.closeDropdown();
  };
  const cpInputProps = form.getInputProps("cp");
  const selectedCat =
    p.categories.find((c) => c.id === catId) ??
    (retainedCat?.id === catId ? retainedCat : undefined);
  const selectedArchived = Boolean(selectedCat && selectedCat === retainedCat);
  const editOnDraft = p.edit?.onDraftChange;
  const editDirty =
    form.isDirty() || Boolean(p.edit && selectedCp?.id !== p.edit.initialCp.id);
  const catText = (name: string, archived: boolean) =>
    archived ? (
      <>
        {name} <span className="archived-tag">Archived</span>
      </>
    ) : (
      name
    );
  const editCatName = selectedCat ? selectedCat.name : "None";
  useEffect(() => {
    editOnDraft?.({
      ...form.values,
      dirty: editDirty,
      cpId: selectedCp?.id ?? null,
      cpName: selectedCp?.name ?? normName(form.values.cp),
      catName: editCatName,
      catArchived: selectedArchived,
    });
  }, [
    editOnDraft,
    editDirty,
    form.values,
    selectedCp,
    editCatName,
    selectedArchived,
  ]);
  const catDescribedBy =
    [
      form.errors["cat"] ? `${catFieldId}-error` : "",
      p.emptyDesc ? `${catFieldId}-description` : "",
    ]
      .filter(Boolean)
      .join(" ") || undefined;
  const catQuery = foldSearch(catSearch);
  const matchCat = (c: S["ActiveCategory"]) =>
    !catQuery || foldSearch(c.name).includes(catQuery);
  const recentCatIds = new Set(p.recentCategories.map((c) => c.id));
  const recentCats = p.recentCategories.filter(matchCat);
  const otherCats = p.categories.filter(
    (c) => !recentCatIds.has(c.id) && matchCat(c),
  );
  const showRetained = Boolean(retainedCat && matchCat(retainedCat));
  const renderCatButtons = (items: S["ActiveCategory"][], archived = false) => (
    <Stack gap="xs">
      {items.map((c) => {
        const active = catId === c.id;
        return (
          <Button
            key={c.id}
            className="entry-choice"
            type="button"
            fullWidth
            justify="flex-start"
            variant={active ? "filled" : "default"}
            aria-pressed={active}
            onClick={() => {
              clearNotice();
              form.setFieldValue("cat", c.id);
              form.clearFieldError("cat");
              setSheet(false);
            }}
          >
            {active && <span aria-hidden="true">✓ </span>}
            {catText(c.name, archived)}
          </Button>
        );
      })}
    </Stack>
  );

  return (
    <form ref={formRef} noValidate onSubmit={onSubmit}>
      <Stack gap="sm">
        {alertText && <p role="alert">{alertText}</p>}
        <TextInput label="Amount (EUR)" inputMode="decimal" {...fp("amt")} />
        <NativeSelect
          label="Transaction type"
          value={p.txType}
          disabled={locked}
          data={p.typeOptions}
          onChange={(e) => {
            clearNotice();
            form.clearFieldError("cp");
            p.onTypeChange(e.currentTarget.value as S["TransactionType"], () =>
              form.setFieldValue("cat", ""),
            );
          }}
        />
        <TextInput
          label="Transaction date"
          placeholder="DD/MM/YYYY"
          {...fp("date")}
        />
        <Combobox
          store={combobox}
          withinPortal={false}
          hideDetached={false}
          onOptionSubmit={(id) => {
            const match = p.counterparties.find((c) => c.id === id);
            if (match) selectCp(match);
          }}
        >
          <Combobox.Target>
            <TextInput
              {...cpInputProps}
              name="cp"
              label={p.typeMeta.role}
              disabled={locked}
              autoComplete="off"
              onChange={(e) => {
                const next = e.currentTarget.value;
                clearNotice();
                setSelectedCp(null);
                form.setFieldValue("cp", next);
                if (matchCp(foldSearch(next)).length > 0)
                  combobox.openDropdown();
                else combobox.closeDropdown();
              }}
              onFocus={() => {
                if (cpMatches.length > 0) combobox.openDropdown();
              }}
              onBlur={() => {
                combobox.closeDropdown();
                form.validateField("cp");
              }}
            />
          </Combobox.Target>
          <Combobox.Dropdown hidden={cpMatches.length === 0}>
            <Combobox.Options>
              {cpMatches.map((c) => (
                <Combobox.Option value={c.id} key={c.id}>
                  {c.name}
                </Combobox.Option>
              ))}
            </Combobox.Options>
          </Combobox.Dropdown>
        </Combobox>
        {p.recentCounterparties.length > 0 && (
          <Group
            gap="xs"
            wrap="wrap"
            role="group"
            aria-label="Recent counterparties"
          >
            {p.recentCounterparties.map((c) => {
              const active = selectedCp?.id === c.id;
              return (
                <Button
                  key={c.id}
                  className="entry-choice"
                  type="button"
                  size="sm"
                  variant={active ? "filled" : "default"}
                  aria-pressed={active}
                  disabled={locked}
                  onClick={() => selectCp(c)}
                >
                  {active && <span aria-hidden="true">✓ </span>}
                  {c.name}
                </Button>
              );
            })}
          </Group>
        )}
        <Input.Wrapper
          id={catFieldId}
          label="Category"
          labelElement="label"
          description={p.emptyDesc}
          error={form.errors["cat"]}
        >
          <Button
            id={catFieldId}
            name="cat"
            className="entry-choice"
            type="button"
            variant="default"
            fullWidth
            justify="space-between"
            aria-haspopup="dialog"
            aria-expanded={sheetOpen && !locked}
            aria-invalid={Boolean(form.errors["cat"]) || undefined}
            aria-describedby={catDescribedBy}
            disabled={locked}
            onClick={() => {
              clearNotice();
              setCatSearch("");
              setSheet(true);
            }}
            onBlur={() => {
              if (!sheetOpenRef.current) form.validateField("cat");
            }}
          >
            {selectedCat
              ? catText(selectedCat.name, selectedArchived)
              : "Select a category"}
          </Button>
        </Input.Wrapper>
        <Drawer
          opened={sheetOpen && !locked}
          onClose={() => setSheet(false)}
          position="bottom"
          title="Select category"
          size="70dvh"
          trapFocus
          returnFocus
          transitionProps={{ duration: 0 }}
          closeButtonProps={{ "aria-label": "Close category picker" }}
          styles={{
            content: {
              maxWidth: 520,
              marginInline: "auto",
              maxHeight: "85dvh",
              display: "flex",
              flexDirection: "column",
            },
            body: { overflowY: "auto", flex: 1 },
          }}
        >
          <Stack gap="sm">
            <TextInput
              aria-label="Search categories"
              placeholder="Search categories"
              value={catSearch}
              onChange={(e) => setCatSearch(e.currentTarget.value)}
            />
            {!showRetained && p.categories.length === 0 && !retainedCat ? (
              <p>{p.emptyDesc ?? "No active categories yet."}</p>
            ) : !showRetained &&
              recentCats.length === 0 &&
              otherCats.length === 0 ? (
              <p>No matching categories.</p>
            ) : (
              <>
                {showRetained && retainedCat && (
                  <div role="group" aria-labelledby="cat-retained-heading">
                    <h3 id="cat-retained-heading" className="sheet-heading">
                      Current (archived)
                    </h3>
                    {renderCatButtons([retainedCat], true)}
                  </div>
                )}
                {recentCats.length > 0 && (
                  <div role="group" aria-labelledby="cat-recent-heading">
                    <h3 id="cat-recent-heading" className="sheet-heading">
                      Recent
                    </h3>
                    {renderCatButtons(recentCats)}
                  </div>
                )}
                {otherCats.length > 0 && (
                  <div role="group" aria-labelledby="cat-all-heading">
                    <h3 id="cat-all-heading" className="sheet-heading">
                      {recentCats.length > 0 ? "All categories" : "Categories"}
                    </h3>
                    {renderCatButtons(otherCats)}
                  </div>
                )}
              </>
            )}
          </Stack>
        </Drawer>
        {!p.edit && (
          <Button
            type="button"
            variant="subtle"
            aria-expanded={notesOpen}
            disabled={locked}
            onClick={() => {
              clearNotice();
              setNotesOpen((o) => !o);
            }}
          >
            {notesOpen ? "Hide notes" : "Add notes"}
          </Button>
        )}
        {notesOpen && <Textarea label="Notes" {...fp("notes")} />}
        <Group gap="sm" justify={p.edit ? "flex-end" : undefined}>
          {p.edit?.extraFooter}
          {(!p.edit || p.edit.submitLabel) && (
            <Button
              type="submit"
              disabled={uncertain ? !canRetry : !canSave}
              loading={p.edit ? p.edit.saving : save.isPending}
            >
              {p.edit
                ? p.edit.submitLabel
                : uncertain
                  ? "Retry"
                  : "Save transaction"}
            </Button>
          )}
          {!p.edit && (uncertain || conflict) && (
            <Button
              type="button"
              variant="default"
              disabled={save.isPending}
              onClick={() => setAbandonOpen(true)}
            >
              Abandon
            </Button>
          )}
        </Group>
      </Stack>
      <ConfirmModal
        opened={abandonOpen}
        title={
          uncertain ? "Abandon uncertain save?" : "Abandon conflicted draft?"
        }
        body={ABANDON_WARNING}
        confirmLabel="Confirm abandon"
        danger
        onCancel={() => setAbandonOpen(false)}
        onConfirm={() => {
          resetDraft();
          setErrMsg("");
        }}
      />
    </form>
  );
}
