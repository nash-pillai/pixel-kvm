import { test, expect, APIRequestContext } from '@playwright/test';

const TOKEN = 'e2e-secret-token-2026';

async function resetHIDLog(request: APIRequestContext) {
  const resp = await request.post('/api/debug/hid-log/reset', {
    headers: { Authorization: `Bearer ${TOKEN}` },
  });
  expect(resp.ok()).toBeTruthy();
}

async function getHIDLog(request: APIRequestContext) {
  const resp = await request.get('/api/debug/hid-log', {
    headers: { Authorization: `Bearer ${TOKEN}` },
  });
  expect(resp.ok()).toBeTruthy();
  return resp.json() as Promise<{
    entries: Array<{ device: string; bytes: string }>;
    keyboardCount: number;
    mouseCount: number;
  }>;
}

function decodeBase64Bytes(b64: string): number[] {
  return Array.from(Buffer.from(b64, 'base64'));
}

test.describe('Pixel KVM E2E (Mock HID + Mock Camera)', () => {
  test('auth gate, WebRTC resolution-first UI, camera controls, BIOS hotkeys, 32+ char password typing, and disconnect watchdog', async ({
    page,
    request,
  }) => {
    // Capture WebRTC offer/answer response for direct SDP assertion
    let offerAnswer: { type?: string; sdp?: string; degradationPreference?: string } | null = null;
    page.on('response', async (res) => {
      if (res.url().endsWith('/api/webrtc/offer') && res.status() === 200) {
        try {
          offerAnswer = await res.json();
        } catch {
          // ignore
        }
      }
    });

    // 1. Auth Gate: reject invalid token, accept valid Bearer token
    await page.goto('/');
    await expect(page.locator('#auth-gate')).toBeVisible();

    await page.fill('#auth-token-input', 'wrong-token');
    await page.click('#auth-submit-btn');
    await expect(page.locator('#auth-error')).toBeVisible();
    await expect(page.locator('#auth-gate')).toBeVisible();

    await page.fill('#auth-token-input', TOKEN);
    await page.click('#auth-submit-btn');
    await expect(page.locator('#auth-gate')).toBeHidden();
    await expect(page.locator('#app-shell')).toBeVisible();

    // 2. Verify HID WebSocket & WebRTC SDP negotiation with resolution-first defaults (NOT 720p)
    await expect(page.getByTestId('hud-hid-state')).toHaveText('HID: Connected');
    await expect(page.getByTestId('hud-webrtc-state')).toHaveText(/WebRTC: (connected|Negotiated)/, {
      timeout: 15_000,
    });
    await expect(page.getByTestId('hud-resolution')).toHaveText('AUTO (3840x2160)');
    await expect(page.getByTestId('hud-fps')).toHaveText('10 FPS');
    await expect(page.getByTestId('hud-degradation')).toHaveText('maintain-resolution');

    expect(offerAnswer).not.toBeNull();
    expect(offerAnswer?.type).toBe('answer');
    expect(offerAnswer?.sdp).toContain('VP8');
    expect(offerAnswer?.degradationPreference).toBe('maintain-resolution');

    // Confirm live video frames render (either WebRTC <video> or snapshot fallback in loopback-only CI)
    await page.waitForFunction(() => {
      const v = document.getElementById('kvm-video') as HTMLVideoElement | null;
      const img = document.getElementById('kvm-snapshot-fallback') as HTMLImageElement | null;
      const hasVideo = Boolean(v && !v.hidden && v.videoWidth > 0 && v.videoHeight > 0);
      const hasFallback = Boolean(img && !img.hidden && img.naturalWidth > 0 && img.naturalHeight > 0);
      return hasVideo || hasFallback;
    }, { timeout: 15_000 });

    // 3. Change Resolution, Target FPS, Focus Lock, Exposure Lock, and Digital Zoom from the UI
    await page.selectOption('#ctrl-resolution', '1440p');
    await expect(page.getByTestId('hud-resolution')).toHaveText('1440P (2560x1440)');

    await page.selectOption('#ctrl-fps', '15');
    await expect(page.getByTestId('hud-fps')).toHaveText('15 FPS');

    await Promise.all([
      page.waitForResponse((r) => r.url().endsWith('/api/camera/controls') && r.request().method() === 'POST'),
      page.check('#ctrl-focus-lock'),
    ]);
    await Promise.all([
      page.waitForResponse((r) => r.url().endsWith('/api/camera/controls') && r.request().method() === 'POST'),
      page.check('#ctrl-exposure-lock'),
    ]);
    await Promise.all([
      page.waitForResponse((r) => r.url().endsWith('/api/camera/controls') && r.request().method() === 'POST'),
      page.locator('#ctrl-zoom').evaluate((el: HTMLInputElement) => {
        el.value = '2.5';
        el.dispatchEvent(new Event('input', { bubbles: true }));
        el.dispatchEvent(new Event('change', { bubbles: true }));
      }),
    ]);
    await expect(page.getByTestId('ctrl-zoom-value')).toHaveText('2.5x');

    // Verify backend state via /api/camera/controls
    const camResp = await request.get('/api/camera/controls', {
      headers: { Authorization: `Bearer ${TOKEN}` },
    });
    expect(camResp.ok()).toBeTruthy();
    const camData = await camResp.json();
    expect(camData.controls.resolution).toBe('1440p');
    expect(camData.controls.width).toBe(2560);
    expect(camData.controls.height).toBe(1440);
    expect(camData.controls.fps).toBe(15);
    expect(camData.controls.focusLock).toBe(true);
    expect(camData.controls.exposureLock).toBe(true);
    expect(camData.controls.zoom).toBe(2.5);
    expect(camData.controls.degradationPreference).toBe('maintain-resolution');

    // 4. BIOS Hotkey Toolbar dispatch (F2 and Ctrl+Alt+Del)
    await resetHIDLog(request);
    await page.getByTestId('hotkey-f2').click();
    await page.waitForTimeout(120);
    let logData = await getHIDLog(request);
    let kbdEntries = logData.entries.filter((e) => e.device === 'keyboard');
    expect(kbdEntries.length).toBeGreaterThanOrEqual(2);
    // F2 usage ID is 0x3b (59)
    expect(decodeBase64Bytes(kbdEntries[0].bytes)[2]).toBe(0x3b);
    expect(decodeBase64Bytes(kbdEntries[kbdEntries.length - 1].bytes)).toEqual([0, 0, 0, 0, 0, 0, 0, 0]);

    await resetHIDLog(request);
    await page.getByTestId('hotkey-cad').click();
    await page.waitForTimeout(120);
    logData = await getHIDLog(request);
    kbdEntries = logData.entries.filter((e) => e.device === 'keyboard');
    expect(kbdEntries.length).toBeGreaterThanOrEqual(2);
    // LeftCtrl (0x01) | LeftAlt (0x04) = 0x05, Delete = 0x4c
    const cadPress = decodeBase64Bytes(kbdEntries[0].bytes);
    expect(cadPress[0]).toBe(0x05);
    expect(cadPress[2]).toBe(0x4c);
    expect(decodeBase64Bytes(kbdEntries[kbdEntries.length - 1].bytes)).toEqual([0, 0, 0, 0, 0, 0, 0, 0]);

    // 5. Masked 32+ char symbol-heavy 1Password typing with configurable delay
    await resetHIDLog(request);
    const password36 = `P@ssw0rd!#$%^&*()_+-=[]{}|;:'",.<>?/`;
    expect(password36.length).toBe(36);

    await page.fill('#password-input', password36);
    await page.locator('#type-delay-slider').fill('12');
    await page.locator('#type-delay-slider').dispatchEvent('input');
    await page.getByTestId('btn-type-password').click();

    // Masked input should clear immediately after sending
    await expect(page.locator('#password-input')).toHaveValue('');
    await expect(page.getByTestId('type-status')).toContainText('Typed 36 characters (12ms delay)');

    logData = await getHIDLog(request);
    kbdEntries = logData.entries.filter((e) => e.device === 'keyboard');
    // Baseline zero + 36 presses + 36 explicit zero releases = 73 reports
    expect(kbdEntries.length).toBeGreaterThanOrEqual(73);
    expect(decodeBase64Bytes(kbdEntries[kbdEntries.length - 1].bytes)).toEqual([0, 0, 0, 0, 0, 0, 0, 0]);

    // 6. Mid-keypress WebSocket disconnect triggers Key-Release Watchdog all-zero release
    await resetHIDLog(request);
    await page.evaluate(async (tok) => {
      await new Promise<void>((resolve, reject) => {
        const ws = new WebSocket(`ws://${location.host}/ws/hid?token=${encodeURIComponent(tok)}`);
        ws.onopen = () => {
          ws.send(JSON.stringify({ type: 'keydown', code: 'ShiftLeft' }));
          ws.send(JSON.stringify({ type: 'keydown', code: 'KeyZ' }));
          setTimeout(() => {
            // Abruptly close mid-keypress without sending keyup
            ws.close();
            resolve();
          }, 60);
        };
        ws.onerror = () => reject(new Error('ws error'));
      });
    }, TOKEN);

    await page.waitForTimeout(200);
    logData = await getHIDLog(request);
    kbdEntries = logData.entries.filter((e) => e.device === 'keyboard');
    const mouseEntries = logData.entries.filter((e) => e.device === 'mouse');
    expect(kbdEntries.length).toBeGreaterThanOrEqual(3);
    expect(decodeBase64Bytes(kbdEntries[kbdEntries.length - 1].bytes)).toEqual([0, 0, 0, 0, 0, 0, 0, 0]);
    expect(mouseEntries.length).toBeGreaterThanOrEqual(1);
    expect(decodeBase64Bytes(mouseEntries[mouseEntries.length - 1].bytes)).toEqual([0, 0, 0, 0]);
  });
});
