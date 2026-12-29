import { Button, Group, NativeSelect, Stack, TextInput } from "@mantine/core";
import { useForm } from "@mantine/form";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useEffect, useRef, useState, type FormEvent } from "react";
import { api } from "../../api/client.ts";
import type { components } from "../../api/generated/types.ts";

type CategoryGroup = components["schemas"]["CategoryGroup"];
type Problem = components["schemas"]["Problem"];

const TYPES = [
  ["income", "Income", "income"],
  ["expense", "Expense", "expense"],
  ["refund", "Refund", "expense"],
  ["investment_contribution", "Investment contribution", "investment"],
  ["investment_withdrawal", "Investment withdrawal", "investment"],
] as const;
type TxType = (typeof TYPES)[number][0];

const TYPE_OPTIONS = TYPES.map(([value, label]) => ({ value, label }));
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
const groupFor = (t: TxType): CategoryGroup =>
  TYPES.find(([v]) => v === t)?.[2] ?? "expense";

const validateName = (raw: string): string | null => {
  const s = raw
    .replace(/^\p{White_Space}+|\p{White_Space}+$/gu, "")
    .replace(/\p{White_Space}+/gu, " ")
    .normalize("NFC");
  if (!s) return ERRORS["required"] ?? null;
  return [...s].length > 200 ? (ERRORS["too_long"] ?? null) : null;
};

const nameErr = (p?: Problem) => {
  const f = p?.errors?.find((e) => e.field === "name");
  return f ? (ERRORS[f.code] ?? "Check this value and try again.") : null;
};

interface Props {
  csrf: string | null;
  sessionState: "valid" | "expired" | "error";
  loginHref: string;
  onDraftChange: (dirty: boolean) => void;
  onSessionRefresh: () => void;
  onSessionExpired: () => void;
}

export default function EntryCategories(p: Props) {
  const qc = useQueryClient();
  const [txType, setTxType] = useState<TxType>("expense");
  const [selectedId, setSelectedId] = useState("");
  const [status, setStatus] = useState("");
  const [alert, setAlert] = useState("");
  const [uncertain, setUncertain] = useState(false);
  const nameRef = useRef<HTMLInputElement>(null);

  const form = useForm<{ name: string; group: CategoryGroup }>({
    mode: "controlled",
    initialValues: { name: "", group: "expense" },
    validateInputOnBlur: true,
    validate: { name: validateName },
  });

  const { onDraftChange } = p;
  const hasDraft = txType !== "expense" || selectedId !== "" || form.isDirty();
  useEffect(() => {
    onDraftChange(hasDraft);
  }, [hasDraft, onDraftChange]);
  useEffect(() => () => onDraftChange(false), [onDraftChange]);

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

  const clearMsg = () => {
    setStatus("");
    setAlert("");
  };
  const markUncertain = () => {
    clearMsg();
    setUncertain(true);
    void categories.refetch();
  };

  const create = useMutation({
    mutationFn: (body: { name: string; group: CategoryGroup }) =>
      api.POST("/categories", {
        headers: { "X-CSRF-Token": p.csrf ?? "" },
        body,
      }),
    onSuccess: async (r, submitted) => {
      const cur = form.getValues();
      const sameDraft =
        cur.name === submitted.name && cur.group === submitted.group;
      const code = r.response.status;
      if (code === 201 && r.data) {
        if (sameDraft) {
          form.setFieldValue("name", "");
          form.clearErrors();
        }
        setUncertain(false);
        setAlert("");
        setStatus("Category created.");
        await qc.invalidateQueries({ queryKey: ["categories"] });
        return;
      }
      if (code >= 500) return markUncertain();
      clearMsg();
      setUncertain(false);
      const err = nameErr(r.error);
      if (code === 401) p.onSessionExpired();
      else if (code === 403) {
        p.onSessionRefresh();
        setAlert(
          "Access denied for this request. Confirm your session and origin before trying again.",
        );
      } else if (err && sameDraft) {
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
  const group = groupFor(txType);
  const eligible = valid
    ? (categories.data ?? []).filter((c) => c.group === group)
    : [];
  const effectiveId = eligible.some((c) => c.id === selectedId)
    ? selectedId
    : "";
  const categoriesReady =
    categories.isSuccess && categories.fetchStatus === "idle";
  const canCreate = p.csrf !== null && categoriesReady;
  const needsRefresh = uncertain && !categoriesReady;
  const catOptions = [
    { value: "", label: "Select a category" },
    ...eligible.map((c) => ({ value: c.id, label: c.name })),
  ];
  const emptyDesc =
    valid && categories.isSuccess && eligible.length === 0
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
    if (form.validate().hasErrors) {
      clearMsg();
      nameRef.current?.focus();
      return;
    }
    setAlert("");
    create.mutate(form.getValues());
  };

  return (
    <Stack gap="lg" maw={480} w="100%">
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
          </Group>
        </div>
      )}
      {valid && categories.status === "error" && !uncertain && (
        <div role="alert">
          <p>Could not load categories.</p>
          <Button onClick={() => void categories.refetch()}>Retry</Button>
        </div>
      )}
      <Stack gap="sm">
        <NativeSelect
          label="Transaction type"
          value={txType}
          data={TYPE_OPTIONS}
          onChange={(e) => {
            const next = e.currentTarget.value as TxType;
            if (groupFor(next) !== group) setSelectedId("");
            setTxType(next);
          }}
        />
        <NativeSelect
          label="Category"
          value={effectiveId}
          disabled={!valid}
          description={emptyDesc}
          data={catOptions}
          onChange={(e) => setSelectedId(e.currentTarget.value)}
        />
      </Stack>
      <section aria-labelledby="create-category-heading">
        <h2 id="create-category-heading">Create category</h2>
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
            />
            <NativeSelect
              label="Category group"
              description="Group cannot be changed after creation."
              data={GROUP_OPTIONS}
              {...form.getInputProps("group")}
              onChange={(e) => {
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
