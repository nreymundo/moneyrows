import { screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, expect, it, vi } from "vitest";
import {
  btnIn,
  cleanupAppTest,
  emptySuggestions,
  expectAlert,
  groceriesCat,
  jsonRes,
  noDlg,
  renderApp,
  roleBtn,
  set,
} from "../../test/harness.tsx";

afterEach(cleanupAppTest);

it("references: entry review, uncertain gate, conflicts, restore and 401 in modal", async () => {
  const user = userEvent.setup();
  type R = Record<string, unknown>;
  const ts = "2026-01-10T00:00:00Z";
  const archId = "22222222-1111-4111-8111-111111111111";
  const g = { group: "expense" };
  const mk = (id: string, name: string, etag: string, x?: R): R =>
    Object.assign({ id, name, etag, in_use: false }, x);
  const cat = mk(groceriesCat.id, "Groceries", '"c1"', g);
  const arch = mk(archId, "Straße", '"a1"', { ...g, archived_at: ts });
  const cp = mk("aaaaaaaa-1111-4111-8111-111111111111", "Corner Shop", '"p1"');
  const dir = { categories: [cat, arch], counterparties: [cp] };
  const setRef = (r: R, name: string, etag: string) =>
    Object.assign(r, { name, etag });
  const refRes: Response[] = [];
  const writes: (() => Response | Promise<Response>)[] = [];
  const reqs: R[] = [];
  const queue = (s: number, patch?: () => void, body: unknown = {}) =>
    writes.push(() => {
      patch?.();
      return jsonRes(body, s);
    });
  const archErr = { code: "category_archived", category_id: archId };
  vi.stubGlobal("fetch", async (req: Request) => {
    const p = new URL(req.url).pathname;
    if (p === "/api/v1/session") return jsonRes({ csrf_token: "csrf-1" });
    if (p === "/api/v1/entry-suggestions") return jsonRes(emptySuggestions);
    if (p === "/api/v1/categories" && req.method === "GET")
      return jsonRes({ categories: [cat] });
    if (p === "/api/v1/references") return refRes.shift() ?? jsonRes(dir);
    const body: unknown = req.method === "DELETE" ? null : await req.json();
    reqs.push({ method: req.method, etag: req.headers.get("if-match"), body });
    if (p === "/api/v1/categories") return jsonRes(archErr, 409);
    return writes.shift()!();
  });
  const qBtn = (n: string, el = document.body) =>
    within(el).queryByRole("button", { name: n });
  const hit = (el: HTMLElement, n: string) => user.click(btnIn(el, n));
  const row = async (t: string) => (await screen.findByText(t)).closest("li")!;
  const lastIs = (o: object) => expect(reqs.at(-1)).toMatchObject(o);
  const rename = async (t: string, next: string) => {
    await hit(await row(t), "Rename");
    const d = await screen.findByRole("dialog", { name: /rename/i });
    set(within(d).getByLabelText("New name"), next);
    await hit(d, "Save name");
    return d;
  };
  const reapply = async (d: HTMLElement, etag: string, name: string) => {
    await hit(d, "Review my changes");
    await hit(d, "Apply my changes");
    await noDlg();
    lastIs({ etag, body: { name } });
  };
  renderApp("/entry");
  set(await screen.findByLabelText("Category name"), "STRASSE");
  await waitFor(() => expect(roleBtn("Create category").disabled).toBe(false));
  await user.click(roleBtn("Create category"));
  await screen.findByText(/Straße/);
  await user.selectOptions(screen.getByLabelText("Category group"), "income");
  expect(qBtn("Restore category")).toBeNull();
  await user.selectOptions(screen.getByLabelText("Category group"), "expense");
  await user.click(roleBtn("Create category"));
  await screen.findByText(/Straße/);
  queue(412, () => setRef(arch, "Hauptstraße", '"a2"'));
  queue(200, () => delete arch["archived_at"]);
  await user.click(roleBtn("Restore category"));
  await screen.findByText(/Reviewed: Straße \(Archived\)\. Saved: Hauptstraße/);
  expect(qBtn("Apply my changes")).toBeNull();
  expect(roleBtn("Use saved version")).toBeTruthy();
  await user.click(roleBtn("Review my changes"));
  lastIs({ etag: '"a1"' });
  await user.click(roleBtn("Apply my changes"));
  await screen.findByText("Category restored.");
  lastIs({ etag: '"a2"', body: { archived: false } });
  await user.click(screen.getByRole("link", { name: "References" }));
  queue(412, () => {
    setRef(cat, "Market", '"c2"');
    refRes.push(jsonRes({}, 503));
  });
  queue(200, () => setRef(cat, "Supermarket", '"c3"'));
  const cDlg = await rename("Groceries", "Supermarket");
  expect(cDlg.textContent).not.toMatch(/deleted elsewhere/i);
  await hit(cDlg, "Retry refresh");
  await within(cDlg).findByText(/Market.*Supermarket/);
  await reapply(cDlg, '"c2"', "Supermarket");
  queue(412, () => setRef(cat, "Supermarket EU", '"c4"'));
  await hit(await row("Supermarket"), "Archive");
  const aDlg = await screen.findByRole("dialog");
  expect(aDlg.textContent).toMatch(/Active.*Supermarket EU.*Active/i);
  await hit(aDlg, "Use saved version");
  queue(409, undefined, archErr);
  queue(409, undefined, archErr);
  queue(200);
  const colDlg = await rename("Supermarket EU", "STRASSE");
  await within(colDlg).findByText(/already exists/i);
  expect(qBtn("Restore category", colDlg)).toBeNull();
  arch["archived_at"] = ts;
  await hit(colDlg, "Save name");
  await within(colDlg).findByText(/Hauptstraße/);
  await hit(colDlg, "Restore category");
  await noDlg();
  lastIs({ etag: '"a2"', body: { archived: false } });
  queue(401);
  const eDlg = await rename("Supermarket EU", "Draft Kept");
  await within(eDlg).findByRole("link", { name: /sign in in a new tab/i });
  expect(within(eDlg).getByDisplayValue("Draft Kept")).toBeTruthy();
  await hit(eDlg, "Check session");
  await waitFor(() => expect(within(eDlg).queryByText(/session/i)).toBeNull());
  await hit(eDlg, "Cancel");
  queue(412, () => setRef(cp, "Corner Deli", '"p2"'));
  queue(200, () => setRef(cp, "Corner Bakery", '"p3"'));
  queue(503, () => refRes.push(jsonRes({}, 503)));
  const pDlg = await rename("Corner Shop", "Corner Bakery");
  expect(pDlg.textContent).toMatch(/Corner Deli.*Corner Bakery/);
  await reapply(pDlg, '"p2"', "Corner Bakery");
  await rename("Corner Bakery", "Uncertain");
  await expectAlert(/could not refresh references/i);
  const cpLi = await row("Corner Bakery");
  expect(btnIn(cpLi, "Rename").disabled).toBe(true);
  await user.click(roleBtn("Retry"));
  await waitFor(() => expect(btnIn(cpLi, "Rename").disabled).toBe(false));
  let resolveDel!: (r: Response) => void;
  writes.push(() => new Promise((r) => (resolveDel = r)));
  window.dispatchEvent(new Event("offline"));
  try {
    await hit(cpLi, "Delete");
    const delDlg = await screen.findByRole("dialog");
    await hit(delDlg, "Delete");
    await waitFor(() => lastIs({ method: "DELETE", etag: '"p3"' }));
    for (const n of ["Cancel", "Close dialog", "Delete"])
      expect(btnIn(delDlg, n).disabled).toBe(true);
    await user.keyboard("{Escape}");
    expect(screen.getByRole("dialog")).toBeTruthy();
    resolveDel(jsonRes({}, 404));
    await noDlg();
  } finally {
    window.dispatchEvent(new Event("online"));
  }
  await expectAlert(/deleted elsewhere/i);
});
