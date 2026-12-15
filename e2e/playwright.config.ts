import { defineConfig } from '@playwright/test';
import * as fs from 'fs';
import * as os from 'os';
import * as path from 'path';

const PORT = 18443;
const TOKEN = 'e2e-secret-token-2026';

function detectChromiumExecutable(): string | undefined {
  if (process.env.PLAYWRIGHT_CHROMIUM_EXECUTABLE_PATH) {
    return process.env.PLAYWRIGHT_CHROMIUM_EXECUTABLE_PATH;
  }
  const cacheDir = path.join(os.homedir(), '.cache', 'ms-playwright');
  if (!fs.existsSync(cacheDir)) return undefined;
  const entries = fs.readdirSync(cacheDir).filter((d) => d.startsWith('chromium-')).sort().reverse();
  for (const dir of entries) {
    const candidate = path.join(cacheDir, dir, 'chrome-linux64', 'chrome');
    if (fs.existsSync(candidate)) {
      return candidate;
    }
  }
  return undefined;
}

export default defineConfig({
  testDir: './tests',
  timeout: 45_000,
  expect: {
    timeout: 15_000,
  },
  fullyParallel: false,
  workers: 1,
  reporter: 'list',
  use: {
    baseURL: `http://127.0.0.1:${PORT}`,
    headless: true,
    launchOptions: {
      executablePath: detectChromiumExecutable(),
      args: [
        '--use-fake-ui-for-media-stream',
        '--autoplay-policy=no-user-gesture-required',
      ],
    },
  },
  webServer: {
    command: `../bin/pixel-kvm --listen 127.0.0.1:${PORT} --token ${TOKEN} --mock-hid --mock-camera`,
    url: `http://127.0.0.1:${PORT}/api/health`,
    reuseExistingServer: false,
    timeout: 15_000,
  },
});
