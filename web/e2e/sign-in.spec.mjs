import {
  expect,
  openSecondaryNav,
  shot,
  startEntry,
  test,
} from "./helpers.mjs";

test("sign-in and logout journey", async ({ page, request }, { project }) => {
  const heading = (name) => page.getByRole("heading", { name });
  const sessionStatus = async () =>
    (await page.request.get("/api/v1/session")).status();
  const manifest = await (await request.get("/manifest.webmanifest")).json();
  expect(manifest.start_url).toBe("/entry");
  expect(manifest.icons?.length ?? 0).toBeGreaterThan(0);

  await startEntry(page);
  await expect(heading("New transaction")).toBeVisible();
  await expect(page).toHaveURL(/\/entry$/);
  await expect(heading("Dashboard")).toHaveCount(0);
  const nav = page.getByRole("navigation", { name: "Primary" });
  await expect(nav).toBeInViewport();
  if (project.name === "webkit-iphone") {
    await page
      .getByRole("button", { name: "Create category" })
      .scrollIntoViewIfNeeded();
    expect(await page.evaluate(() => window.scrollY)).toBeGreaterThan(0);
    await expect(nav).toBeInViewport();
    await expect(
      page.getByRole("button", { name: "Open navigation menu" }),
    ).toBeInViewport();
  }
  await shot(page, project, "entry");
  expect(await sessionStatus()).toBe(200);

  await openSecondaryNav(page, project);
  await page.getByRole("button", { name: "Log out" }).click();
  await expect(page).toHaveURL(/\/signed-out$/);
  await expect(page.getByRole("link", { name: "Sign in" })).toBeVisible();
  await shot(page, project, "signed-out");
  expect(await sessionStatus()).toBe(401);
});
