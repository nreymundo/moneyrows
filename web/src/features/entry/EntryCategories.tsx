import { Button, NativeSelect, Stack, TextInput } from "@mantine/core";
import { useForm } from "@mantine/form";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useRef, useState, type FormEvent } from "react";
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

type TransactionType = (typeof TYPES)[number][0];

const GROUPS: Record<CategoryGroup, string> = {
  income: "Income",
  expense: "Expense",
  investment: "Investment",
};

const ERRORS: Record<string, string> = {
  required: "Enter a category name.",
  too_long: "Category name must be 200 characters or fewer.",
  invalid_name: "Enter a valid category name.",
  category_exists: "A category with this name already exists in this group.",
  category_archived_conflict:
    "An archived category with this name already exists in this group.",
};

const groupFor = (type: TransactionType): CategoryGroup =>
  TYPES.find(([v]) => v === type)?.[2] ?? "expense";

const validateName = (raw: string): string | null => {
  const display = raw
    .replace(/^\p{White_Space}+|\p{White_Space}+$/gu, "")
    .replace(/\p{White_Space}+/gu, " ")
    .normalize("NFC");
  if (!display) return ERRORS["required"] ?? null;
  return [...display].length > 200 ? (ERRORS["too_long"] ?? null) : null;
};

const mapErrors = (problem?: Problem): Record<string, string> => {
  const out: Record<string, string> = {};
  for (const { field, code } of problem?.errors ?? []) {
    out[field] ??=
      field === "group"
        ? "Choose Income, Expense, or Investment."
        : (ERRORS[code] ?? "Check this value and try again.");
  }
  const top = problem?.code ? ERRORS[problem.code] : undefined;
  if (!out["name"] && top) out["name"] = top;
  return out;
};

export default function EntryCategories({
  csrf,
  onSessionRefresh,
}: {
  csrf: string;
  onSessionRefresh: () => void;
}) {
  const queryClient = useQueryClient();
  const [txType, setTxType] = useState<TransactionType>("expense");
  const [selectedId, setSelectedId] = useState("");
  const [status, setStatus] = useState("");
  const [alert, setAlert] = useState("");
  const nameRef = useRef<HTMLInputElement>(null);
  const groupRef = useRef<HTMLSelectElement>(null);

  const categories = useQuery({
    queryKey: ["categories"],
    queryFn: async () => {
      const r = await api.GET("/categories");
      if (r.response.status === 200 && r.data) return r.data.categories;
      if (r.response.status === 401) {
        onSessionRefresh();
        return [];
      }
      throw new Error("Could not load categories.");
    },
  });

  const form = useForm<{ name: string; group: CategoryGroup }>({
    mode: "controlled",
    initialValues: { name: "", group: "expense" },
    validateInputOnBlur: true,
    validate: {
      name: validateName,
      group: (v) =>
        v in GROUPS ? null : "Choose Income, Expense, or Investment.",
    },
  });

  const focusInvalid = (errs: Record<string, unknown>) => {
    if (errs["name"]) nameRef.current?.focus();
    else if (errs["group"]) groupRef.current?.focus();
  };

  const handleUncertainWrite = () => {
    setStatus("");
    setAlert(
      "Could not confirm whether the category was saved. Check the updated list before trying again.",
    );
    void queryClient.invalidateQueries({ queryKey: ["categories"] });
  };

  const create = useMutation({
    mutationFn: async (body: { name: string; group: CategoryGroup }) => {
      const r = await api.POST("/categories", {
        headers: { "X-CSRF-Token": csrf },
        body,
      });
      return {
        status: r.response.status,
        ok: r.response.status === 201 && !!r.data,
        problem: r.error,
      };
    },
    onSuccess: async (res, submitted) => {
      if (res.ok) {
        if (form.getValues().name === submitted.name) {
          form.setFieldValue("name", "");
        }
        form.clearErrors();
        setAlert("");
        setStatus("Category created.");
        await queryClient.invalidateQueries({ queryKey: ["categories"] });
        return;
      }
      if (res.status >= 500) {
        handleUncertainWrite();
        return;
      }
      setStatus("");
      if (res.status === 401 || res.status === 403) {
        onSessionRefresh();
        setAlert(
          res.status === 401
            ? "Sign in again to create a category."
            : "Access denied for this request. Confirm your session and origin before trying again.",
        );
        return;
      }
      const fieldErrors = mapErrors(res.problem);
      if (Object.keys(fieldErrors).length > 0) {
        setAlert("");
        form.setErrors(fieldErrors);
        focusInvalid(fieldErrors);
        return;
      }
      setAlert("Could not create category. Try again.");
    },
    onError: handleUncertainWrite,
  });

  const eligibleGroup = groupFor(txType);
  const eligible = (categories.data ?? []).filter(
    (c) => c.group === eligibleGroup,
  );
  const effectiveId = eligible.some((c) => c.id === selectedId)
    ? selectedId
    : "";

  const handleSubmit = (event: FormEvent<HTMLFormElement>) => {
    event.preventDefault();
    const res = form.validate();
    if (res.hasErrors) {
      setStatus("");
      setAlert("");
      focusInvalid(res.errors);
      return;
    }
    setAlert("");
    create.mutate(form.getValues());
  };

  return (
    <Stack gap="lg" maw={480} w="100%">
      {categories.status === "error" && (
        <div role="alert">
          <p>Could not load categories.</p>
          <Button onClick={() => void categories.refetch()}>Retry</Button>
        </div>
      )}
      <Stack gap="sm">
        <NativeSelect
          label="Transaction type"
          value={txType}
          data={TYPES.map(([value, label]) => ({ value, label }))}
          onChange={(e) => {
            const next = e.currentTarget.value as TransactionType;
            if (groupFor(next) !== eligibleGroup) setSelectedId("");
            setTxType(next);
          }}
        />
        <NativeSelect
          label="Category"
          value={effectiveId}
          description={
            categories.isSuccess && eligible.length === 0
              ? `No active ${GROUPS[eligibleGroup]} categories yet.`
              : undefined
          }
          data={[
            { value: "", label: "Select a category" },
            ...eligible.map((c) => ({ value: c.id, label: c.name })),
          ]}
          onChange={(e) => setSelectedId(e.currentTarget.value)}
        />
      </Stack>
      <section aria-labelledby="create-category-heading">
        <h2 id="create-category-heading">Create category</h2>
        <form noValidate onSubmit={handleSubmit}>
          <Stack gap="sm">
            {alert && <p role="alert">{alert}</p>}
            {status && <p role="status">{status}</p>}
            <TextInput
              ref={nameRef}
              label="Category name"
              {...form.getInputProps("name")}
            />
            <NativeSelect
              ref={groupRef}
              label="Category group"
              description="Group cannot be changed after creation."
              data={(Object.keys(GROUPS) as CategoryGroup[]).map((value) => ({
                value,
                label: GROUPS[value],
              }))}
              {...form.getInputProps("group")}
            />
            <Button type="submit" loading={create.isPending}>
              Create category
            </Button>
          </Stack>
        </form>
      </section>
    </Stack>
  );
}
