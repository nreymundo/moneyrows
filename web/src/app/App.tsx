import { Button, Flex, Menu } from "@mantine/core";
import { useMediaQuery } from "@mantine/hooks";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useCallback, useEffect, useRef, useState } from "react";
import { NavLink, useLocation, useNavigate } from "react-router";
import { api } from "../api/client.ts";
import EntryCategories from "../features/entry/EntryCategories.tsx";

const normalizePath = (p: string | null) => p?.replace(/\/+$/, "") || "/";
const loginPath = (returnTo: string | null) =>
  `/auth/login?return_to=${normalizePath(returnTo) === "/entry" ? "/entry" : "/"}`;

const sessionQuery = (path: string, activity: boolean) => ({
  queryKey: ["session", path],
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
  const [hasDraft, setHasDraft] = useState(false);
  const path = normalizePath(location.pathname);
  const isAuth = path === "/signed-out" || path === "/sign-in-failed";

  const session = useQuery({
    ...sessionQuery(path, true),
    retry: false,
    refetchOnWindowFocus: false,
    refetchOnReconnect: false,
    enabled: !isAuth,
  });
  const ok = session.isFetchedAfterMount && session.status === "success";
  const csrf = ok && typeof session.data === "string" ? session.data : null;
  const expired = ok && session.data === null;
  const sessionState = csrf ? "valid" : expired ? "expired" : "error";

  const refreshSession = useCallback(() => {
    void queryClient.prefetchQuery({
      ...sessionQuery(path, false),
      staleTime: 0,
    });
  }, [path, queryClient]);

  const expireSession = useCallback(() => {
    queryClient.setQueryData(["session", path], null);
  }, [path, queryClient]);

  const { status, mutate, reset } = useMutation({
    mutationFn: async () => {
      const { response } = await api.POST("/logout", {
        headers: { "X-CSRF-Token": csrf ?? undefined },
      });
      if (response.status !== 204 && response.status !== 401)
        throw new Error("Logout failed");
    },
    onError: refreshSession,
  });

  useEffect(() => {
    if (isAuth) {
      focusedPath.current = null;
      if (path === "/signed-out") {
        queryClient.clear();
        reset();
      }
      return;
    }
    if (status === "pending") return;
    if (status === "success" || (status === "error" && expired)) {
      void navigate("/signed-out", { replace: true });
      return;
    }
    if (expired) {
      queryClient.removeQueries({ queryKey: ["categories"] });
      queryClient.removeQueries({ queryKey: ["entry-suggestions"] });
      if (!hasDraft) {
        window.location.assign(loginPath(path));
        return;
      }
    }
    if (csrf && focusedPath.current !== path) {
      focusedPath.current = path;
      headingRef.current?.focus();
    }
    window.addEventListener("focus", refreshSession);
    return () => window.removeEventListener("focus", refreshSession);
  }, [
    isAuth,
    status,
    expired,
    csrf,
    hasDraft,
    path,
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

  return (
    <Flex mih="100dvh" direction={isPhone ? "column-reverse" : "row"}>
      <Flex
        component="nav"
        aria-label="Primary"
        direction={isPhone ? "row" : "column"}
      >
        <NavLink to="/entry">Entry</NavLink>
        <NavLink to="/">Dashboard</NavLink>
        <Menu position="top-end">
          <Menu.Target>
            <Button variant="subtle">More</Button>
          </Menu.Target>
          <Menu.Dropdown>
            <Menu.Item onClick={() => mutate()} disabled={status === "pending"}>
              Log out
            </Menu.Item>
          </Menu.Dropdown>
        </Menu>
      </Flex>
      <Flex component="main" direction="column" flex={1} p="md">
        {status === "error" && <p role="alert">Sign-out failed. Try again.</p>}
        <h1 ref={headingRef} tabIndex={-1}>
          {path === "/entry" ? "New transaction" : "Dashboard"}
        </h1>
        {path === "/entry" && (csrf || hasDraft) && (
          <EntryCategories
            csrf={csrf}
            sessionState={sessionState}
            loginHref={loginPath(path)}
            onDraftChange={setHasDraft}
            onSessionRefresh={refreshSession}
            onSessionExpired={expireSession}
          />
        )}
      </Flex>
    </Flex>
  );
}
