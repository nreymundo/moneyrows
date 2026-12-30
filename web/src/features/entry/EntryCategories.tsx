import { Button, Group, NativeSelect, Stack, TextInput } from "@mantine/core";
import { useForm } from "@mantine/form";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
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
import EntryForm, {
  abandonWarning,
  ACCESS_DENIED_MSG,
  ConfirmModal,
  validateName,
  type ConfirmedEntry,
  type DraftState,
  type EditAdapter,
} from "./EntryForm.tsx";
import * as refApi from "../references/ReferencesView.tsx";

type CategoryGroup = components["schemas"]["CategoryGroup"];
type TransactionType = components["schemas"]["TransactionType"];
type Problem = components["schemas"]["Problem"];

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
const TYPE_OPTIONS = (Object.keys(TYPES) as TransactionType[]).map((value) => ({
  value,
  label: TYPES[value][0],
}));

const GROUPS: Record<CategoryGroup, string> = {
  income: "Income",
  expense: "Expense",
  investment: "Investment",
};
const GROUP_OPTIONS = (Object.keys(GROUPS) as CategoryGroup[]).map((value) => ({
  value,
  label: GROUPS[value],
}));
const ERRORS: Record<string, string> = {
  required: "Enter a category name.",
  too_long: "Category name must be 200 characters or fewer.",
  invalid_name: "Enter a valid category name.",
  category_exists: "A category with this name already exists in this group.",
};

const nameErr = (p?: Problem) => {
  const f = p?.errors?.find((e) => e.field === "name");
  return f ? (ERRORS[f.code] ?? "Check this value and try again.") : null;
};

export type EntrySessionProps = {
  csrf: string | null;
  sessionState: "valid" | "expired" | "error";
  loginHref: string;
  onDraftStateChange: (state: DraftState) => void;
  onSamePageSignIn: () => void;
  onSessionRefresh: () => void;
  onSessionExpired: () => void;
};

type Props = EntrySessionProps & {
  onConfirmed?: (c: ConfirmedEntry) => void;
  onNextDraft?: () => void;
  edit?: {
    txType: TransactionType;
    onTypeChange: (next: TransactionType) => void;
    formKey: string;
    draftState: DraftState;
    header?: ReactNode;
    adapter: EditAdapter;
  };
};

