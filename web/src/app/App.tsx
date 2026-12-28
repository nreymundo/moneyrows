import { Button, Flex, Menu } from "@mantine/core";
import { useMediaQuery } from "@mantine/hooks";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useEffect, useRef } from "react";
import { NavLink, useLocation, useNavigate } from "react-router";
import { api } from "../api/client.ts";

const normalizePath = (p: string | null) => p?.replace(/\/+$/, "") || "/";
const loginPath = (returnTo: string | null) =>
  `/auth/login?return_to=${normalizePath(returnTo) === "/entry" ? "/entry" : "/"}`;

async function fetchSession(activity: boolean): Promise<string | null> {
  const headers = activity ? { "X-Moneyrows-Activity": "1" } : {};
  const r = await api.GET("/session", { headers });
  if (r.response.status === 200 && r.data) return r.data.csrf_token;
  if (r.response.status === 401) return null;
  throw new Error("Session check failed");
}

const passiveSession = (path: string) => ({
  queryKey: ["session", path],
  queryFn: () => fetchSession(false),
});

export default function App() {
  const queryClient = useQueryClient();
  const location = useLocation();
  const navigate = useNavigate();
  const isPhone = useMediaQuery("(max-width: 47.99em)");
  const headingRef = useRef<HTMLHeadingElement>(null);
  const path = normalizePath(location.pathname);
  const isAuth = path === "/signed-out" || path === "/sign-in-failed";

  const session = useQuery({
    queryKey: ["session", path],
    queryFn: () => fetchSession(true),
    retry: false,
    refetchOnWindowFocus: false,
    refetchOnReconnect: false,
    enabled: !isAuth,
  });

  const { status, mutate, reset } = useMutation({
    mutationFn: async () => {
      const { response } = await api.POST("/logout", {
        headers: { "X-CSRF-Token": session.data },
      });
      if (response.status !== 204 && response.status !== 401)
        throw new Error("Logout failed");
    },
    onError: () => queryClient.prefetchQuery(passiveSession(path)),
  });

  useEffect(() => {
    if (isAuth || status === "pending") return;
    if (status === "success" || (status === "error" && session.data === null)) {
      queryClient.clear();
      reset();
      void navigate("/signed-out", { replace: true });
      return;
    }
    if (session.data === null) {
      window.location.assign(loginPath(path));
      return;
    }
    if (session.data) headingRef.current?.focus();
    const onFocus = () => {
      void queryClient.prefetchQuery(passiveSession(path));
    };
    window.addEventListener("focus", onFocus);
    return () => window.removeEventListener("focus", onFocus);
  }, [isAuth, status, session.data, path, queryClient, navigate, reset]);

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

  if (session.status === "pending" || session.data === null)
    return <p role="status">Loading…</p>;
  if (session.status === "error")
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
      </Flex>
    </Flex>
  );
}
