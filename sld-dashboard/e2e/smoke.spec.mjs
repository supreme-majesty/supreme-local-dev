import { test, expect } from "@playwright/test";

/**
 * End-to-end smoke suite for Supreme Local Dev dashboard.
 *
 * Run against a live SLD control plane:
 *   SLD_URL=http://127.0.0.1:2025 SLD_TOKEN=<admin-token> npm run test:e2e
 *
 * Without SLD_TOKEN, verifies the bundle loads cleanly with zero uncaught page
 * errors (catching circular chunk imports / blank-screen regressions).
 */

test("dashboard bundle boots without runtime or module errors", async ({ page }) => {
  const pageErrors = [];
  const consoleErrors = [];
  page.on("pageerror", (err) => pageErrors.push(err.message));
  page.on("console", (msg) => {
    if (msg.type() === "error") consoleErrors.push(msg.text());
  });

  await page.goto("/", { waitUntil: "networkidle" });
  const rootHTML = await page.locator("#root").innerHTML();
  expect(rootHTML.trim().length).toBeGreaterThan(20);
  expect(pageErrors, `Uncaught page errors: ${pageErrors.join("; ")}`).toEqual([]);
  // Ignore expected 401 auth status checks if not signed in; fail on JS/module errors.
  const jsErrors = consoleErrors.filter((e) => !e.includes("401"));
  expect(jsErrors, `Console errors: ${jsErrors.join("; ")}`).toEqual([]);
});

test.describe("authenticated dashboard smoke", () => {
  const token = process.env.SLD_TOKEN;
  test.skip(!token, "Set SLD_TOKEN to run authenticated E2E page checks");

  test.beforeEach(async ({ page }) => {
    await page.goto(`/#token=${encodeURIComponent(token)}`, { waitUntil: "networkidle" });
  });

  const routes = [
    { path: "/", heading: /Dashboard|Supreme Local Dev/i },
    { path: "/projects", heading: /Projects/i },
    { path: "/plugins", heading: /Plugins/i },
    { path: "/xray", heading: /X-Ray/i },
    { path: "/xray?mode=captures", heading: /X-Ray/i },
    { path: "/xray?mode=dumps", heading: /X-Ray/i },
    { path: "/redis", heading: /Redis Browser/i },
    { path: "/mail", heading: /Mail/i },
    { path: "/share", heading: /Share/i },
    { path: "/system", heading: /System Status/i },
    { path: "/settings", heading: /Settings/i },
  ];

  for (const r of routes) {
    test(`loads ${r.path} with zero page errors`, async ({ page }) => {
      const pageErrors = [];
      page.on("pageerror", (err) => pageErrors.push(err.message));

      await page.goto(r.path, { waitUntil: "networkidle" });
      await expect(page.locator("h1").first()).toContainText(r.heading);
      expect(pageErrors).toEqual([]);
    });
  }

  test("command palette opens via Ctrl+K and closes via Escape", async ({ page }) => {
    await page.goto("/projects", { waitUntil: "networkidle" });
    await page.keyboard.press("Control+k");
    await expect(page.getByPlaceholder("Type a command or search...")).toBeVisible();
    await page.keyboard.press("Escape");
    await expect(page.getByPlaceholder("Type a command or search...")).not.toBeVisible();
  });

  test("system status shows Docker Disk Usage & Safe Cleanup card", async ({ page }) => {
    await page.goto("/system", { waitUntil: "networkidle" });
    await expect(page.getByText("Docker Disk Usage & Safe Cleanup")).toBeVisible();
    await expect(page.getByText(/Protected — never auto-pruned/i)).toBeVisible();
  });

  test("settings shows Default Code Editor and Automation controls", async ({ page }) => {
    await page.goto("/settings", { waitUntil: "networkidle" });
    await expect(page.getByText("Default Code Editor")).toBeVisible();
    await expect(page.getByText("Auto-sleep idle projects")).toBeVisible();
  });
});

