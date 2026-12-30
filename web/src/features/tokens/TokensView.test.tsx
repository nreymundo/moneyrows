import { screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, expect, it, vi } from "vitest";
import {
  btnIn,
  cleanupAppTest,
  expectAlert,
  focusWindow,
  jsonRes,
  noDlg,
  renderApp,
  roleBtn,
  set,
} from "../../test/harness.tsx";

afterEach(cleanupAppTest);

it("tokens: issue once without caching, revoke with modal alerts, stale read guard and expiry", async () => {
  const user = userEvent.setup();
  const id1 = "11111111-1111-4111-8111-111111111111";
  const id2 = "22222222-2222-4222-8222-222222222222";
  const [t1, t2] = ["2026-01-10T09:15:00Z", "2026-01-11T14:30:00Z"];
  const secret = "mr_synthetic_one_time_secret_token_value_123456";
  let tokens: Array<{
    id: string;
    name: string;
    created_at: string;
    revoked_at?: string;
  }> = [{ id: id1, name: "Old Importer", created_at: t1, revoked_at: t2 }];
  let expireSession = false;
  const listQueue: Array<() => Promise<Response>> = [];
  const writeQueue: Array<() => Promise<Response>> = [];
  const writes: Array<string | null> = [];
  let resolveInitialList!: (r: Response) => void;
  listQueue.push(() => new Promise<Response>((r) => (resolveInitialList = r)));
  vi.stubGlobal("fetch", (req: Request) => {
    const p = new URL(req.url).pathname;
    if (p === "/api/v1/session")
      return Promise.resolve(
        expireSession
          ? new Response(null, { status: 401 })
          : jsonRes({ csrf_token: "csrf-tok" }),
      );
    if (p === "/api/v1/tokens" && req.method === "GET") {
      if (listQueue.length) return listQueue.shift()!();
      return Promise.resolve(jsonRes({ tokens }));
    }
    writes.push(req.headers.get("x-csrf-token"));
    if (writeQueue.length) return writeQueue.shift()!();
    if (p === "/api/v1/tokens") {
      const id =
        tokens.length === 1 ? id2 : "33333333-3333-4333-8333-333333333333";
      const created = { id, name: "Home Script", created_at: t2 };
      tokens = [created, ...tokens];
      return Promise.resolve(jsonRes({ ...created, secret }, 201));
    }
    tokens = tokens.map((x) => (x.id === id2 ? { ...x, revoked_at: t2 } : x));
    return Promise.resolve(new Response(null, { status: 204 }));
  });
  const row = (t: string) => screen.getByText(t).closest("li")!;

  const { qc } = renderApp("/tokens");
  await screen.findByRole("heading", { name: "Integration tokens" });
  expect(screen.queryByText(/no integration tokens yet/i)).toBeNull();
  resolveInitialList(jsonRes({ tokens }));
  expect(document.body.textContent).toMatch(
    /no automatic expiry.*group removal.*replace/is,
  );
  expect(
    (await screen.findByText("Old Importer")).closest("li")!.textContent,
  ).toMatch(/ID 11111111.*Revoked/);
  expect(
    within(row("Old Importer")).queryByRole("button", { name: "Revoke" }),
  ).toBeNull();

  const input = screen.getByLabelText<HTMLInputElement>("Token name");
  await user.click(roleBtn("Create token"));
  await expectAlert(/enter a token name/i);
  expect(document.activeElement).toBe(input);

  set(input, "  Home Script  ");
  await user.click(roleBtn("Create token"));
  const secretDlg = await screen.findByRole("dialog", {
    name: /integration token created/i,
  });
  expect(secretDlg.textContent).toContain("ID 22222222");
  expect(secretDlg.textContent).toContain(secret);
  expect(secretDlg.textContent).toMatch(/not be shown again/i);
  expect(input.value).toBe("");
  expect(JSON.stringify(qc.getQueryData(["tokens"]))).not.toContain(secret);
  expect(
    JSON.stringify(
      qc
        .getMutationCache()
        .getAll()
        .map((m) => m.state.data),
    ),
  ).not.toContain(secret);
  await user.click(btnIn(secretDlg, "Done"));
  await noDlg();
  expect(document.body.textContent).not.toContain(secret);

  const activeRow = (await screen.findByText("Home Script")).closest("li")!;
  expect(activeRow.textContent).toMatch(/ID 22222222.*Active/);

  let resolveUncertainWrite!: (r: Response) => void;
  let resolveStaleRead!: (r: Response) => void;
  let resolveFreshRead!: (r: Response) => void;
  writeQueue.push(
    () => new Promise<Response>((r) => (resolveUncertainWrite = r)),
  );
  listQueue.push(
    () => new Promise<Response>((r) => (resolveStaleRead = r)),
    () => new Promise<Response>((r) => (resolveFreshRead = r)),
  );
  set(input, "Uncertain Token");
  await user.click(roleBtn("Create token"));
  await waitFor(() => expect(resolveUncertainWrite).toBeDefined());
  void qc.invalidateQueries({ queryKey: ["tokens"] });
  await waitFor(() => expect(resolveStaleRead).toBeDefined());
  resolveUncertainWrite(jsonRes({ code: "service_unavailable" }, 503));
  await expectAlert(/outcome uncertain/i);
  resolveStaleRead(jsonRes({ tokens }));
  await waitFor(() => expect(resolveFreshRead).toBeDefined());
  expect(btnIn(activeRow, "Revoke").disabled).toBe(true);
  resolveFreshRead(jsonRes({ tokens }));
  await waitFor(() => expect(btnIn(activeRow, "Revoke").disabled).toBe(false));

  writeQueue.push(() =>
    Promise.resolve(
      jsonRes({ code: "rate_limited" }, 429, { "Retry-After": "1" }),
    ),
  );
  await user.click(btnIn(activeRow, "Revoke"));
  const revDlg = await screen.findByRole("dialog", {
    name: /revoke integration token/i,
  });
  expect(revDlg.textContent).toContain("ID 22222222");
  await user.click(btnIn(revDlg, "Revoke"));
  expect((await within(revDlg).findByRole("alert")).textContent).toMatch(
    /wait 1s/i,
  );
  expect(btnIn(revDlg, "Revoke").disabled).toBe(true);
  await waitFor(() => expect(btnIn(revDlg, "Revoke").disabled).toBe(false), {
    timeout: 2500,
  });
  await user.click(btnIn(revDlg, "Revoke"));
  await noDlg();
  await waitFor(() =>
    expect(row("Home Script").textContent).toMatch(/Revoked/),
  );
  expect(
    within(row("Home Script")).queryByRole("button", { name: "Revoke" }),
  ).toBeNull();

  set(input, "Home Script");
  await user.click(roleBtn("Create token"));
  const secondDlg = await screen.findByRole("dialog", {
    name: /integration token created/i,
  });
  expect(secondDlg.textContent).toContain("ID 33333333");
  set(input, "Keep Draft");
  expireSession = true;
  focusWindow();
  await noDlg();
  expect(document.body.textContent).not.toContain(secret);
  expect(screen.queryByText(/loading integration tokens/i)).toBeNull();
  expect(screen.queryByText(/no integration tokens yet/i)).toBeNull();
  expect(qc.getQueryData(["tokens"])).toBeUndefined();
  expect(writes.every((c) => c === "csrf-tok")).toBe(true);
});
