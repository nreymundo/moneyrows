import { Button, Flex, Menu } from "@mantine/core";
import { useMediaQuery } from "@mantine/hooks";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useCallback, useEffect, useRef, useState } from "react";
import { NavLink, useBlocker, useLocation, useNavigate } from "react-router";
import { api } from "../api/client.ts";
import DashboardPage from "../features/dashboard/DashboardPage.tsx";
import ReportsPage, {
  pendingReport,
} from "../features/dashboard/ReportsPage.tsx";
import EntryPage from "../features/entry/EntryPage.tsx";
import ReferencesView from "../features/references/ReferencesView.tsx";
import TokensView from "../features/tokens/TokensView.tsx";
import TransactionsPage, {
  type TxUncertainState,
} from "../features/transactions/TransactionsPage.tsx";
import {
  ConfirmModal,
  leaveDraftConfirm,
  useRetryCooldown,
  type DraftState,
  type EntrySessionProps,
} from "../shared/interactions.tsx";

const RESET_FIELDSET = { border: 0, margin: 0, padding: 0, minWidth: 0 };
const normalizePath = (p: string | null) => p?.replace(/\/+$/, "") || "/";
const loginPath = (returnTo: string | null) => {
  const p = normalizePath(returnTo);
  return `/auth/login?return_to=${p === "/entry" || p === "/transactions" || p === "/transactions/trash" || p === "/references" || p === "/tokens" || p === "/reports" ? p : "/"}`;
};

const sessionQuery = (path: string, activity: boolean) => ({
  queryKey: ["session", path],
  retry: false,
  staleTime: 0,
  queryFn: async () => {
    const headers = activity ? { "X-Moneyrows-Activity": "1" } : {};
    const r = await api.GET("/session", { headers });
    if (r.response.status === 200 && r.data) return r.data.csrf_token;
    if (r.response.status === 401) return null;
    throw new Error("Session check failed");
  },
});

