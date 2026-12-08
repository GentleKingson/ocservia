import { defineConfig, devices } from "@playwright/test";

const parsedWorkers = Number(process.env.PLAYWRIGHT_WORKERS);
const workers =
  Number.isInteger(parsedWorkers) && parsedWorkers > 0 ? parsedWorkers : 1;
const externalBaseURL = process.env.PLAYWRIGHT_BASE_URL;
const previewURL = "http://127.0.0.1:4173";

export default defineConfig({
  testDir: "./e2e",
  outputDir: process.env.PLAYWRIGHT_OUTPUT_DIR ?? "test-results",
  reporter: "line",
  timeout: 30_000,
  expect: { timeout: 10_000 },
  retries: 0,
  workers,
  projects: [
    {
      name: "desktop",
      use: { ...devices["Desktop Chrome"], browserName: "chromium" },
    },
  ],
  ...(externalBaseURL === undefined && {
    webServer: {
      command:
        "./node_modules/.bin/vite preview --host 127.0.0.1 --port 4173 --strictPort",
      url: previewURL,
      reuseExistingServer: false,
      gracefulShutdown: { signal: "SIGTERM", timeout: 5_000 },
    },
  }),
  use: {
    baseURL: externalBaseURL ?? previewURL,
    screenshot: "only-on-failure",
    trace: "off",
    video: "off",
  },
});
