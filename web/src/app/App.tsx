import {
  Button,
  Drawer,
  useComputedColorScheme,
  useMantineColorScheme,
} from "@mantine/core";
import { useMediaQuery } from "@mantine/hooks";
import {
  IconChartBar,
  IconCirclePlusFilled,
  IconDashboard,
  IconInnerShadowTop,
  IconKey,
  IconLayoutSidebar,
  IconListDetails,
  IconLogout,
  IconMoon,
  IconReceipt,
  IconSun,
  IconTags,
} from "@tabler/icons-react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useCallback, useEffect, useRef, useState } from "react";
import { NavLink, useBlocker, useLocation, useNavigate } from "react-router";
import { api } from "../api/client.ts";
import { cn } from "../components/ui.tsx";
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
const PRIMARY_NAV = [
  { to: "/", label: "Dashboard", icon: IconDashboard, end: true },
  { to: "/transactions", label: "Transactions", icon: IconListDetails },
  { to: "/reports", label: "Reports", icon: IconChartBar },
] as const;
const SECONDARY_NAV = [
  { to: "/references", label: "References", icon: IconTags },
  { to: "/tokens", label: "Integration tokens", icon: IconKey },
] as const;
const MOBILE_TABS = [
  { to: "/entry", label: "Entry", icon: IconReceipt },
  ...PRIMARY_NAV,
] as const;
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
  const { setColorScheme } = useMantineColorScheme();
  const dark = useComputedColorScheme("light") === "dark";
  const isPhone = useMediaQuery("(max-width: 47.99em)");
  const headingRef = useRef<HTMLHeadingElement>(null);
  const focusedPath = useRef<string | null>(null);
  const skipUnloadRef = useRef(false);
  const [menuOpen, setMenuOpen] = useState(false);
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
      window.scrollTo?.(0, 0);
      headingRef.current?.focus({ preventScroll: true });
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
      <main className="flex min-h-dvh items-center justify-center bg-sidebar p-4">
        <div className="dash-card flex w-full max-w-sm flex-col gap-4 p-6">
          <div className="flex items-center gap-2 font-semibold">
            <IconInnerShadowTop className="size-5" aria-hidden="true" />
            <span>Moneyrows</span>
          </div>
          <h1 className="m-0 text-xl font-semibold tracking-tight">
            {failed ? "Sign-in failed" : "Signed out"}
          </h1>
          <Button
            component="a"
            fullWidth
            href={loginPath(failed ? returnTo : null)}
          >
            {failed ? "Retry" : "Sign in"}
          </Button>
        </div>
      </main>
    );
  }

  if (!hasDraft && (!session.isFetchedAfterMount || expired))
    return (
      <div className="flex min-h-dvh items-center justify-center p-4">
        <p role="status" className="text-sm text-muted-foreground">
          Loading…
        </p>
      </div>
    );
  if (!hasDraft && session.status === "error")
    return (
      <div
        role="alert"
        className="flex min-h-dvh items-center justify-center bg-sidebar p-4"
      >
        <div className="dash-card flex w-full max-w-sm flex-col gap-4 p-6">
          <p className="m-0 text-sm">Moneyrows cannot be reached.</p>
          <Button onClick={() => void session.refetch()}>Retry</Button>
        </div>
      </div>
    );

  const uncertain = draftState === "uncertain";
  const pageTitle =
    path === "/entry"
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
                : "Dashboard";
  const closeMenu = () => setMenuOpen(false);
  const triggerLogout = () => {
    closeMenu();
    if (hasDraft) setLogoutConfirm(true);
    else mutate();
  };
  const navBase =
    "flex min-h-11 items-center gap-2.5 rounded-lg px-3 text-sm font-medium no-underline transition-colors";
  const navIdle =
    "text-muted-foreground hover:bg-sidebar-accent/60 hover:text-sidebar-foreground";
  const navCls = ({ isActive }: { isActive: boolean }) =>
    cn(
      navBase,
      isActive
        ? "bg-sidebar-accent font-semibold text-sidebar-accent-foreground shadow-xs"
        : navIdle,
    );
  const navBtnCls = cn(
    navBase,
    navIdle,
    "w-full text-left disabled:opacity-50",
  );
  const renderNavLinks = (
    items: ReadonlyArray<{
      to: string;
      label: string;
      icon: typeof IconDashboard;
      end?: boolean;
    }>,
  ) =>
    items.map(({ to, label, icon: Icon, end }) => (
      <NavLink
        key={to}
        to={to}
        end={Boolean(end)}
        onClick={closeMenu}
        className={navCls}
      >
        <Icon className="size-4 shrink-0" aria-hidden="true" />
        <span>{label}</span>
      </NavLink>
    ));
  const sidebarNav = (
    <>
      <NavLink
        to="/entry"
        onClick={closeMenu}
        className={({ isActive }) =>
          cn(
            navBase,
            "mb-2 gap-2 bg-primary text-primary-foreground shadow-xs hover:bg-primary/90",
            isActive && "ring-2 ring-ring ring-offset-2 ring-offset-sidebar",
          )
        }
      >
        <IconCirclePlusFilled className="size-4 shrink-0" aria-hidden="true" />
        <span>Quick Entry</span>
      </NavLink>
      {renderNavLinks(PRIMARY_NAV)}
      <div className="mt-auto flex flex-col gap-1 border-t border-sidebar-border pt-3">
        {renderNavLinks(SECONDARY_NAV)}
        <button
          type="button"
          className={navBtnCls}
          onClick={() => setColorScheme(dark ? "light" : "dark")}
        >
          {dark ? (
            <IconSun className="size-4 shrink-0" aria-hidden="true" />
          ) : (
            <IconMoon className="size-4 shrink-0" aria-hidden="true" />
          )}
          <span>{dark ? "Light appearance" : "Dark appearance"}</span>
        </button>
        <button
          type="button"
          className={navBtnCls}
          onClick={triggerLogout}
          disabled={loggingOut}
        >
          <IconLogout className="size-4 shrink-0" aria-hidden="true" />
          <span>Log out</span>
        </button>
      </div>
    </>
  );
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
    <div className="flex min-h-dvh bg-sidebar text-foreground">
      {!isPhone && (
        <aside className="sticky top-0 flex h-dvh w-52 shrink-0 flex-col overflow-y-auto bg-sidebar p-3 text-sidebar-foreground lg:w-60">
          <div className="mb-2 flex items-center gap-2 px-2 py-2 text-base font-semibold tracking-tight">
            <IconInnerShadowTop
              className="size-5 shrink-0"
              aria-hidden="true"
            />
            <span>Moneyrows</span>
          </div>
          <nav aria-label="Primary" className="flex flex-1 flex-col gap-1">
            {sidebarNav}
          </nav>
        </aside>
      )}
      <main className="flex min-w-0 flex-1 flex-col bg-background md:m-2 md:ml-0 md:rounded-xl md:border md:border-border md:shadow-xs">
        <div className="sticky top-0 z-20 flex h-13 shrink-0 items-center gap-2 border-b border-border bg-background px-3 md:rounded-t-xl md:px-6">
          {isPhone && (
            <>
              <button
                type="button"
                aria-label="Open navigation menu"
                aria-expanded={menuOpen}
                onClick={() => setMenuOpen(true)}
                className="inline-flex size-11 shrink-0 items-center justify-center rounded-lg text-foreground hover:bg-accent"
              >
                <IconLayoutSidebar className="size-5" aria-hidden="true" />
              </button>
              <span aria-hidden="true" className="h-4 w-px bg-border" />
            </>
          )}
          <h1
            ref={headingRef}
            tabIndex={-1}
            className="m-0 truncate text-base font-semibold tracking-tight outline-none"
          >
            {pageTitle}
          </h1>
        </div>
        <div
          className={cn(
            "flex flex-1 flex-col gap-4 p-4 lg:p-6",
            isPhone && "pb-[calc(5.5rem+env(safe-area-inset-bottom,0px))]",
          )}
        >
          {status === "error" && (
            <p
              role="alert"
              className="rounded-lg border border-destructive/40 bg-destructive/10 px-3.5 py-2.5 text-sm text-destructive"
            >
              Sign-out failed. Try again.
            </p>
          )}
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
        </div>
      </main>
      {isPhone && (
        <>
          <nav
            aria-label="Primary"
            className="fixed inset-x-0 bottom-0 z-40 border-t border-border bg-background/95 backdrop-blur"
            style={{ paddingBottom: "env(safe-area-inset-bottom, 0px)" }}
          >
            <div className="mx-auto grid max-w-lg grid-cols-4 gap-1 px-2 py-1.5">
              {MOBILE_TABS.map(({ to, label, icon: Icon, ...rest }) => (
                <NavLink
                  key={to}
                  to={to}
                  end={"end" in rest ? rest.end : false}
                  className={({ isActive }) =>
                    cn(
                      "flex min-h-12 flex-col items-center justify-center gap-0.5 rounded-lg px-1 py-1.5 text-[11px] font-medium no-underline transition-colors",
                      isActive
                        ? "bg-primary/10 font-semibold text-foreground"
                        : "text-muted-foreground hover:bg-muted/60 hover:text-foreground",
                    )
                  }
                >
                  <Icon className="size-5 shrink-0" aria-hidden="true" />
                  <span className="truncate">{label}</span>
                </NavLink>
              ))}
            </div>
          </nav>
          <Drawer
            opened={menuOpen}
            onClose={closeMenu}
            position="left"
            size={280}
            title="Moneyrows"
            trapFocus
            returnFocus
            transitionProps={{ duration: 0 }}
            closeButtonProps={{ "aria-label": "Close navigation menu" }}
            styles={{
              content: { display: "flex", flexDirection: "column" },
              body: {
                display: "flex",
                flexDirection: "column",
                flex: 1,
                overflowY: "auto",
              },
            }}
          >
            <nav
              aria-label="Navigation menu"
              className="flex flex-1 flex-col gap-1"
            >
              {sidebarNav}
            </nav>
          </Drawer>
        </>
      )}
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
    </div>
  );
}