export default function App() {
  const queryClient = useQueryClient();
  const location = useLocation();
  const navigate = useNavigate();
  const isPhone = useMediaQuery("(max-width: 47.99em)");
  const headingRef = useRef<HTMLHeadingElement>(null);
  const focusedPath = useRef<string | null>(null);
  const skipUnloadRef = useRef(false);
  const [draftState, setDraftState] = useState<DraftState>("clean");
  const [logoutConfirm, setLogoutConfirm] = useState(false);
  const [txUncertain, setTxUncertain] = useState<TxUncertainState>("none");
  const txCooldown = useRetryCooldown();
  const handleDraftState = useCallback((next: DraftState) => {
    setDraftState(next);
    if (next === "clean") setLogoutConfirm(false);
  }, []);
  const hasDraft = draftState !== "clean";
  const path = normalizePath(location.pathname);
  const isAuth = path === "/signed-out" || path === "/sign-in-failed";

  const session = useQuery({
    ...sessionQuery(path, true),
    refetchOnWindowFocus: false,
    refetchOnReconnect: false,
    enabled: !isAuth,
  });
  const ok = session.isFetchedAfterMount && session.status === "success";
  const csrf = ok && typeof session.data === "string" ? session.data : null;
  const expired = ok && session.data === null;
  const sessionState = csrf ? "valid" : expired ? "expired" : "error";

  const refreshSession = useCallback(() => {
    void queryClient.prefetchQuery(sessionQuery(path, false));
  }, [path, queryClient]);

  const expireSession = useCallback(() => {
    setTxUncertain("none");
    txCooldown.clear();
    queryClient.setQueryData(["session", path], null);
  }, [path, queryClient, txCooldown]);

  const { status, mutate, reset } = useMutation({
    mutationFn: async () => {
      const res = await api
        .POST("/logout", { headers: { "X-CSRF-Token": csrf ?? undefined } })
        .catch(() => null);
      if (res && (res.response.status === 204 || res.response.status === 401))
        return;
      const next = await queryClient.fetchQuery(sessionQuery(path, false));
      if (next !== null) throw new Error("Logout failed");
    },
    onSuccess: () => {
      setTxUncertain("none");
      txCooldown.clear();
    },
  });

  const loggingOut = status === "pending" || status === "success";
  const blocker = useBlocker(
    ({ currentLocation, nextLocation }) =>
      hasDraft &&
      status !== "success" &&
      normalizePath(currentLocation.pathname) !==
        normalizePath(nextLocation.pathname),
  );

  useEffect(() => {
    if (!hasDraft) {
      if (blocker.state === "blocked") blocker.reset();
      return;
    }
    const onBeforeUnload = (e: BeforeUnloadEvent) => {
      if (!skipUnloadRef.current) e.preventDefault();
    };
    window.addEventListener("beforeunload", onBeforeUnload);
    return () => window.removeEventListener("beforeunload", onBeforeUnload);
  }, [hasDraft, blocker]);

  useEffect(() => {
    if (isAuth) {
      focusedPath.current = null;
      if (path === "/signed-out") {
        pendingReport("");
        queryClient.clear();
        reset();
      }
      return;
    }
    if (status === "pending") return;
    if (status === "success") {
      void navigate("/signed-out", { replace: true });
      return;
    }
    if (expired) {
      queryClient.removeQueries({ queryKey: ["categories"] });
      queryClient.removeQueries({ queryKey: ["entry-suggestions"] });
      queryClient.removeQueries({ queryKey: ["transactions"] });
      queryClient.removeQueries({ queryKey: ["references"] });
      queryClient.removeQueries({ queryKey: ["tokens"] });
      queryClient.removeQueries({ queryKey: ["dashboard"] });
      queryClient.removeQueries({ queryKey: ["reports"] });
      if (!hasDraft) {
        if (path === "/reports") pendingReport(location.search);
        window.location.assign(loginPath(path));
        return;
      }
    }
    if (csrf) skipUnloadRef.current = false;
    if (csrf && focusedPath.current !== path) {
      focusedPath.current = path;
      headingRef.current?.focus();
    }
    const onVisible = () => {
      if (document.visibilityState === "visible") refreshSession();
    };
    window.addEventListener("focus", refreshSession);
    document.addEventListener("visibilitychange", onVisible);
    return () => {
      window.removeEventListener("focus", refreshSession);
      document.removeEventListener("visibilitychange", onVisible);
    };
  }, [
    isAuth,
    status,
    expired,
    csrf,
    hasDraft,
    path,
    location.search,
    queryClient,
    navigate,
    reset,
    refreshSession,
  ]);

  if (isAuth) {
    const failed = path === "/sign-in-failed";
    const returnTo = new URLSearchParams(location.search).get("return_to");
    return (
      <main>
        <h1>{failed ? "Sign-in failed" : "Signed out"}</h1>
        <Button component="a" href={loginPath(failed ? returnTo : null)}>
          {failed ? "Retry" : "Sign in"}
        </Button>
      </main>
    );
  }

  if (!hasDraft && (!session.isFetchedAfterMount || expired))
    return <p role="status">Loading…</p>;
  if (!hasDraft && session.status === "error")
    return (
      <div role="alert">
        <p>Moneyrows cannot be reached.</p>
        <Button onClick={() => void session.refetch()}>Retry</Button>
      </div>
    );

  const uncertain = draftState === "uncertain";
  const sessionProps: EntrySessionProps = {
    csrf,
    sessionState,
    loginHref: loginPath(path),
    onDraftStateChange: handleDraftState,
    onSamePageSignIn: () => {
      skipUnloadRef.current = true;
      window.location.assign(loginPath(path));
    },
    onSessionRefresh: refreshSession,
    onSessionExpired: expireSession,
  };
  return (
    <Flex mih="100dvh" direction={isPhone ? "column-reverse" : "row"}>
      <Flex
        component="nav"
        aria-label="Primary"
        direction={isPhone ? "row" : "column"}
      >
        <NavLink to="/entry">Entry</NavLink>
        <NavLink to="/">Dashboard</NavLink>
        <NavLink to="/reports">Reports</NavLink>
        <NavLink to="/transactions">Transactions</NavLink>
        <NavLink to="/references">References</NavLink>
        <Menu position="top-end">
          <Menu.Target>
            <Button variant="subtle">More</Button>
          </Menu.Target>
          <Menu.Dropdown>
            <Menu.Item onClick={() => void navigate("/tokens")}>
              Integration tokens
            </Menu.Item>
            <Menu.Item
              onClick={() => (hasDraft ? setLogoutConfirm(true) : mutate())}
              disabled={loggingOut}
            >
              Log out
            </Menu.Item>
          </Menu.Dropdown>
        </Menu>
      </Flex>
      <Flex component="main" direction="column" flex={1} p="md">
        {status === "error" && <p role="alert">Sign-out failed. Try again.</p>}
        <h1 ref={headingRef} tabIndex={-1}>
          {path === "/entry"
            ? "New transaction"
            : path === "/transactions"
              ? "Transactions"
              : path === "/transactions/trash"
                ? "Trash"
                : path === "/references"
                  ? "References"
                  : path === "/tokens"
                    ? "Integration tokens"
                    : path === "/reports"
                      ? "Reports"
                      : "Dashboard"}
        </h1>
        {(path === "/entry" ||
          path === "/transactions" ||
          path === "/transactions/trash" ||
          path === "/references" ||
          path === "/tokens") &&
          (csrf || hasDraft) && (
            <fieldset disabled={loggingOut} style={RESET_FIELDSET}>
              {path === "/entry" ? (
                <EntryPage {...sessionProps} isPhone={Boolean(isPhone)} />
              ) : path === "/references" ? (
                <ReferencesView {...sessionProps} />
              ) : path === "/tokens" ? (
                <TokensView {...sessionProps} />
              ) : (
                <TransactionsPage
                  key={path}
                  mode={path === "/transactions/trash" ? "trash" : "active"}
                  isPhone={Boolean(isPhone)}
                  uncertain={txUncertain}
                  onUncertain={setTxUncertain}
                  cooldown={txCooldown.seconds}
                  onCooldown={txCooldown.start}
                  {...sessionProps}
                />
              )}
            </fieldset>
          )}
        {path === "/" && csrf && (
          <DashboardPage
            isPhone={Boolean(isPhone)}
            onSessionExpired={expireSession}
          />
        )}
        {path === "/reports" && csrf && (
          <ReportsPage
            isPhone={Boolean(isPhone)}
            onSessionExpired={expireSession}
          />
        )}
      </Flex>
      <ConfirmModal
        opened={(blocker.state === "blocked" || logoutConfirm) && hasDraft}
        {...leaveDraftConfirm(uncertain, path === "/transactions")}
        onCancel={() => {
          setLogoutConfirm(false);
          if (blocker.state === "blocked") blocker.reset();
        }}
        onConfirm={() => {
          if (logoutConfirm) {
            setLogoutConfirm(false);
            mutate();
          } else if (blocker.state === "blocked") blocker.proceed();
        }}
      />
    </Flex>
  );
}
