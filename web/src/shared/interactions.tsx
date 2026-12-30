import { Button, Group, Modal, Stack } from "@mantine/core";
import { useCallback, useEffect, useState, type ReactNode } from "react";

export type DraftState = "clean" | "dirty" | "uncertain";

type AuthSession = {
  onSessionRefresh: () => void;
  onSessionExpired: () => void;
};

export type EntrySessionProps = AuthSession & {
  csrf: string | null;
  sessionState: "valid" | "expired" | "error";
  loginHref: string;
  onDraftStateChange: (state: DraftState) => void;
  onSamePageSignIn: () => void;
};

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

export const onAuth = (st: number, s: AuthSession, forbid?: () => void) => {
  if (st === 401) s.onSessionExpired();
  else if (st === 403) {
    s.onSessionRefresh();
    forbid?.();
  } else return false;
  return true;
};

export function SessionAlert(p: {
  sessionState: EntrySessionProps["sessionState"];
  loginHref: string;
  onSessionRefresh: () => void;
}) {
  if (p.sessionState === "valid") return null;
  return (
    <div role="alert">
      Session unavailable.{" "}
      {p.sessionState === "expired" && (
        <a href={p.loginHref} target="_blank" rel="noopener noreferrer">
          Sign in in a new tab
        </a>
      )}{" "}
      <Button type="button" variant="default" onClick={p.onSessionRefresh}>
        Check session
      </Button>
    </div>
  );
}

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

const SAVE_TIMEOUT_MS = 15_000;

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
