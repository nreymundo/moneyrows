import {
  Button,
  Combobox,
  Drawer,
  Group,
  Input,
  NativeSelect,
  Stack,
  Textarea,
  TextInput,
  useCombobox,
} from "@mantine/core";
import { useForm } from "@mantine/form";
import { useMutation, useQueryClient } from "@tanstack/react-query";
import {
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
import {
  abandonWarning,
  ACCESS_DENIED_MSG,
  ConfirmModal,
  retryAfterMsg,
  useRetryCooldown,
  withTimeout,
  type DraftState,
} from "../../shared/interactions.tsx";
import {
  invalidateTransactionViews,
  type SubmittedDraft,
} from "../../shared/transactions.tsx";
import {
  normName,
  parseAmount,
  parseDate,
  validateDate,
  validateName,
} from "../../shared/validation.ts";

type S = components["schemas"];
type F = "amt" | "date" | "cp" | "cat" | "notes";
type Submission = {
  key: string;
  body: S["CreateTransactionRequest"];
  summary: string;
  draft: SubmittedDraft;
};
export type ConfirmedEntry = {
  id: string;
  summary: string;
  type: S["TransactionType"];
  draft: SubmittedDraft;
};

const UNCERTAIN_MSG =
  "Save outcome is uncertain. This transaction may have been saved; reloading or closing loses this retry. Retry sends the exact same entry safely.";

const ORDER: F[] = ["amt", "date", "cp", "cat", "notes"];
const FMAP: Record<string, F> = {
  amount_cents: "amt",
  transaction_date: "date",
  category_id: "cat",
  counterparty_id: "cp",
  counterparty_name: "cp",
  notes: "notes",
};

export type EditDraft = SubmittedDraft & {
  dirty: boolean;
  cp: string;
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

const foldSearch = (raw: string) => normName(raw).toLocaleLowerCase();

export const validateNotes = (raw: string): string | null =>
  [...raw].length > 4000 ? "Max 4,000 chars." : null;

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
        body={abandonWarning(false)}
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
