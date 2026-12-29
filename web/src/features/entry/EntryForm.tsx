import {
  Button,
  NativeSelect,
  Stack,
  Textarea,
  TextInput,
} from "@mantine/core";
import { useForm } from "@mantine/form";
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { useEffect, useRef, useState, type FormEvent } from "react";
import { api } from "../../api/client.ts";
import type { components } from "../../api/generated/types.ts";

type S = components["schemas"];
type F = "amt" | "date" | "cp" | "cat" | "notes";
type Notice = ["" | "ok" | "err" | "uncertain", string];

const ORDER: F[] = ["amt", "date", "cp", "cat", "notes"];
const FMAP: Record<string, F> = {
  amount_cents: "amt",
  transaction_date: "date",
  category_id: "cat",
  notes: "notes",
};

export const localToday = (d = new Date()): string =>
  `${String(d.getDate()).padStart(2, "0")}/${String(d.getMonth() + 1).padStart(2, "0")}/${d.getFullYear()}`;

const normName = (raw: string) =>
  raw
    .replace(/^\p{White_Space}+|\p{White_Space}+$/gu, "")
    .replace(/\p{White_Space}+/gu, " ")
    .normalize("NFC");

export const validateName = (raw: string, label: string): string | null => {
  if (raw.includes("\0")) return `Enter a valid ${label}.`;
  const s = normName(raw);
  return !s
    ? `Enter a ${label}.`
    : [...s].length > 200
      ? "Max 200 chars."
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

const formatEurCents = (c: number): string =>
  `€${String(Math.trunc(c / 100)).replace(/\B(?=(\d{3})+(?!\d))/g, ",")}.${String(c % 100).padStart(2, "0")}`;

export const parseDate = (raw: string): string | null => {
  const m = /^(\d{2})\/(\d{2})\/(\d{4})$/.exec(raw.trim());
  if (!m) return null;
  const iso = `${m[3]}-${m[2]}-${m[1]}`;
  const dt = new Date(`${iso}T00:00:00Z`);
  if (Number.isNaN(dt.getTime()) || !dt.toISOString().startsWith(iso))
    return null;
  return iso >= "1900-01-01" && iso <= "2100-12-31" ? iso : null;
};

export const validateNotes = (raw: string): string | null => {
  if (raw.includes("\0")) return "Invalid notes.";
  return [...raw].length > 4000 ? "Max 4,000 chars." : null;
};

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
  txType: string;
  typeOptions: Array<{ value: string; label: string }>;
  emptyDesc: string | undefined;
  onTypeChange: (next: string, clearCat: () => void) => void;
  onDirtyChange: (dirty: boolean) => void;
  onSessionRefresh: () => void;
  onSessionExpired: () => void;
}) {
  const qc = useQueryClient();
  const [notesOpen, setNotesOpen] = useState(false);
  const [notice, setNotice] = useState<Notice>(["", ""]);
  const [focusField, setFocusField] = useState<F | null>(null);
  const keyRef = useRef<string | null>(null);
  const formRef = useRef<HTMLFormElement>(null);
  const statusRef = useRef<HTMLParagraphElement>(null);
  const isExpense = p.txType === "expense";

  const form = useForm<Record<F, string>>({
    mode: "controlled",
    initialValues: blank(),
    validateInputOnBlur: true,
    validate: {
      amt: (v) => {
        const r = parseAmount(v);
        return typeof r === "string" ? r : null;
      },
      date: (v) => (parseDate(v) ? null : "Enter DD/MM/YYYY (1900–2100)."),
      cp: (v) =>
        validateName(v, isExpense ? "merchant name" : "counterparty name"),
      cat: (v) =>
        p.categories.some((c) => c.id === v) ? null : "Select a category.",
      notes: validateNotes,
    },
  });

  const uncertain = notice[0] === "uncertain";
  const { onDirtyChange } = p;
  const dirty = form.isDirty() || uncertain;
  useEffect(() => {
    onDirtyChange(dirty);
    return () => onDirtyChange(false);
  }, [dirty, onDirtyChange]);

  const catId = p.categories.some((c) => c.id === form.values.cat)
    ? form.values.cat
    : "";
  const focusOn = (f?: F) => {
    if (!f) return;
    if (f === "notes") setNotesOpen(true);
    setFocusField(f);
  };
  const failUncertain = () =>
    setNotice([
      "uncertain",
      "Could not confirm save. Check history before re-entering.",
    ]);

  const save = useMutation({
    networkMode: "always",
    retry: false,
    mutationFn: (v: {
      key: string;
      body: S["CreateTransactionRequest"];
      summary: string;
    }) =>
      api.POST("/transactions", {
        params: { header: { "Idempotency-Key": v.key } },
        headers: { "X-CSRF-Token": p.csrf ?? "" },
        body: v.body,
      }),
    onSuccess: (r, v) => {
      const code = r.response.status;
      if ((code === 201 || code === 200) && r.data?.id) {
        keyRef.current = null;
        setNotesOpen(false);
        setFocusField(null);
        form.setInitialValues(blank());
        form.reset();
        return setNotice(["ok", v.summary]);
      }
      if (code >= 500) return failUncertain();
      setNotice(["", ""]);
      if (code === 401) return p.onSessionExpired();
      if (code === 403) p.onSessionRefresh();
      let first: F | undefined;
      for (const e of (r.error as S["Problem"] | undefined)?.errors ?? []) {
        const f =
          FMAP[e.field] ??
          (e.field.startsWith("counterparty") ? "cp" : undefined);
        if (!f) continue;
        const msg =
          e.code === "invalid_category"
            ? "Selected category is unavailable."
            : "Check this value.";
        form.setFieldError(f, msg);
        if (!first || ORDER.indexOf(f) < ORDER.indexOf(first)) first = f;
        if (f === "cat")
          void qc.invalidateQueries({ queryKey: ["categories"] });
      }
      if (first) return focusOn(first);
      const msg =
        code === 403
          ? "Access denied."
          : code === 409
            ? "Submission conflicted."
            : "Could not save expense.";
      setNotice(["err", msg]);
    },
    onError: failUncertain,
  });

  const locked = !p.valid || uncertain || save.isPending;
  const canSave = !locked && p.csrf !== null && p.categoriesReady && isExpense;

  useEffect(() => {
    if (notice[0] === "ok" && notice[1])
      statusRef.current?.scrollIntoView?.({ block: "nearest" });
  }, [notice]);

  useEffect(() => {
    if (!focusField || locked) return;
    const el = formRef.current?.elements.namedItem(focusField);
    if (el instanceof HTMLElement) {
      el.focus();
      setFocusField(null);
    }
  }, [focusField, locked, notesOpen]);

  const fp = (f: F) => ({
    ...form.getInputProps(f),
    name: f,
    disabled: locked,
    onChange: (e: { currentTarget: { value: string } }) => {
      setNotice(["", ""]);
      form.setFieldValue(f, e.currentTarget.value);
    },
  });

  const onSubmit = (e: FormEvent<HTMLFormElement>) => {
    e.preventDefault();
    if (!canSave) return;
    setNotice(["", ""]);
    const res = form.validate();
    if (res.hasErrors)
      return focusOn(ORDER.find((k) => Boolean(res.errors[k])));
    if (typeof navigator !== "undefined" && navigator.onLine === false)
      return setNotice(["err", "You are offline. Reconnect and try again."]);
    const v = form.getValues();
    const cents = parseAmount(v.amt) as number;
    const isoDate = parseDate(v.date);
    if (!isoDate) return;
    keyRef.current ??= crypto.randomUUID().toLowerCase();
    const cat = p.categories.find((c) => c.id === catId)?.name ?? "";
    save.mutate({
      key: keyRef.current,
      body: {
        type: "expense",
        amount_cents: cents,
        currency: "EUR",
        transaction_date: isoDate,
        category_id: catId,
        counterparty_name: v.cp,
        ...(v.notes ? { notes: v.notes } : {}),
      },
      summary: `Saved ${formatEurCents(cents)} at ${normName(v.cp)} in ${cat}.`,
    });
  };

  return (
    <form ref={formRef} noValidate onSubmit={onSubmit}>
      <Stack gap="sm">
        {notice[1] && (
          <p ref={statusRef} role={notice[0] === "ok" ? "status" : "alert"}>
            {notice[1]}
          </p>
        )}
        <TextInput label="Amount (EUR)" inputMode="decimal" {...fp("amt")} />
        <NativeSelect
          label="Transaction type"
          value={p.txType}
          disabled={locked}
          data={p.typeOptions}
          onChange={(e) => {
            setNotice(["", ""]);
            p.onTypeChange(e.currentTarget.value, () =>
              form.setFieldValue("cat", ""),
            );
          }}
        />
        <TextInput
          label="Transaction date"
          placeholder="DD/MM/YYYY"
          {...fp("date")}
        />
        <TextInput
          label={isExpense ? "Merchant" : "Counterparty"}
          {...fp("cp")}
        />
        <NativeSelect
          label="Category"
          description={p.emptyDesc}
          {...fp("cat")}
          value={catId}
          data={[
            { value: "", label: "Select a category" },
            ...p.categories.map((c) => ({ value: c.id, label: c.name })),
          ]}
        />
        <Button
          type="button"
          variant="subtle"
          aria-expanded={notesOpen}
          disabled={locked}
          onClick={() => setNotesOpen((o) => !o)}
        >
          {notesOpen ? "Hide notes" : "Add notes"}
        </Button>
        {notesOpen && <Textarea label="Notes" {...fp("notes")} />}
        <Button type="submit" disabled={!canSave} loading={save.isPending}>
          Save expense
        </Button>
      </Stack>
    </form>
  );
}
