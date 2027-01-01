import { Button, Group, Modal, Stack, TextInput } from "@mantine/core";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useEffect, useRef, useState, type FormEvent } from "react";
import { api } from "../../api/client.ts";
import type { components } from "../../api/generated/types.ts";
import { Badge } from "../../components/ui.tsx";
import { formatLocalInstant } from "../../shared/formatting/format.ts";
import {
  ACCESS_DENIED_MSG,
  ConfirmModal,
  onAuth,
  retryAfterMsg,
  SessionAlert,
  useRetryCooldown,
  withTimeout,
  type EntrySessionProps,
} from "../../shared/interactions.tsx";
import { validateName } from "../../shared/validation.ts";

type Token = components["schemas"]["AutomationToken"];
type Problem = components["schemas"]["Problem"];
type Action = { kind: "create"; name: string } | { kind: "revoke"; id: string };

const ERR: Record<string, string> = {
  required: "Enter a token name.",
  too_long: "Token name must be 200 characters or fewer.",
  invalid_name: "Check this token name.",
};
const UNC_CREATE =
  "Outcome uncertain. Refreshing tokens; check the list and revoke any unintended token before retrying.";
const shortId = (id: string) => id.slice(0, 8);

export default function TokensView(
  props: Omit<EntrySessionProps, "onSamePageSignIn">,
) {
  const qc = useQueryClient();
  const cooldown = useRetryCooldown();
  const uncertainEpoch = useRef(0);
  const nameRef = useRef<HTMLInputElement>(null);
  const [name, setName] = useState("");
  const [fieldError, setFieldError] = useState<string | null>(null);
  const [banner, setBanner] = useState<[string, string]>(["", ""]);
  const [issued, setIssued] = useState<{
    id: string;
    name: string;
    secret: string;
  } | null>(null);
  const [revokeTarget, setRevokeTarget] = useState<Token | null>(null);
  const [revokeError, setRevokeError] = useState<string | null>(null);
  const [stale, setStale] = useState(false);
  const { onDraftStateChange, sessionState } = props;

  useEffect(() => {
    onDraftStateChange(name.trim() !== "" ? "dirty" : "clean");
    return () => onDraftStateChange("clean");
  }, [name, onDraftStateChange]);

  const valid = sessionState === "valid";
  if (!valid && issued !== null) setIssued(null);

  const tokens = useQuery({
    queryKey: ["tokens"],
    enabled: props.csrf !== null,
    retry: false,
    queryFn: async ({ signal }) => {
      const epoch = uncertainEpoch.current;
      const r = await api.GET("/tokens", { signal });
      if (r.response.status === 200 && r.data) {
        if (epoch !== uncertainEpoch.current) throw new Error("stale");
        setStale(false);
        return r.data.tokens;
      }
      if (r.response.status === 401) props.onSessionExpired();
      throw new Error("load");
    },
  });

  const markUncertain = (kind: Action["kind"]) => {
    uncertainEpoch.current += 1;
    setRevokeTarget(null);
    setRevokeError(null);
    setStale(true);
    setBanner([
      "err",
      kind === "create" ? UNC_CREATE : "Outcome uncertain. Refreshing tokens.",
    ]);
    void qc
      .cancelQueries({ queryKey: ["tokens"] })
      .then(() => qc.invalidateQueries({ queryKey: ["tokens"] }));
  };

  const mut = useMutation({
    networkMode: "always",
    retry: false,
    mutationFn: (act: Action) =>
      withTimeout(async (signal) => {
        const headers = { "X-CSRF-Token": props.csrf ?? "" };
        if (act.kind === "create") {
          const r = await api.POST("/tokens", {
            headers,
            body: { name: act.name },
            signal,
          });
          if (r.response.status === 201 && r.data)
            setIssued({
              id: r.data.id,
              name: r.data.name,
              secret: r.data.secret,
            });
          const p = r.error as Problem | undefined;
          return {
            st: r.response.status,
            code: p?.errors?.[0]?.code ?? p?.code ?? "",
            retryAfter: r.response.headers.get("retry-after"),
          };
        }
        const r = await api.POST("/tokens/{id}/revoke", {
          params: { path: { id: act.id } },
          headers,
          signal,
        });
        return {
          st: r.response.status,
          code: "",
          retryAfter: r.response.headers.get("retry-after"),
        };
      }),
    onSuccess: async ({ st, code, retryAfter }, act) => {
      const showErr = (msg: string) =>
        act.kind === "revoke" ? setRevokeError(msg) : setBanner(["err", msg]);
      if (act.kind === "create" && st === 201) {
        setName("");
        setFieldError(null);
        setBanner(["ok", "Integration token created."]);
        await qc.invalidateQueries({ queryKey: ["tokens"] });
      } else if (act.kind === "revoke" && (st === 204 || st === 404)) {
        setRevokeTarget(null);
        setRevokeError(null);
        setBanner([
          st === 404 ? "err" : "ok",
          st === 204
            ? "Integration token revoked."
            : "This token was not found.",
        ]);
        await qc.invalidateQueries({ queryKey: ["tokens"] });
      } else if (onAuth(st, props, () => showErr(ACCESS_DENIED_MSG))) {
        if (st === 401) setRevokeError(null);
      } else if (act.kind === "create" && st === 422) {
        setFieldError(ERR[code] ?? "Check this token name.");
        nameRef.current?.focus();
      } else if (st === 429) showErr(retryAfterMsg(cooldown.start(retryAfter)));
      else markUncertain(act.kind);
    },
    onError: (_, act) => markUncertain(act.kind),
  });

  const pending = mut.isPending;
  const blocked = !valid || pending || cooldown.seconds > 0;
  const off =
    blocked || stale || !tokens.isSuccess || tokens.fetchStatus !== "idle";

  const onSubmit = (e: FormEvent) => {
    e.preventDefault();
    if (off) return;
    const err = validateName(name, "Token name");
    if (err) {
      setFieldError(err);
      nameRef.current?.focus();
    } else {
      setFieldError(null);
      mut.mutate({ kind: "create", name });
    }
  };

  const sessionAlert = <SessionAlert {...props} />;

  return (
    <Stack gap="lg" maw={680} w="100%">
      {!revokeTarget && sessionAlert}
      <p className="dash-card m-0 p-4 text-sm text-muted-foreground">
        Integration tokens have no automatic expiry and stay active across
        browser logout and identity-provider group removal until individually
        revoked. To replace a token, create a new one, update your integration,
        then revoke the old token. Tokens currently allow active-category
        discovery only.
      </p>
      {valid && tokens.status === "error" ? (
        <div role="alert">
          {stale
            ? "Outcome uncertain. Could not refresh integration tokens."
            : "Could not load integration tokens."}{" "}
          <Button type="button" onClick={() => void tokens.refetch()}>
            Retry
          </Button>
        </div>
      ) : (
        banner[1] && (
          <p role={banner[0] === "ok" ? "status" : "alert"}>{banner[1]}</p>
        )
      )}
      <form noValidate onSubmit={onSubmit} className="dash-card p-4">
        <Group align="flex-end" wrap="wrap" gap="sm">
          <TextInput
            ref={nameRef}
            label="Token name"
            value={name}
            error={fieldError}
            errorProps={{ role: "alert" }}
            disabled={pending || !valid}
            onChange={(e) => {
              setName(e.currentTarget.value);
              if (fieldError) setFieldError(null);
            }}
            style={{ flex: 1, minWidth: 220 }}
          />
          <Button
            type="submit"
            disabled={off}
            loading={pending && mut.variables?.kind === "create"}
          >
            Create token
          </Button>
        </Group>
      </form>
      <section className="dash-card" aria-labelledby="tokens-list-heading">
        <h2 id="tokens-list-heading">Issued tokens</h2>
        {tokens.isLoading ? (
          <p role="status" className="mt-2 mb-0 text-sm text-muted-foreground">
            Loading integration tokens…
          </p>
        ) : tokens.data?.length ? (
          <ul className="m-0 mt-3 list-none divide-y divide-border p-0">
            {tokens.data.map((tok) => (
              <li key={tok.id} className="py-3 first:pt-0 last:pb-0">
                <Group justify="space-between" wrap="wrap" gap="xs">
                  <div className="min-w-0 space-y-1">
                    <strong className="block">{tok.name}</strong>
                    <div className="flex flex-wrap items-center gap-1.5 text-xs text-muted-foreground">
                      <span>{`ID ${shortId(tok.id)} · Created ${formatLocalInstant(tok.created_at)}`}</span>
                      <Badge variant={tok.revoked_at ? "secondary" : "success"}>
                        {tok.revoked_at
                          ? `Revoked ${formatLocalInstant(tok.revoked_at)}`
                          : "Active"}
                      </Badge>
                    </div>
                  </div>
                  {!tok.revoked_at && (
                    <Button
                      type="button"
                      variant="default"
                      color="red"
                      disabled={off}
                      onClick={() => {
                        setRevokeError(null);
                        setRevokeTarget(tok);
                      }}
                    >
                      Revoke
                    </Button>
                  )}
                </Group>
              </li>
            ))}
          </ul>
        ) : (
          tokens.isSuccess && <p>No integration tokens yet.</p>
        )}
      </section>
      <Modal
        opened={issued !== null}
        onClose={() => setIssued(null)}
        title="Integration token created"
        trapFocus
        returnFocus
        transitionProps={{ duration: 0 }}
        closeButtonProps={{ "aria-label": "Close dialog" }}
      >
        {issued && (
          <Stack gap="sm" style={{ overflowWrap: "anywhere" }}>
            <p>
              <strong>{issued.name}</strong> (ID {shortId(issued.id)}): Copy
              this token now. It will not be shown again.
            </p>
            <code style={{ wordBreak: "break-all" }}>{issued.secret}</code>
            <Group gap="sm" justify="flex-end">
              <Button type="button" onClick={() => setIssued(null)}>
                Done
              </Button>
            </Group>
          </Stack>
        )}
      </Modal>
      <ConfirmModal
        opened={revokeTarget !== null}
        title="Revoke integration token?"
        body={
          revokeTarget
            ? `Revoke "${revokeTarget.name}" (ID ${shortId(revokeTarget.id)})? Any integration using it will lose access immediately. Its name and timestamps remain listed as revoked.`
            : ""
        }
        confirmLabel="Revoke"
        danger
        busy={pending && mut.variables?.kind === "revoke"}
        confirmDisabled={blocked}
        onCancel={() => {
          setRevokeError(null);
          setRevokeTarget(null);
        }}
        onConfirm={() => {
          if (revokeTarget) {
            setRevokeError(null);
            mut.mutate({ kind: "revoke", id: revokeTarget.id });
          }
        }}
      >
        {revokeTarget && sessionAlert}
        {revokeError && <p role="alert">{revokeError}</p>}
      </ConfirmModal>
    </Stack>
  );
}
