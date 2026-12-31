import { defineConfig, devices } from "@playwright/test";
const baseURLs = (process.env.MONEYROWS_E2E_BASE_URLS ?? "")
  .split(",")
  .filter(Boolean);
export default defineConfig({
  workers: process.env.MONEYROWS_E2E_SERIAL === "1" ? 1 : baseURLs.length || 1,
  metadata: { baseURLs },
  outputDir: "/work/artifacts",
  expect: { timeout: 15_000 },
  use: { ignoreHTTPSErrors: false, trace: "retain-on-failure" },
  projects: [
    {
      name: "firefox-desktop",
      use: { browserName: "firefox", viewport: { width: 1280, height: 720 } },
    },
    { name: "webkit-iphone", use: { ...devices["iPhone 13"] } },
    { name: "webkit-ipad", use: { ...devices["iPad Pro 11"] } },
  ],
});