export default function EntryCategories(p: Props) {
  const qc = useQueryClient();
  const catHeadingId = useId();
  const [localTxType, setLocalTxType] = useState<TransactionType>("expense");
  const txType = p.edit ? p.edit.txType : localTxType;
  const setTxType = p.edit ? p.edit.onTypeChange : setLocalTxType;
  const [txState, setTxState] = useState<DraftState>("clean");
  const [fallbackOpen, setFallbackOpen] = useState(false);
  const [status, setStatus] = useState("");
  const [alert, setAlert] = useState("");
  const [uncertain, setUncertain] = useState(false);
  type CatDraft = { name: string; group: CategoryGroup };
  type Arch = refApi.Cfl & { item: refApi.ManagedRef; draft?: CatDraft };
  const [archived, setArchived] = useState<Arch | null>(null);
  const nameRef = useRef<HTMLInputElement>(null);

  const form = useForm<{ name: string; group: CategoryGroup }>({
    mode: "controlled",
    initialValues: { name: "", group: "expense" },
    validateInputOnBlur: true,
    validate: { name: (v) => validateName(v, "Category name") },
  });

  const { onDraftStateChange } = p;
  const draftState: DraftState = p.edit
    ? p.edit.draftState
    : txState === "uncertain"
      ? "uncertain"
      : txType !== "expense" || txState === "dirty" || form.isDirty()
        ? "dirty"
        : "clean";
  useEffect(() => {
    onDraftStateChange(draftState);
  }, [draftState, onDraftStateChange]);
  useEffect(() => () => onDraftStateChange("clean"), [onDraftStateChange]);

  const categories = useQuery({
    queryKey: ["categories"],
    enabled: p.csrf !== null,
    retry: false,
    queryFn: async () => {
      const r = await api.GET("/categories");
      if (r.response.status === 200 && r.data) return r.data.categories;
      if (r.response.status === 401) {
        p.onSessionExpired();
        throw new Error("Session expired.");
      }
      throw new Error("Could not load categories.");
    },
  });

  const suggestions = useQuery({
    queryKey: ["entry-suggestions"],
    enabled: p.csrf !== null,
    retry: false,
    queryFn: async ({ signal }) => {
      const r = await api.GET("/entry-suggestions", { signal });
      if (r.response.status === 200 && r.data) return r.data;
      if (r.response.status === 401) {
        p.onSessionExpired();
        throw new Error("Session expired.");
      }
      throw new Error("Could not load recent suggestions.");
    },
  });

  const clearMsg = () => {
    setStatus("");
    setAlert("");
  };
  const markUncertain = () => {
    clearMsg();
    setUncertain(true);
    void categories.refetch();
  };

  const sameForm = (d: CatDraft) =>
    form.getValues().name === d.name && form.getValues().group === d.group;
  const deny = () => setAlert(ACCESS_DENIED_MSG);
  const syncArch = async (id: string, d: CatDraft, rev?: refApi.ManagedRef) => {
    const { st, item } = await refApi.fetchRef("categories", id);
    if (refApi.onAuth(st, p, deny) || !sameForm(d)) return;
    if (st === 200 && !item?.archived_at) {
      setArchived(null);
      const msg = item
        ? `"${item.name}" is already active.`
        : refApi.deletedMsg("categories");
      return setAlert(msg);
    }
    const found = st === 200 ? item : undefined;
    if (rev) {
      setArchived({ item: rev, saved: found, draft: d });
      if (found) clearMsg();
      else setAlert("Could not refresh category. Try again.");
      return;
    }
    if (found) setArchived({ item: found });
    form.setFieldError("name", refApi.archivedMsg(d.group, found));
    nameRef.current?.focus();
  };
  const restore = useMutation({
    networkMode: "always",
    retry: false,
    mutationFn: ({ item }: { item: refApi.ManagedRef; draft: CatDraft }) =>
      refApi.sendRef(p.csrf, "categories", item, { archived: false }),
    onSuccess: async ({ st }, { item, draft }) => {
      if (st === 200) {
        setArchived(null);
        if (sameForm(draft)) {
          form.setFieldValue("name", "");
          form.clearErrors();
        }
        clearMsg();
        setStatus("Category restored.");
      } else if (refApi.onAuth(st, p, deny)) return;
      else if (st === 404) {
        setArchived(null);
        setAlert(refApi.deletedMsg("categories"));
      } else if (st === 412) await syncArch(item.id, draft, item);
      else return markUncertain();
      await refApi.invalidateReferenceViews(qc);
    },
    onError: markUncertain,
  });

  const create = useMutation({
    mutationFn: (body: { name: string; group: CategoryGroup }) =>
      api.POST("/categories", {
        headers: { "X-CSRF-Token": p.csrf ?? "" },
        body,
      }),
    onSuccess: async (r, submitted) => {
      const sameDraft = sameForm(submitted);
      const code = r.response.status;
      if (code === 201 && r.data) {
        if (sameDraft) {
          form.setFieldValue("name", "");
          form.clearErrors();
        }
        setUncertain(false);
        setArchived(null);
        setAlert("");
        setStatus("Category created.");
        await refApi.invalidateReferenceViews(qc);
        return;
      }
      if (code >= 500) return markUncertain();
      clearMsg();
      setUncertain(false);
      const cid = r.error?.code === "category_archived" && r.error.category_id;
      if (code === 409 && cid) return syncArch(cid, submitted);
      if (refApi.onAuth(code, p, deny)) return;
      const err = nameErr(r.error);
      if (err && sameDraft) {
        form.setFieldError("name", err);
        nameRef.current?.focus();
      } else
        setAlert(
          sameDraft
            ? "Could not create category. Try again."
            : "The previous category could not be created. Your changes are still here.",
        );
    },
    onError: markUncertain,
  });

  const valid = p.sessionState === "valid";
  const expired = p.sessionState === "expired";
  const [, group, role, roleErr, prep] = TYPES[txType];
  const eligible = valid
    ? (categories.data ?? []).filter((c) => c.group === group)
    : [];
  const resolveIds = <T extends { id: string }>(
    ids: string[] | undefined,
    items: T[],
  ) => {
    const byId = new Map(items.map((item) => [item.id, item]));
    return (ids ?? []).flatMap((id) => {
      const item = byId.get(id);
      return item ? [item] : [];
    });
  };
  const counterparties = valid ? (suggestions.data?.counterparties ?? []) : [];
  const recentCounterparties = valid
    ? resolveIds(suggestions.data?.recent_counterparty_ids, counterparties)
    : [];
  const recentCategories = valid
    ? resolveIds(suggestions.data?.recent_category_ids[group], eligible)
    : [];
  const categoriesReady =
    categories.isSuccess && categories.fetchStatus === "idle";
  const canCreate = p.csrf !== null && categoriesReady && !restore.isPending;
  const needsRefresh = uncertain && !categoriesReady;
  const emptyDesc =
    valid &&
    categories.isSuccess &&
    eligible.length === 0 &&
    !p.edit?.adapter.retainedCat
      ? `No active ${GROUPS[group]} categories yet.`
      : undefined;
  const sessionMsg = expired
    ? "Your session expired. Sign in to keep your draft and retry."
    : "Could not verify your session. Retry checking your session before saving.";
  const uncertainMsg = !needsRefresh
    ? "Could not confirm whether the category was saved. Check the updated list before trying again."
    : categories.isFetching
      ? "Could not confirm whether the category was saved. Refreshing categories before retry…"
      : "Could not refresh categories after an uncertain save. Refresh the list before trying again.";

  const onSubmit = (e: FormEvent<HTMLFormElement>) => {
    e.preventDefault();
    if (!canCreate) return;
    clearMsg();
    if (form.validate().hasErrors) {
      nameRef.current?.focus();
      return;
    }
    create.mutate(form.getValues());
  };
  const restOff = !canCreate || create.isPending;
  const rest = (item: refApi.ManagedRef, draft = form.getValues()) =>
    !restore.isPending && restore.mutate({ item, draft });
  const goRest = () => archived && rest(archived.item);
  const cflOn = {
    discard: () => {
      setArchived(null);
      if (!archived?.saved) return;
      setStatus("Loaded saved version.");
      void refApi.invalidateReferenceViews(qc);
    },
    review: () => setArchived((c) => c && { ...c, reviewing: true }),
    apply: () => archived?.saved && rest(archived.saved, archived.draft),
    retry: () =>
      archived?.draft &&
      void syncArch(archived.item.id, archived.draft, archived.item),
  };
  const archivedUI = !archived ? null : !archived.draft ? (
    refApi.btn("Restore category", goRest, "", restOff, restore.isPending)
  ) : (
    <Stack gap="xs" role="alert">
      <p>
        {refApi.cflText("categories", archived.item, archived.saved, "Restore")}
      </p>
      <Group gap="xs">
        <refApi.ConflictActions
          cfl={archived}
          retryOff={!valid}
          applyOff={restOff}
          pending={restore.isPending}
          on={cflOn}
        />
      </Group>
    </Stack>
  );

  return (
    <Stack gap={p.edit ? "sm" : "lg"} maw={p.edit ? undefined : 480} w="100%">
      {!valid && (
        <div role="alert">
          <p>{sessionMsg}</p>
          <Group gap="sm">
            {expired && (
              <Button
                component="a"
                href={p.loginHref}
                target="_blank"
                rel="noopener noreferrer"
              >
                Sign in in a new tab
              </Button>
            )}
            <Button
              variant={expired ? "default" : "filled"}
              onClick={p.onSessionRefresh}
            >
              {expired ? "Check session" : "Retry session check"}
            </Button>
            {expired && (
              <Button
                type="button"
                variant="subtle"
                onClick={() => setFallbackOpen(true)}
              >
                Sign in on this page
              </Button>
            )}
          </Group>
        </div>
      )}
      <ConfirmModal
        opened={fallbackOpen && expired}
        title="Sign in on this page?"
        body={
          draftState === "uncertain"
            ? abandonWarning(Boolean(p.edit))
            : `Signing in on this page will leave ${p.edit ? "this page" : "entry"} and lose your unsaved draft in memory.`
        }
        confirmLabel="Continue to sign in"
        onCancel={() => setFallbackOpen(false)}
        onConfirm={() => {
          setFallbackOpen(false);
          p.onSamePageSignIn();
        }}
      />
      {valid && categories.status === "error" && !uncertain && (
        <div role="alert">
          <p>Could not load categories.</p>
          <Button onClick={() => void categories.refetch()}>Retry</Button>
        </div>
      )}
      {valid && suggestions.status === "error" && (
        <div role="alert">
          <p>Could not load recent suggestions.</p>
          <Button onClick={() => void suggestions.refetch()}>
            Retry suggestions
          </Button>
        </div>
      )}
      {p.edit?.header}
      <EntryForm
        key={p.edit?.formKey}
        csrf={p.csrf}
        valid={valid}
        categoriesReady={categoriesReady}
        categories={eligible}
        recentCategories={recentCategories}
        recentCounterparties={recentCounterparties}
        counterparties={counterparties}
        txType={txType}
        typeMeta={{ role, roleErr, prep }}
        typeOptions={TYPE_OPTIONS}
        emptyDesc={emptyDesc}
        onTypeChange={(next, clearCat) => {
          if (TYPES[next][1] !== group) clearCat();
          setTxType(next);
        }}
        onTypeReset={() => setTxType("expense")}
        onDraftStateChange={setTxState}
        onSessionRefresh={p.onSessionRefresh}
        onSessionExpired={p.onSessionExpired}
        onConfirmed={p.edit ? undefined : p.onConfirmed}
        onNextDraft={p.edit ? undefined : p.onNextDraft}
        edit={p.edit?.adapter}
      />
      <section hidden={Boolean(p.edit)} aria-labelledby={catHeadingId}>
        <h2 id={catHeadingId}>Create category</h2>
        <form noValidate onSubmit={onSubmit}>
          <Stack gap="sm">
            {valid && uncertain && (
              <div role="alert">
                <p>{uncertainMsg}</p>
                {needsRefresh && !categories.isFetching && (
                  <Button onClick={() => void categories.refetch()}>
                    Refresh categories
                  </Button>
                )}
              </div>
            )}
            {alert && <p role="alert">{alert}</p>}
            {status && <p role="status">{status}</p>}
            <TextInput
              ref={nameRef}
              label="Category name"
              {...form.getInputProps("name")}
              onChange={(e) => {
                setArchived(null);
                form.setFieldValue("name", e.currentTarget.value);
              }}
            />
            {archivedUI}
            <NativeSelect
              label="Category group"
              description="Group cannot be changed after creation."
              data={GROUP_OPTIONS}
              {...form.getInputProps("group")}
              onChange={(e) => {
                setArchived(null);
                form.setFieldValue(
                  "group",
                  e.currentTarget.value as CategoryGroup,
                );
                if (form.errors["name"] === ERRORS["category_exists"])
                  form.clearFieldError("name");
              }}
            />
            <Button
              type="submit"
              disabled={!canCreate}
              loading={create.isPending}
            >
              Create category
            </Button>
          </Stack>
        </form>
      </section>
    </Stack>
  );
}
