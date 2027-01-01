// Browser end-to-end test for the embedded Web console. Requires a running
// notify-hub instance with a fresh database whose initial admin credential
// matches NOTIFY_ADMIN_USERNAME / NOTIFY_ADMIN_PASSWORD.
//
//   NOTIFY_UI_URL=http://127.0.0.1:8080 \
//   NOTIFY_ADMIN_USERNAME=admin \
//   NOTIFY_ADMIN_PASSWORD=notify-hub \
//   node scripts/ui_test.mjs
//
// Install dependencies once:
//   cd scripts && npm ci && npx playwright install chromium

import assert from 'node:assert/strict';
import { mkdir, mkdtemp, readFile, writeFile } from 'node:fs/promises';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { chromium, request } from 'playwright';

const base = (process.env.NOTIFY_UI_URL || 'http://127.0.0.1:8080').replace(/\/+$/, '');
const initialUsername = process.env.NOTIFY_ADMIN_USERNAME || 'admin';
const initialPassword = process.env.NOTIFY_ADMIN_PASSWORD || 'notify-hub';
const screenshotDir = process.env.NOTIFY_UI_SCREENSHOT_DIR ||
  await mkdtemp(join(tmpdir(), 'notify-hub-browser-e2e-'));
const downloadDir = await mkdtemp(join(tmpdir(), 'notify-hub-browser-downloads-'));
const headless = process.env.NOTIFY_UI_HEADLESS !== 'false';

const suffix = `${Date.now()}-${Math.floor(Math.random() * 10000)}`;
const channelName = `browser-log-${suffix}`;
const imPushChannelName = `browser-im-push-${suffix}`;
const imPushURL = 'https://bridge.example.com/api/dsh-im-push/send';
const barkChannelName = `browser-bark-${suffix}`;
const barkURL = 'https://bark.example.com';
const barkDeviceKey = 'example-bark-device-key';
const barkGroup = `browser-bark-group-${suffix}`;
const barkGroupEdited = `${barkGroup}-edited`;
const qqAccountName = `browser-qq-account-${suffix}`;
const qqAccountNameEdited = `${qqAccountName}-edited`;
const qqAccountAppID = '1000000101';
const qqAccountSecret = 'browser-qq-account-secret';
const qqChannelName = `browser-qq-channel-${suffix}`;
const qqTargetId = `group-openid-${suffix}`;
const qqTargetIdEdited = `user-openid-${suffix}`;
const mockBridgeURL = (process.env.NOTIFY_UI_MOCK_BRIDGE_URL || 'http://127.0.0.1:18082').replace(/\/+$/, '');
const qqScanAccountName = `browser-qq-scan-${suffix}`;
const qqScanAppID = '1000000201';
const qqScanSecret = 'mock-scanned-secret-1';
const qqScanMismatchAppID = '1000000202';
const qqScanMismatchSecret = 'mock-scanned-secret-2';
const qqScanExpiredName = `browser-qq-expired-${suffix}`;
const qqScanCancelName = `browser-qq-cancel-${suffix}`;
const mockGroupTarget = 'mock-group-openid-1';
const mockC2CTarget = 'mock-user-openid-1';
const qqSkipAccountName = `browser-qq-skip-account-${suffix}`;
const qqSkipAccountAppID = '1000000102';
const qqSkipAccountSecret = 'browser-qq-skip-secret';
const qqSkipChannelName = `browser-qq-skip-channel-${suffix}`;
const qqRouteName = `QQ 路由-${suffix}`;
const qqSkippedTitle = `QQ 跳过通知-${suffix}`;
const qqSkippedKeyword = `browser-qq-skipped-${suffix}`;
const qqSkippedContent = `QQ 禁用渠道跳过测试 ${qqSkippedKeyword}`;
const appName = `浏览器应用-${suffix}`;
const routeName = `告警路由-${suffix}`;
const routeNameEdited = `${routeName}-已编辑`;
const route2Name = `审计路由-${suffix}`;
const skippedTitle = `浏览器跳过通知-${suffix}`;
const skippedKeyword = `browser-skipped-${suffix}`;
const skippedContent = `路由级别过滤测试 ${skippedKeyword}`;
const routeFailedTitle = `浏览器路由失败-${suffix}`;
const routeFailedKeyword = `browser-route-failed-${suffix}`;
const notificationTitle = `浏览器通知-${suffix}`;
const notificationKeyword = `browser-e2e-keyword-${suffix}`;
const notificationContent = `浏览器端到端测试内容 ${notificationKeyword}`;
const newPassword = `Browser-E2E-${Date.now()}-${Math.random().toString(36).slice(2, 8)}`;

let browser;
let context;
let apiClient;
let page;
const pageErrors = [];

function pad2(value) {
  return String(value).padStart(2, '0');
}

function localDateTimeInput(date) {
  return `${date.getFullYear()}-${pad2(date.getMonth() + 1)}-${pad2(date.getDate())}T${pad2(date.getHours())}:${pad2(date.getMinutes())}`;
}

function responseMatches(method, path, expectedStatus) {
  return (response) => {
    if (response.request().method() !== method) return false;
    const url = new URL(response.url());
    if (url.pathname !== path) return false;
    return expectedStatus === undefined || response.status() === expectedStatus;
  };
}

async function clickAndWait(locator, method, path, expectedStatus = 200) {
  const responsePromise = page.waitForResponse(responseMatches(method, path, expectedStatus));
  await locator.click();
  return responsePromise;
}

async function submitAndWait(formSelector, method, path, expectedStatus = 200) {
  return clickAndWait(
    page.locator(`${formSelector} button[type="submit"]`),
    method,
    path,
    expectedStatus,
  );
}

async function clickWithConfirm(locator, method, path, expectedStatus, messagePattern) {
  const responsePromise = page.waitForResponse(responseMatches(method, path, expectedStatus));
  const dialogPromise = page.waitForEvent('dialog');
  const clickPromise = locator.click();
  const dialog = await dialogPromise;
  assert.equal(dialog.type(), 'confirm', 'destructive actions must require confirmation');
  if (messagePattern) assert.match(dialog.message(), messagePattern);
  await dialog.accept();
  await clickPromise;
  return responsePromise;
}

async function goNav(route, waitSelector) {
  await page.locator(`a.nav-item[href="#/${route}"]`).click();
  await page.locator(waitSelector).first().waitFor({ state: 'visible' });
}

async function waitForNotificationsLoaded() {
  await page.waitForFunction(() => !document.body.innerText.includes('正在加载通知记录'));
}

async function downloadText(trigger) {
  const downloadPromise = page.waitForEvent('download');
  await trigger.click();
  const download = await downloadPromise;
  const suggestedFilename = download.suggestedFilename();
  const target = join(downloadDir, `${Date.now()}-${suggestedFilename}`);
  await download.saveAs(target);
  return { suggestedFilename, text: await readFile(target, 'utf8') };
}

async function mockBridgeState() {
  const response = await fetch(`${mockBridgeURL}/__mock/state`);
  assert.equal(response.status, 200, 'mock bridge state endpoint must be reachable');
  return response.json();
}

async function waitForMockBridgeDeleted(sessionId) {
  const deadline = Date.now() + 5000;
  while (Date.now() < deadline) {
    const state = await mockBridgeState();
    if ((state.deleted || []).includes(sessionId)) return state;
    await new Promise((resolve) => setTimeout(resolve, 100));
  }
  throw new Error(`mock bridge did not receive DELETE for ${sessionId}`);
}

try {
  browser = await chromium.launch({
    headless,
    channel: process.env.NOTIFY_UI_CHANNEL || 'chromium',
  });
  context = await browser.newContext({
    baseURL: base,
    viewport: { width: 1440, height: 960 },
    acceptDownloads: true,
  });
  apiClient = await request.newContext({ baseURL: base });
  page = await context.newPage();
  page.on('pageerror', (err) => pageErrors.push(String(err)));
  page.on('console', (msg) => {
    if (msg.type() === 'error' && !msg.text().startsWith('Failed to load resource')) {
      pageErrors.push(`console: ${msg.text()}`);
    }
  });

  // 1. Login, forced password change and session cookie checks.
  await page.goto(`${base}/`);
  await page.locator('#login-username').waitFor({ state: 'visible' });
  assert.equal(await page.title(), 'notify-hub 管理台');
  await page.fill('#login-username', initialUsername);
  await page.fill('#login-password', initialPassword);
  const loginResponse = await submitAndWait('form[data-form="login"]', 'POST', '/api/v1/session', 200);
  const loginData = await loginResponse.json();
  assert.equal(loginData.must_change_password, true, 'fresh account must require password change');
  await page.locator('#change-current-password').waitFor({ state: 'visible' });
  assert.equal(await page.locator('.app-shell').count(), 0, 'shell must stay hidden before password change');

  await page.fill('#change-current-password', initialPassword);
  await page.fill('#change-new-password', newPassword);
  await page.fill('#change-confirm-password', newPassword);
  const passwordResponse = await submitAndWait(
    'form[data-form="change-password"]',
    'POST',
    '/api/v1/session/password',
    200,
  );
  const passwordData = await passwordResponse.json();
  assert.equal(passwordData.must_change_password, false, 'password change must clear forced flag');
  await page.locator('#send-title').waitFor({ state: 'visible' });

  const sessionCookie = (await context.cookies(base)).find((cookie) => cookie.name === 'notify_hub_session');
  assert.ok(sessionCookie, 'session cookie must be set after login');
  assert.equal(sessionCookie.httpOnly, true, 'session cookie must be HttpOnly');
  assert.equal(sessionCookie.sameSite, 'Strict', 'session cookie must be SameSite=Strict');
  assert.equal(sessionCookie.secure, false, 'plain HTTP test should not set Secure cookie');
  assert.equal(
    await page.evaluate(() => localStorage.length + sessionStorage.length),
    0,
    'browser storage must not contain credentials',
  );

  // 2. Channels: create a failing log channel (debug level is filtered by the
  // info-level test server) and later update its level through the UI.
  await goNav('channels', 'button[data-action="new-channel"]');
  await page.locator('button[data-action="new-channel"]').click();
  await page.locator('#channel-modal-title').waitFor({ state: 'visible' });
  await page.fill('#channel-name', channelName);
  await page.selectOption('#channel-type', 'log');
  await page.locator('#channel-log-level').waitFor({ state: 'visible' });
  await page.selectOption('#channel-log-level', 'debug');
  const channelResponse = await submitAndWait('form[data-form="channel"]', 'POST', '/api/v1/channels', 201);
  const channel = await channelResponse.json();
  const channelId = channel.id;
  assert.ok(channelId, 'created channel must have an id');
  await page.locator('#channel-modal-title').waitFor({ state: 'detached' });
  const channelRow = () => page.locator('.table-card .data-table tbody tr', { hasText: channelName });
  await channelRow().waitFor({ state: 'visible' });
  assert.match(await channelRow().textContent(), /level=debug/);

  // 2.1. IM push bridge channel: alias is primary; target/bot are collapsed optional overrides.
  await page.locator('button[data-action="new-channel"]').click();
  await page.locator('#channel-modal-title').waitFor({ state: 'visible' });
  await page.fill('#channel-name', imPushChannelName);
  await page.selectOption('#channel-type', 'im_push_bridge');
  await page.locator('#channel-im-push-alias').waitFor({ state: 'visible' });
  assert.equal(await page.locator('#channel-im-push-advanced').evaluate((el) => el.open), false, 'new channel advanced fields must start collapsed');
  assert.equal(await page.inputValue('#channel-im-push-target'), '', 'new channel target must default blank');
  assert.equal(await page.inputValue('#channel-im-push-bot'), '', 'new channel bot must default blank');
  await page.fill('#channel-im-push-url', imPushURL);
  await page.fill('#channel-im-push-alias', 'wechat-pf');
  await page.fill('#channel-im-push-secret', 'browser-bridge-secret-0123');
  await page.fill('#channel-im-push-timeout', '7');
  const imPushResponse = await submitAndWait('form[data-form="channel"]', 'POST', '/api/v1/channels', 201);
  const imPushChannel = await imPushResponse.json();
  assert.equal(imPushChannel.type, 'im_push_bridge');
  assert.equal(imPushChannel.config.secret, '***', 'secret must be redacted in channel response');
  assert.equal(imPushChannel.config.url, imPushURL);
  assert.equal(imPushChannel.config.alias, 'wechat-pf');
  assert.equal(imPushChannel.config.target, undefined, 'target must be omitted when not filled');
  assert.equal(imPushChannel.config.bot, undefined, 'bot must be omitted when not filled');
  await page.locator('#channel-modal-title').waitFor({ state: 'detached' });
  const imPushRow = () => page.locator('.table-card .data-table tbody tr', { hasText: imPushChannelName });
  await imPushRow().waitFor({ state: 'visible' });
  const imPushSummary = await imPushRow().locator('.config-summary').textContent();
  assert.ok(imPushSummary.includes(imPushURL), 'channel summary must show bridge URL');
  assert.ok(imPushSummary.includes('alias=wechat-pf'), 'channel summary must show alias');
  assert.ok(!imPushSummary.includes('target='), 'channel summary must not show empty target');
  assert.ok(!imPushSummary.includes('bot='), 'channel summary must not show empty bot');
  assert.match(await imPushRow().textContent(), /IM 推送桥/);

  await imPushRow().locator('button[data-action="edit-channel"]').click();
  await page.locator('#channel-modal-title').waitFor({ state: 'visible' });
  assert.equal(await page.inputValue('#channel-im-push-secret'), '', 'secret input must stay blank on edit');
  assert.match(await page.locator('#channel-im-push-secret').getAttribute('placeholder'), /留空保留原密钥/);
  assert.equal(await page.inputValue('#channel-im-push-alias'), 'wechat-pf');
  assert.equal(await page.locator('#channel-im-push-advanced').evaluate((el) => el.open), false, 'alias-only channel advanced fields must stay collapsed');
  await page.fill('#channel-im-push-alias', 'wechat-ops');
  await page.fill('#channel-im-push-timeout', '9');
  const imPushPatchResponse = await submitAndWait(
    'form[data-form="channel"]',
    'PATCH',
    `/api/v1/channels/${imPushChannel.id}`,
    200,
  );
  const imPushPatched = await imPushPatchResponse.json();
  assert.equal(imPushPatched.config.secret, '***');
  assert.equal(imPushPatched.config.timeout_seconds, 9);
  assert.equal(imPushPatched.config.alias, 'wechat-ops');
  assert.equal(imPushPatched.config.target, undefined);
  assert.equal(imPushPatched.config.bot, undefined);
  await page.locator('#channel-modal-title').waitFor({ state: 'detached' });
  await imPushRow().locator('.config-summary', { hasText: 'alias=wechat-ops' }).waitFor({ state: 'visible' });
  const updatedSummary = await imPushRow().locator('.config-summary').textContent();
  assert.ok(updatedSummary.includes('alias=wechat-ops'));
  assert.ok(!updatedSummary.includes('target='));
  assert.ok(!updatedSummary.includes('bot='));

  // Expand advanced overrides, fill target/bot, verify persistence, then clear them.
  await imPushRow().locator('button[data-action="edit-channel"]').click();
  await page.locator('#channel-modal-title').waitFor({ state: 'visible' });
  await page.locator('#channel-im-push-advanced summary').click();
  assert.equal(await page.locator('#channel-im-push-advanced').evaluate((el) => el.open), true);
  await page.fill('#channel-im-push-target', 'tgt_override');
  await page.fill('#channel-im-push-bot', 'wx_override');
  const overrideResponse = await submitAndWait(
    'form[data-form="channel"]',
    'PATCH',
    `/api/v1/channels/${imPushChannel.id}`,
    200,
  );
  const overridden = await overrideResponse.json();
  assert.equal(overridden.config.alias, 'wechat-ops');
  assert.equal(overridden.config.target, 'tgt_override');
  assert.equal(overridden.config.bot, 'wx_override');
  await page.locator('#channel-modal-title').waitFor({ state: 'detached' });
  await imPushRow().locator('.config-summary', { hasText: 'target=tgt_override' }).waitFor({ state: 'visible' });
  const overrideSummary = await imPushRow().locator('.config-summary').textContent();
  assert.ok(overrideSummary.includes('alias=wechat-ops'));
  assert.ok(overrideSummary.includes('target=tgt_override'));
  assert.ok(overrideSummary.includes('bot=wx_override'));

  await imPushRow().locator('button[data-action="edit-channel"]').click();
  await page.locator('#channel-modal-title').waitFor({ state: 'visible' });
  assert.equal(await page.locator('#channel-im-push-advanced').evaluate((el) => el.open), true, 'saved target/bot must auto-expand advanced fields on edit');
  await page.fill('#channel-im-push-target', '');
  await page.fill('#channel-im-push-bot', '');
  const clearResponse = await submitAndWait(
    'form[data-form="channel"]',
    'PATCH',
    `/api/v1/channels/${imPushChannel.id}`,
    200,
  );
  const cleared = await clearResponse.json();
  assert.equal(cleared.config.alias, 'wechat-ops');
  assert.equal(cleared.config.target, undefined);
  assert.equal(cleared.config.bot, undefined);
  await page.locator('#channel-modal-title').waitFor({ state: 'detached' });
  await page.waitForFunction((name) => {
    const row = [...document.querySelectorAll('.table-card .data-table tbody tr')].find((item) => item.textContent.includes(name));
    const summary = row?.querySelector('.config-summary')?.textContent || '';
    return summary.includes('alias=wechat-ops') && !summary.includes('target=') && !summary.includes('bot=');
  }, imPushChannelName);
  const clearedSummary = await imPushRow().locator('.config-summary').textContent();
  assert.ok(clearedSummary.includes('alias=wechat-ops'));
  assert.ok(!clearedSummary.includes('target='));
  assert.ok(!clearedSummary.includes('bot='));

  // 2.2. Bark channel: server URL, group/level defaults, and write-only device key;
  // edit pre-fills group/level and leaves key blank to preserve it.
  await page.locator('button[data-action="new-channel"]').click();
  await page.locator('#channel-modal-title').waitFor({ state: 'visible' });
  await page.fill('#channel-name', barkChannelName);
  await page.selectOption('#channel-type', 'bark');
  await page.locator('#channel-bark-url').waitFor({ state: 'visible' });
  assert.equal(await page.inputValue('#channel-bark-group'), 'notify-hub', 'Bark group must default to notify-hub');
  assert.equal(await page.inputValue('#channel-bark-level'), 'active', 'Bark level must default to active');
  await page.fill('#channel-bark-url', barkURL);
  await page.fill('#channel-bark-group', barkGroup);
  await page.selectOption('#channel-bark-level', 'timeSensitive');
  await page.fill('#channel-bark-device-key', barkDeviceKey);
  await page.fill('#channel-bark-timeout', '7');
  const barkResponse = await submitAndWait('form[data-form="channel"]', 'POST', '/api/v1/channels', 201);
  const barkChannel = await barkResponse.json();
  assert.equal(barkChannel.type, 'bark');
  assert.equal(barkChannel.config.url, barkURL);
  assert.equal(barkChannel.config.group, barkGroup);
  assert.equal(barkChannel.config.level, 'timeSensitive');
  assert.equal(barkChannel.config.device_key, '***', 'device key must be redacted in channel response');
  assert.equal(barkChannel.config.timeout_seconds, 7);
  assert.equal(JSON.stringify(barkChannel).includes(barkDeviceKey), false, 'channel response must not expose device key');
  await page.locator('#channel-modal-title').waitFor({ state: 'detached' });
  const barkRow = () => page.locator('.table-card .data-table tbody tr', { hasText: barkChannelName });
  await barkRow().waitFor({ state: 'visible' });
  assert.match(await barkRow().textContent(), /Bark/);
  const barkTypeBadge = barkRow().locator('.badge-type');
  assert.equal(await barkTypeBadge.textContent(), 'Bark');
  const barkBadgeColors = await barkTypeBadge.evaluate((el) => {
    const style = getComputedStyle(el);
    return { background: style.backgroundColor, color: style.color };
  });
  assert.equal(barkBadgeColors.background, 'rgb(255, 237, 213)', 'Bark type badge must have a background color');
  assert.equal(barkBadgeColors.color, 'rgb(194, 65, 12)', 'Bark type badge must have a text color');
  const barkSummary = await barkRow().locator('.config-summary').textContent();
  assert.ok(barkSummary.includes(barkURL), 'Bark summary must show server URL');
  assert.ok(barkSummary.includes(`group=${barkGroup}`), 'Bark summary must show group');
  assert.ok(barkSummary.includes('level=timeSensitive'), 'Bark summary must show level');
  assert.ok(barkSummary.includes('device_key=***'), 'Bark summary must mask device key');
  assert.ok(!barkSummary.includes(barkDeviceKey), 'Bark summary must not expose device key');

  await barkRow().locator('button[data-action="edit-channel"]').click();
  await page.locator('#channel-modal-title').waitFor({ state: 'visible' });
  assert.equal(await page.inputValue('#channel-bark-device-key'), '', 'edit must not echo device key');
  assert.match(await page.locator('#channel-bark-device-key').getAttribute('placeholder'), /留空保留原密钥/);
  assert.equal(await page.inputValue('#channel-bark-url'), barkURL);
  assert.equal(await page.inputValue('#channel-bark-group'), barkGroup);
  assert.equal(await page.inputValue('#channel-bark-level'), 'timeSensitive');
  assert.equal(await page.inputValue('#channel-bark-timeout'), '7');
  await page.fill('#channel-bark-group', barkGroupEdited);
  await page.selectOption('#channel-bark-level', 'passive');
  await page.fill('#channel-bark-timeout', '9');
  const barkPatchResponse = await submitAndWait(
    'form[data-form="channel"]',
    'PATCH',
    `/api/v1/channels/${barkChannel.id}`,
    200,
  );
  const barkPatched = await barkPatchResponse.json();
  assert.equal(barkPatched.config.url, barkURL);
  assert.equal(barkPatched.config.group, barkGroupEdited);
  assert.equal(barkPatched.config.level, 'passive');
  assert.equal(barkPatched.config.device_key, '***');
  assert.equal(barkPatched.config.timeout_seconds, 9);
  await page.locator('#channel-modal-title').waitFor({ state: 'detached' });
  await barkRow().locator('.config-summary', { hasText: `group=${barkGroupEdited}` }).waitFor({ state: 'visible' });
  const barkUpdatedSummary = await barkRow().locator('.config-summary').textContent();
  assert.ok(barkUpdatedSummary.includes(barkURL));
  assert.ok(barkUpdatedSummary.includes('level=passive'));
  assert.ok(barkUpdatedSummary.includes('device_key=***'));

  // 2.3. QQ bot account and qq_bot channel: shared account CRUD/redaction,
  // channel form/summary, delete protection, cleanup, and a disabled channel
  // for the route-skip scenario below.
  await page.locator('button.tab[data-tab="qqbot-accounts"]').click();
  await page.locator('button[data-action="new-qqbot-account"]').waitFor({ state: 'visible' });
  await page.locator('button[data-action="new-qqbot-account"]').click();
  await page.locator('#qqbot-account-modal-title').waitFor({ state: 'visible' });
  await page.fill('#qqbot-account-name', qqAccountName);
  await page.fill('#qqbot-account-app-id', qqAccountAppID);
  await page.fill('#qqbot-account-secret', qqAccountSecret);
  const qqAccountResponse = await submitAndWait(
    'form[data-form="qqbot-account"]',
    'POST',
    '/api/v1/qqbot-accounts',
    201,
  );
  const qqAccount = await qqAccountResponse.json();
  assert.ok(qqAccount.id, 'created QQ bot account must have an id');
  assert.equal(qqAccount.app_id, qqAccountAppID);
  assert.equal(qqAccount.client_secret, '***', 'account response must mask client_secret');
  assert.equal(
    JSON.stringify(qqAccount).includes(qqAccountSecret),
    false,
    'account response must not expose client secret',
  );
  await page.locator('#qqbot-account-modal-title').waitFor({ state: 'detached' });
  const qqAccountRow = () => page.locator('.table-card .data-table tbody tr', { hasText: qqAccountAppID });
  await qqAccountRow().waitFor({ state: 'visible' });
  const qqAccountRowText = await qqAccountRow().textContent();
  assert.ok(qqAccountRowText.includes(qqAccountAppID));
  assert.ok(qqAccountRowText.includes('***'));
  assert.ok(!qqAccountRowText.includes(qqAccountSecret), 'account list must not display secret');

  await page.reload();
  await page.locator('.app-shell').waitFor({ state: 'visible' });
  await page.locator('button.tab[data-tab="qqbot-accounts"]').click();
  await qqAccountRow().waitFor({ state: 'visible' });
  const qqAccountAfterReload = await qqAccountRow().textContent();
  assert.ok(qqAccountAfterReload.includes('***'));
  assert.ok(!qqAccountAfterReload.includes(qqAccountSecret), 'reloaded account list must remain masked');

  await qqAccountRow().locator('button[data-action="edit-qqbot-account"]').click();
  await page.locator('#qqbot-account-modal-title').waitFor({ state: 'visible' });
  assert.equal(await page.locator('#qqbot-account-app-id').isDisabled(), true, 'AppID must be disabled on edit');
  assert.equal(await page.inputValue('#qqbot-account-app-id'), qqAccountAppID);
  assert.equal(await page.inputValue('#qqbot-account-secret'), '', 'edit must not echo client secret');
  assert.match(await page.locator('#qqbot-account-secret').getAttribute('placeholder'), /留空保留原密钥/);
  await page.fill('#qqbot-account-name', qqAccountNameEdited);
  const qqAccountPatchResponse = await submitAndWait(
    'form[data-form="qqbot-account"]',
    'PATCH',
    `/api/v1/qqbot-accounts/${qqAccount.id}`,
    200,
  );
  const qqAccountPatched = await qqAccountPatchResponse.json();
  assert.equal(qqAccountPatched.name, qqAccountNameEdited);
  assert.equal(qqAccountPatched.client_secret, '***');
  await page.locator('#qqbot-account-modal-title').waitFor({ state: 'detached' });
  await qqAccountRow().waitFor({ state: 'visible' });
  const qqAccountDetail = await page.evaluate(async (id) => {
    const response = await fetch(`/api/v1/qqbot-accounts/${id}`);
    return response.ok ? response.json() : null;
  }, qqAccount.id);
  assert.ok(qqAccountDetail, 'account detail request must succeed');
  assert.equal(qqAccountDetail.client_secret, '***');
  assert.equal(JSON.stringify(qqAccountDetail).includes(qqAccountSecret), false);

  await page.locator('button.tab[data-tab="channels"]').click();
  await page.locator('button[data-action="new-channel"]').click();
  await page.locator('#channel-modal-title').waitFor({ state: 'visible' });
  await page.fill('#channel-name', qqChannelName);
  await page.selectOption('#channel-type', 'qq_bot');
  await page.locator('#channel-qqbot-account').waitFor({ state: 'visible' });
  assert.equal(await page.inputValue('#channel-qqbot-target-type'), 'group');
  assert.equal(await page.inputValue('#channel-qqbot-timeout'), '10');
  assert.equal(await page.locator('#channel-qqbot-sandbox').isChecked(), false);
  await page.selectOption('#channel-qqbot-account', qqAccount.id);
  await page.fill('#channel-qqbot-target-id', qqTargetId);
  await page.check('#channel-qqbot-sandbox');
  await page.fill('#channel-qqbot-timeout', '7');
  const qqChannelResponse = await submitAndWait(
    'form[data-form="channel"]',
    'POST',
    '/api/v1/channels',
    201,
  );
  const qqChannel = await qqChannelResponse.json();
  assert.equal(qqChannel.type, 'qq_bot');
  assert.equal(qqChannel.config.account_id, qqAccount.id);
  assert.equal(qqChannel.config.target_type, 'group');
  assert.equal(qqChannel.config.target_id, qqTargetId);
  assert.equal(qqChannel.config.sandbox, true);
  assert.equal(qqChannel.config.timeout_seconds, 7);
  assert.equal('client_secret' in qqChannel.config, false);
  assert.equal(JSON.stringify(qqChannel).includes(qqAccountSecret), false);
  await page.locator('#channel-modal-title').waitFor({ state: 'detached' });
  const qqChannelRow = () => page.locator('.table-card .data-table tbody tr', { hasText: qqChannelName });
  await qqChannelRow().waitFor({ state: 'visible' });
  const qqChannelBadge = qqChannelRow().locator('.badge-type');
  assert.equal((await qqChannelBadge.textContent()).trim(), 'QQ 机器人');
  const qqBadgeColors = await qqChannelBadge.evaluate((el) => {
    const style = getComputedStyle(el);
    return { background: style.backgroundColor, color: style.color };
  });
  assert.equal(qqBadgeColors.background, 'rgb(252, 231, 243)', 'QQ bot badge must have a background color');
  assert.equal(qqBadgeColors.color, 'rgb(190, 24, 93)', 'QQ bot badge must have a text color');
  const qqChannelSummary = await qqChannelRow().locator('.config-summary').textContent();
  assert.ok(qqChannelSummary.includes(qqAccountNameEdited));
  assert.ok(qqChannelSummary.includes(qqTargetId));
  assert.ok(qqChannelSummary.includes('群聊'));
  assert.ok(qqChannelSummary.includes('sandbox'));
  assert.ok(qqChannelSummary.includes('timeout=7s'));
  assert.ok(!qqChannelSummary.includes(qqAccountSecret));

  await qqChannelRow().locator('button[data-action="edit-channel"]').click();
  await page.locator('#channel-modal-title').waitFor({ state: 'visible' });
  assert.equal(await page.inputValue('#channel-qqbot-account'), qqAccount.id);
  assert.equal(await page.inputValue('#channel-qqbot-target-type'), 'group');
  assert.equal(await page.inputValue('#channel-qqbot-target-id'), qqTargetId);
  assert.equal(await page.locator('#channel-qqbot-sandbox').isChecked(), true);
  assert.equal(await page.inputValue('#channel-qqbot-timeout'), '7');
  await page.selectOption('#channel-qqbot-target-type', 'c2c');
  await page.fill('#channel-qqbot-target-id', qqTargetIdEdited);
  await page.uncheck('#channel-qqbot-sandbox');
  await page.fill('#channel-qqbot-timeout', '15');
  const qqChannelPatchResponse = await submitAndWait(
    'form[data-form="channel"]',
    'PATCH',
    `/api/v1/channels/${qqChannel.id}`,
    200,
  );
  const qqChannelPatched = await qqChannelPatchResponse.json();
  assert.equal(qqChannelPatched.config.account_id, qqAccount.id);
  assert.equal(qqChannelPatched.config.target_type, 'c2c');
  assert.equal(qqChannelPatched.config.target_id, qqTargetIdEdited);
  assert.equal(qqChannelPatched.config.sandbox, false);
  assert.equal(qqChannelPatched.config.timeout_seconds, 15);
  await page.locator('#channel-modal-title').waitFor({ state: 'detached' });
  await qqChannelRow().locator('.config-summary', { hasText: qqTargetIdEdited }).waitFor({ state: 'visible' });
  const qqUpdatedSummary = await qqChannelRow().locator('.config-summary').textContent();
  assert.ok(qqUpdatedSummary.includes('单聊'));
  assert.ok(qqUpdatedSummary.includes(qqTargetIdEdited));
  assert.ok(qqUpdatedSummary.includes('timeout=15s'));
  assert.ok(!qqUpdatedSummary.includes('sandbox'));

  // 2.3.1. Recent target helper fills target type/id from bridge candidates.
  await qqChannelRow().locator('button[data-action="edit-channel"]').click();
  await page.locator('#channel-modal-title').waitFor({ state: 'visible' });
  await page.locator('button[data-action="load-qqbot-targets"]').click();
  const groupCandidate = page.locator(`button[data-action="select-qqbot-target"][data-target-id="${mockGroupTarget}"]`);
  await groupCandidate.waitFor({ state: 'visible' });
  assert.ok((await page.locator('#qqbot-target-helper').textContent()).includes(mockC2CTarget));
  await groupCandidate.click();
  assert.equal(await page.inputValue('#channel-qqbot-target-type'), 'group');
  assert.equal(await page.inputValue('#channel-qqbot-target-id'), mockGroupTarget);
  const c2cCandidate = page.locator(`button[data-action="select-qqbot-target"][data-target-id="${mockC2CTarget}"]`);
  await c2cCandidate.click();
  assert.equal(await page.inputValue('#channel-qqbot-target-type'), 'c2c');
  assert.equal(await page.inputValue('#channel-qqbot-target-id'), mockC2CTarget);
  const helperPatchResponse = await submitAndWait(
    'form[data-form="channel"]',
    'PATCH',
    `/api/v1/channels/${qqChannel.id}`,
    200,
  );
  const helperPatched = await helperPatchResponse.json();
  assert.equal(helperPatched.config.target_type, 'c2c');
  assert.equal(helperPatched.config.target_id, mockC2CTarget);
  await page.locator('#channel-modal-title').waitFor({ state: 'detached' });
  await qqChannelRow().locator('.config-summary', { hasText: mockC2CTarget }).waitFor({ state: 'visible' });
  const mockStateAfterTargets = await mockBridgeState();
  assert.ok(
    mockStateAfterTargets.target_requests.some((key) => key.startsWith(`${qqAccount.id}:`)),
    'target helper must query the channel account key',
  );

  await page.locator('button.tab[data-tab="qqbot-accounts"]').click();
  await qqAccountRow().waitFor({ state: 'visible' });
  await clickWithConfirm(
    qqAccountRow().locator('button[data-action="delete-qqbot-account"]'),
    'DELETE',
    `/api/v1/qqbot-accounts/${qqAccount.id}`,
    409,
    /确定删除机器人账号/,
  );
  await page.locator('.toast', { hasText: /qq bot account is in use/i }).waitFor({ state: 'visible' });
  await qqAccountRow().waitFor({ state: 'visible' });

  await page.locator('button.tab[data-tab="channels"]').click();
  await qqChannelRow().waitFor({ state: 'visible' });
  await clickWithConfirm(
    qqChannelRow().locator('button[data-action="delete-channel"]'),
    'DELETE',
    `/api/v1/channels/${qqChannel.id}`,
    204,
    /确定删除渠道/,
  );
  await qqChannelRow().waitFor({ state: 'detached' });
  await page.locator('button.tab[data-tab="qqbot-accounts"]').click();
  await qqAccountRow().waitFor({ state: 'visible' });
  await clickWithConfirm(
    qqAccountRow().locator('button[data-action="delete-qqbot-account"]'),
    'DELETE',
    `/api/v1/qqbot-accounts/${qqAccount.id}`,
    204,
    /确定删除机器人账号/,
  );
  await qqAccountRow().waitFor({ state: 'detached' });

  // 2.3.2. QR binding: create via scan, mismatch on edit, expired prompt, and
  // cancel-on-close cleanup. The mock bridge sessions are consumed in order.
  await page.locator('button[data-action="new-qqbot-account"]').click();
  await page.locator('#qqbot-account-modal-title').waitFor({ state: 'visible' });
  await page.fill('#qqbot-account-name', qqScanAccountName);
  await page.locator('button[data-action="start-qqbot-bind"]').click();
  await page.locator('#qqbot-bind-qr').waitFor({ state: 'visible' });
  assert.match(await page.locator('#qqbot-bind-qr').getAttribute('src'), /^\/api\/v1\/qqbot\/bind-sessions\/mock-bind-1\/qr$/);
  await page.locator('#qqbot-bind-status', { hasText: '扫码绑定成功' }).waitFor({ state: 'visible', timeout: 10000 });
  assert.ok((await page.locator('#qqbot-bind-status').textContent()).includes(qqScanAppID));
  assert.equal((await page.locator('body').textContent()).includes(qqScanSecret), false, 'scan secret must never reach the page');
  const scanAccountResponsePromise = page.waitForResponse(responseMatches('POST', '/api/v1/qqbot-accounts', 201));
  await page.locator('form[data-form="qqbot-account"] button[type="submit"]').click();
  const scanAccountResponse = await scanAccountResponsePromise;
  const scanAccountData = await scanAccountResponse.json();
  assert.equal(scanAccountData.client_secret, '***');
  assert.equal(scanAccountData.app_id, qqScanAppID);
  assert.equal(JSON.stringify(scanAccountData).includes(qqScanSecret), false);
  await page.locator('#qqbot-account-modal-title').waitFor({ state: 'detached' });
  const scanAccountRow = () => page.locator('.table-card .data-table tbody tr', { hasText: qqScanAppID });
  await scanAccountRow().waitFor({ state: 'visible' });
  assert.equal((await page.locator('body').textContent()).includes(qqScanSecret), false);

  await scanAccountRow().locator('button[data-action="edit-qqbot-account"]').click();
  await page.locator('#qqbot-account-modal-title').waitFor({ state: 'visible' });
  await page.locator('button[data-action="start-qqbot-bind"]').click();
  await page.locator('#qqbot-bind-status', { hasText: qqScanMismatchAppID }).waitFor({ state: 'visible', timeout: 10000 });
  assert.equal((await page.locator('body').textContent()).includes(qqScanMismatchSecret), false);
  const mismatchResponsePromise = page.waitForResponse(
    responseMatches('PATCH', `/api/v1/qqbot-accounts/${scanAccountData.id}`, 409),
  );
  await page.locator('form[data-form="qqbot-account"] button[type="submit"]').click();
  const mismatchResponse = await mismatchResponsePromise;
  const mismatchBody = await mismatchResponse.json();
  assert.equal(mismatchBody.error.code, 'qq_bot_account_app_id_mismatch');
  await page.locator('#qqbot-account-error', { hasText: /app_id mismatch/i }).waitFor({ state: 'visible' });
  assert.equal((await page.locator('body').textContent()).includes(qqScanMismatchSecret), false);
  await page.locator('#qqbot-account-modal-title').locator('..').locator('button[data-action="close-modal"]').click();
  await page.locator('#qqbot-account-modal-title').waitFor({ state: 'detached' });

  await page.locator('button[data-action="new-qqbot-account"]').click();
  await page.locator('#qqbot-account-modal-title').waitFor({ state: 'visible' });
  await page.fill('#qqbot-account-name', qqScanExpiredName);
  await page.locator('button[data-action="start-qqbot-bind"]').click();
  await page.locator('#qqbot-bind-qr').waitFor({ state: 'visible' });
  await page.locator('#qqbot-bind-status', { hasText: '已过期' }).waitFor({ state: 'visible', timeout: 10000 });
  await page.locator('#qqbot-account-modal-title').locator('..').locator('button[data-action="close-modal"]').click();
  await page.locator('#qqbot-account-modal-title').waitFor({ state: 'detached' });

  await page.locator('button[data-action="new-qqbot-account"]').click();
  await page.locator('#qqbot-account-modal-title').waitFor({ state: 'visible' });
  await page.fill('#qqbot-account-name', qqScanCancelName);
  await page.locator('button[data-action="start-qqbot-bind"]').click();
  await page.locator('#qqbot-bind-qr').waitFor({ state: 'visible' });
  await page.waitForFunction(() => {
    const image = document.querySelector('#qqbot-bind-qr');
    return image && image.getAttribute('src')?.includes('?v=2');
  }, null, { timeout: 10000 });
  const cancelSrc = await page.locator('#qqbot-bind-qr').getAttribute('src');
  assert.match(cancelSrc, /\?v=2$/, 'QR image must refresh when the connector rotates the task');
  const cancelSessionId = cancelSrc.split('/').slice(-2, -1)[0];
  await page.locator('#qqbot-account-modal-title').locator('..').locator('button[data-action="close-modal"]').click();
  await page.locator('#qqbot-account-modal-title').waitFor({ state: 'detached' });
  await waitForMockBridgeDeleted(cancelSessionId);

  await page.locator('button[data-action="new-qqbot-account"]').click();
  await page.locator('#qqbot-account-modal-title').waitFor({ state: 'visible' });
  await page.fill('#qqbot-account-name', qqSkipAccountName);
  await page.fill('#qqbot-account-app-id', qqSkipAccountAppID);
  await page.fill('#qqbot-account-secret', qqSkipAccountSecret);
  const qqSkipAccountResponse = await submitAndWait(
    'form[data-form="qqbot-account"]',
    'POST',
    '/api/v1/qqbot-accounts',
    201,
  );
  const qqSkipAccount = await qqSkipAccountResponse.json();
  assert.ok(qqSkipAccount.id);
  assert.equal(qqSkipAccount.client_secret, '***');
  await page.locator('#qqbot-account-modal-title').waitFor({ state: 'detached' });

  await page.locator('button.tab[data-tab="channels"]').click();
  await page.locator('button[data-action="new-channel"]').click();
  await page.locator('#channel-modal-title').waitFor({ state: 'visible' });
  await page.fill('#channel-name', qqSkipChannelName);
  await page.selectOption('#channel-type', 'qq_bot');
  await page.locator('#channel-qqbot-account').waitFor({ state: 'visible' });
  await page.selectOption('#channel-qqbot-account', qqSkipAccount.id);
  await page.selectOption('#channel-qqbot-target-type', 'c2c');
  await page.fill('#channel-qqbot-target-id', `user-skip-${suffix}`);
  await page.uncheck('#channel-enabled');
  const qqSkipChannelResponse = await submitAndWait(
    'form[data-form="channel"]',
    'POST',
    '/api/v1/channels',
    201,
  );
  const qqSkipChannel = await qqSkipChannelResponse.json();
  assert.equal(qqSkipChannel.type, 'qq_bot');
  assert.equal(qqSkipChannel.enabled, false);
  await page.locator('#channel-modal-title').waitFor({ state: 'detached' });
  const qqSkipChannelRow = () => page.locator('.table-card .data-table tbody tr', { hasText: qqSkipChannelName });
  await qqSkipChannelRow().waitFor({ state: 'visible' });
  assert.match(await qqSkipChannelRow().textContent(), /已禁用/);

  // 3. Applications: create an app, task routes, route-bound send keys,
  // rotation/rebinding, skipped route sends, and app enable/disable.
  await goNav('applications', 'button[data-action="new-application"]');
  await page.locator('button[data-action="new-application"]').click();
  await page.locator('#application-modal-title').waitFor({ state: 'visible' });
  await page.fill('#application-name', appName);
  const appResponse = await submitAndWait('form[data-form="application"]', 'POST', '/api/v1/applications', 201);
  const application = await appResponse.json();
  const appId = application.id;
  assert.ok(appId, 'created application must have an id');
  await page.locator('#application-modal-title').waitFor({ state: 'detached' });

  const appRow = () => page.locator('.table-card .table-wrap > table.data-table > tbody > tr')
    .filter({ hasText: appName })
    .first();
  await appRow().waitFor({ state: 'visible' });
  assert.match(await appRow().textContent(), /已启用/);
  await appRow().locator('button[data-action="toggle-application-keys"]').click();
  await page.locator('.app-routes-panel').waitFor({ state: 'visible' });
  await page.locator('.app-keys-panel').waitFor({ state: 'visible' });
  assert.match(await page.locator('.app-routes-panel').textContent(), /该应用下还没有任务路由/);
  assert.match(await page.locator('.app-keys-panel').textContent(), /该应用下还没有发送密钥/);

  // 3.1. Create route: duplicate-channel validation, add/remove binding, save.
  const routeRow = (name) => page.locator('.app-routes-panel tbody tr', { hasText: name });
  await page.locator('.app-routes-panel button[data-action="new-application-route"]').click();
  await page.locator('#route-modal-title').waitFor({ state: 'visible' });
  await page.fill('#route-name', routeName);
  await page.selectOption('#route-channel-0', channelId);
  await page.selectOption('#route-min-severity-0', 'warning');
  await page.locator('button[data-action="add-route-binding"]').click();
  await page.locator('#route-bindings [data-route-binding]').nth(1).waitFor({ state: 'visible' });
  await page.locator('#route-bindings [data-route-binding]').nth(1)
    .locator('.route-binding-channel').selectOption(channelId);
  await page.locator('form[data-form="route"] button[type="submit"]').click();
  await page.locator('#route-error', { hasText: '不能重复绑定同一个渠道' }).waitFor({ state: 'visible' });
  await page.locator('#route-bindings [data-route-binding]').nth(1)
    .locator('button[data-action="remove-route-binding"]').click();
  assert.equal(await page.locator('#route-bindings [data-route-binding]').count(), 1);
  assert.equal(await page.inputValue('#route-channel-0'), channelId, 'remaining binding must be preserved');
  assert.equal(await page.inputValue('#route-min-severity-0'), 'warning', 'severity must be preserved');
  const routeResponse = await submitAndWait('form[data-form="route"]', 'POST', '/api/v1/routes', 201);
  const route1 = await routeResponse.json();
  assert.ok(route1.id, 'created route must have an id');
  assert.equal(route1.application_id, appId);
  assert.equal(route1.name, routeName);
  assert.equal(route1.enabled, true);
  assert.equal(route1.channels.length, 1);
  assert.equal(route1.channels[0].channel_id, channelId);
  assert.equal(route1.channels[0].min_severity, 'warning');
  await page.locator('#route-modal-title').waitFor({ state: 'detached' });
  await routeRow(routeName).waitFor({ state: 'visible' });
  const route1RowText = await routeRow(routeName).textContent();
  assert.match(route1RowText, /已启用/);
  assert.match(route1RowText, new RegExp(channelName));
  assert.match(route1RowText, />=\s*警告/);

  // 3.2. Edit route (rename), then create a second route from the app row action.
  await routeRow(routeName).locator('button[data-action="edit-route"]').click();
  await page.locator('#route-modal-title').waitFor({ state: 'visible' });
  assert.equal((await page.locator('#route-modal-title').textContent()).trim(), '编辑任务路由');
  assert.equal(await page.inputValue('#route-channel-0'), channelId);
  assert.equal(await page.inputValue('#route-min-severity-0'), 'warning');
  assert.equal(await page.inputValue('#route-delivery-mode'), 'broadcast');
  await page.fill('#route-name', routeNameEdited);
  const routeEditResponse = await submitAndWait(
    'form[data-form="route"]',
    'PATCH',
    `/api/v1/routes/${route1.id}`,
    200,
  );
  const route1Edited = await routeEditResponse.json();
  assert.equal(route1Edited.name, routeNameEdited);
  assert.equal(route1Edited.channels[0].min_severity, 'warning');
  await page.locator('#route-modal-title').waitFor({ state: 'detached' });
  await routeRow(routeNameEdited).waitFor({ state: 'visible' });

  await appRow().locator('button[data-action="new-application-route"]').click();
  await page.locator('#route-modal-title').waitFor({ state: 'visible' });
  await page.fill('#route-name', route2Name);
  await page.selectOption('#route-channel-0', channelId);
  await page.selectOption('#route-min-severity-0', 'info');
  const route2Response = await submitAndWait('form[data-form="route"]', 'POST', '/api/v1/routes', 201);
  const route2 = await route2Response.json();
  assert.equal(route2.name, route2Name);
  assert.equal(route2.channels[0].min_severity, 'info');
  await page.locator('#route-modal-title').waitFor({ state: 'detached' });
  await routeRow(route2Name).waitFor({ state: 'visible' });

  // 3.2.1. Failover route: ordered channels can be reordered before save.
  const failoverRouteName = `备援路由-${suffix}`;
  await appRow().locator('button[data-action="new-application-route"]').click();
  await page.locator('#route-modal-title').waitFor({ state: 'visible' });
  await page.fill('#route-name', failoverRouteName);
  await page.selectOption('#route-delivery-mode', 'failover');
  await page.selectOption('#route-channel-0', imPushChannel.id);
  await page.selectOption('#route-min-severity-0', 'warning');
  await page.locator('button[data-action="add-route-binding"]').click();
  await page.locator('#route-bindings [data-route-binding]').nth(1).waitFor({ state: 'visible' });
  await page.locator('#route-bindings [data-route-binding]').nth(1)
    .locator('.route-binding-channel').selectOption(channelId);
  await page.selectOption('#route-min-severity-1', 'info');
  await page.locator('#route-bindings [data-route-binding]').nth(1)
    .locator('button[data-action="move-route-binding-up"]').click();
  assert.equal(await page.inputValue('#route-channel-0'), channelId, 'failover reorder must move selected channel up');
  assert.equal(await page.inputValue('#route-min-severity-0'), 'info', 'failover reorder must preserve min severity');
  assert.equal(await page.inputValue('#route-channel-1'), imPushChannel.id);
  assert.equal(await page.inputValue('#route-min-severity-1'), 'warning');
  const failoverResponse = await submitAndWait('form[data-form="route"]', 'POST', '/api/v1/routes', 201);
  const failoverRoute = await failoverResponse.json();
  assert.equal(failoverRoute.delivery_mode, 'failover');
  assert.equal(failoverRoute.channels[0].channel_id, channelId);
  assert.equal(failoverRoute.channels[1].channel_id, imPushChannel.id);
  await page.locator('#route-modal-title').waitFor({ state: 'detached' });
  await routeRow(failoverRouteName).waitFor({ state: 'visible' });
  const failoverRowText = await routeRow(failoverRouteName).textContent();
  assert.match(failoverRowText, /顺序：/);
  assert.ok(failoverRowText.indexOf(channelName) < failoverRowText.indexOf(imPushChannelName), 'failover summary must show ordered channels');

  await appRow().locator('button[data-action="new-application-route"]').click();
  await page.locator('#route-modal-title').waitFor({ state: 'visible' });
  await page.fill('#route-name', qqRouteName);
  await page.selectOption('#route-channel-0', qqSkipChannel.id);
  await page.selectOption('#route-min-severity-0', 'info');
  const qqRouteResponse = await submitAndWait('form[data-form="route"]', 'POST', '/api/v1/routes', 201);
  const qqRoute = await qqRouteResponse.json();
  assert.equal(qqRoute.name, qqRouteName);
  assert.equal(qqRoute.channels[0].channel_id, qqSkipChannel.id);
  assert.equal(qqRoute.channels[0].channel_enabled, false);
  await page.locator('#route-modal-title').waitFor({ state: 'detached' });
  await routeRow(qqRouteName).waitFor({ state: 'visible' });

  await appRow().locator('button[data-action="new-application-key"]').click();
  await page.locator('#send-key-modal-title').waitFor({ state: 'visible' });
  await page.selectOption('#send-key-route', qqRoute.id);
  await page.fill('#send-key-name', 'qq-skipped');
  const qqSendKeyResponse = await submitAndWait(
    'form[data-form="send-key"]',
    'POST',
    '/api/v1/send-keys',
    201,
  );
  const qqSendKey = await qqSendKeyResponse.json();
  assert.ok(qqSendKey.api_key);
  await page.locator('#new-send-key-title').waitFor({ state: 'visible' });
  await page.getByRole('button', { name: '我已保存，关闭' }).click();
  await page.locator('#new-send-key-title').waitFor({ state: 'detached' });

  const qqSkippedResponse = await apiClient.post('/api/v1/notifications', {
    headers: { 'X-API-Key': qqSendKey.api_key, 'Content-Type': 'application/json' },
    data: {
      title: qqSkippedTitle,
      content: qqSkippedContent,
      severity: 'info',
    },
  });
  assert.equal(qqSkippedResponse.status(), 201, `QQ skipped route send failed: ${await qqSkippedResponse.text()}`);
  const qqSkippedNotification = await qqSkippedResponse.json();
  assert.equal(qqSkippedNotification.status, 'skipped');
  assert.equal(qqSkippedNotification.deliveries.length, 1);
  assert.equal(qqSkippedNotification.deliveries[0].channel_type, 'qq_bot');
  assert.equal(qqSkippedNotification.deliveries[0].status, 'skipped');
  assert.equal(qqSkippedNotification.deliveries[0].skip_reason, 'channel_disabled');
  assert.ok(!qqSkippedNotification.deliveries[0].attempts || qqSkippedNotification.deliveries[0].attempts.length === 0);

  // 3.3. Create a route-bound send key, send a skipped route notification,
  // rotate and delete the old key, then rebind the rotated key to route 2.
  await appRow().locator('button[data-action="new-application-key"]').click();
  await page.locator('#send-key-modal-title').waitFor({ state: 'visible' });
  assert.equal((await page.locator('#send-key-modal-title').textContent()).trim(), '新建发送密钥');
  assert.equal(await page.locator('input[name="send-key-channel"]').count(), 0, 'send key UI must not show channel allowlist');
  assert.equal(await page.locator('#send-key-route').inputValue(), '', 'route must be explicitly selected');
  await page.selectOption('#send-key-route', route1.id);
  await page.fill('#send-key-name', 'primary');
  assert.equal(await page.locator('form[data-form="send-key"] input[type="datetime-local"]').count(), 0, 'send key creation must not use a date picker');
  assert.equal(await page.inputValue('#send-key-expires-days'), '', 'send key validity must default to never expire');
  await page.fill('#send-key-expires-days', '30');
  const sendKeyCreatedAt = Date.now();
  const keyResponse = await submitAndWait('form[data-form="send-key"]', 'POST', '/api/v1/send-keys', 201);
  const createdKey = await keyResponse.json();
  assert.match(createdKey.api_key, /^nh_send_/, 'new send key must be returned once in full');
  assert.equal(createdKey.route_id, route1.id);
  assert.equal(createdKey.route_name, routeNameEdited);
  assert.ok(createdKey.expires_at, 'send key created with days must have expires_at');
  assert.ok(Math.abs(Date.parse(createdKey.expires_at) - (sendKeyCreatedAt + 30 * 24 * 60 * 60 * 1000)) < 5 * 60 * 1000, 'send key expiry must be about 30 days from creation');
  assert.equal('allowed_channels' in createdKey, false, 'send key response must not include allowed_channels');
  await page.locator('#new-send-key-title').waitFor({ state: 'visible' });
  assert.equal((await page.locator('.key-secret').textContent()).trim(), createdKey.api_key);
  assert.match(await page.locator('.modal-card').textContent(), new RegExp(routeNameEdited));
  assert.ok(!(await page.locator('.modal-card').textContent()).includes('允许的渠道'));
  await page.getByRole('button', { name: '我已保存，关闭' }).click();
  await page.locator('#new-send-key-title').waitFor({ state: 'detached' });
  const keyRow = (name) => page.locator('.app-keys-panel tbody tr', { hasText: name });
  await keyRow('primary').waitFor({ state: 'visible' });
  assert.match(await keyRow('primary').textContent(), new RegExp(routeNameEdited));

  const skippedResponse = await apiClient.post('/api/v1/notifications', {
    headers: { 'X-API-Key': createdKey.api_key, 'Content-Type': 'application/json' },
    data: { title: skippedTitle, content: skippedContent, severity: 'info' },
  });
  assert.equal(skippedResponse.status(), 201, `route send failed: ${await skippedResponse.text()}`);
  const skippedNotification = await skippedResponse.json();
  assert.equal(skippedNotification.status, 'skipped');
  assert.equal(skippedNotification.route_id, route1.id);
  assert.equal(skippedNotification.route_name, routeNameEdited);
  assert.equal(skippedNotification.deliveries.length, 1);
  assert.equal(skippedNotification.deliveries[0].status, 'skipped');
  assert.equal(skippedNotification.deliveries[0].skip_reason, 'severity_below_minimum');
  assert.ok(!skippedNotification.deliveries[0].error, 'skipped delivery error must be empty');
  assert.ok(!skippedNotification.deliveries[0].attempts || skippedNotification.deliveries[0].attempts.length === 0);
  assert.ok(skippedNotification.deliveries[0].finished_at, 'skipped delivery must have finished_at');
  assert.equal('channel_config' in skippedNotification.deliveries[0], false);

  await keyRow('primary').locator('button[data-action="rotate-send-key"]').click();
  await page.locator('#send-key-modal-title').waitFor({ state: 'visible' });
  assert.equal((await page.locator('#send-key-modal-title').textContent()).trim(), '轮换发送密钥');
  assert.equal(await page.inputValue('#send-key-name'), '', 'rotation must leave name empty');
  assert.equal(await page.inputValue('#send-key-route'), route1.id, 'rotation must preselect the original route');
  assert.equal(await page.locator('input[name="send-key-channel"]').count(), 0);
  assert.equal(await page.inputValue('#send-key-expires-days'), '', 'rotation must default to never expire');
  await page.fill('#send-key-name', 'rotated');
  const rotatedResponse = await submitAndWait('form[data-form="send-key"]', 'POST', '/api/v1/send-keys', 201);
  const rotatedKey = await rotatedResponse.json();
  assert.match(rotatedKey.api_key, /^nh_send_/);
  assert.equal(rotatedKey.route_id, route1.id);
  assert.equal(rotatedKey.route_name, routeNameEdited);
  assert.equal(rotatedKey.expires_at, null, 'empty validity must create a never-expiring send key');
  await page.locator('#new-send-key-title').waitFor({ state: 'visible' });
  assert.match(await page.locator('.modal-card').textContent(), /旧密钥「primary」仍然有效/);
  assert.match(await page.locator('.modal-card').textContent(), new RegExp(routeNameEdited));
  const deleteOldButton = page.locator('button[data-action="delete-rotated-source-key"]');
  await deleteOldButton.waitFor({ state: 'visible' });
  await clickWithConfirm(
    deleteOldButton,
    'DELETE',
    `/api/v1/send-keys/${createdKey.id}`,
    204,
    /删除旧密钥「primary」/,
  );
  await page.locator('#new-send-key-title').waitFor({ state: 'visible' });
  await page.locator('.modal-card', { hasText: '旧密钥「primary」已删除' }).waitFor({ state: 'visible' });
  assert.equal(await page.locator('button[data-action="delete-rotated-source-key"]').count(), 0);
  await page.getByRole('button', { name: '我已保存，关闭' }).click();
  await page.locator('#new-send-key-title').waitFor({ state: 'detached' });
  await keyRow('rotated').waitFor({ state: 'visible' });
  assert.equal(await keyRow('primary').count(), 0, 'old send key must be removed after rotation');
  assert.match(await keyRow('rotated').textContent(), new RegExp(routeNameEdited));

  await keyRow('rotated').locator('button[data-action="edit-send-key-route"]').click();
  await page.locator('#send-key-route-modal-title').waitFor({ state: 'visible' });
  assert.equal((await page.locator('#send-key-route-modal-title').textContent()).trim(), '调整发送密钥路由');
  assert.equal(await page.inputValue('#send-key-route-id'), route1.id);
  await page.selectOption('#send-key-route-id', route2.id);
  const rebindResponse = await submitAndWait(
    'form[data-form="send-key-route"]',
    'PATCH',
    `/api/v1/send-keys/${rotatedKey.id}`,
    200,
  );
  const reboundKey = await rebindResponse.json();
  assert.equal(reboundKey.route_id, route2.id);
  assert.equal(reboundKey.route_name, route2Name);
  await page.locator('#send-key-route-modal-title').waitFor({ state: 'detached' });
  await page.waitForFunction(({ route }) => {
    const rows = [...document.querySelectorAll('.app-keys-panel tbody tr')];
    const row = rows.find((item) => item.textContent.includes('rotated'));
    return !!row && row.textContent.includes(route);
  }, { route: route2Name });
  const rotatedRowText = await keyRow('rotated').textContent();
  assert.ok(rotatedRowText.includes(route2Name));
  assert.ok(!rotatedRowText.includes(routeNameEdited), 'rebound key must no longer show old route');

  const routeFailedResponse = await apiClient.post('/api/v1/notifications', {
    headers: { 'X-API-Key': rotatedKey.api_key, 'Content-Type': 'application/json' },
    data: {
      title: routeFailedTitle,
      content: `路由投递失败测试 ${routeFailedKeyword}`,
      severity: 'info',
    },
  });
  assert.equal(routeFailedResponse.status(), 201, `rebound route send failed: ${await routeFailedResponse.text()}`);
  const routeFailedNotification = await routeFailedResponse.json();
  assert.equal(routeFailedNotification.route_id, route2.id);
  assert.equal(routeFailedNotification.route_name, route2Name);
  assert.equal(routeFailedNotification.status, 'failed');
  assert.equal(routeFailedNotification.deliveries[0].status, 'failed');
  assert.equal(routeFailedNotification.deliveries[0].attempts.length, 1);

  await clickWithConfirm(
    appRow().locator('button[data-action="toggle-application"]'),
    'PATCH',
    `/api/v1/applications/${appId}`,
    200,
    /确定禁用应用/,
  );
  await appRow().locator('.badge', { hasText: '已禁用' }).waitFor({ state: 'visible' });
  assert.equal(await appRow().locator('button[data-action="new-application-key"]').isDisabled(), true);
  assert.equal(
    await keyRow('rotated').locator('button[data-action="rotate-send-key"]').isDisabled(),
    true,
    'disabled application must disable rotation',
  );
  assert.equal(
    await keyRow('rotated').locator('button[data-action="delete-send-key"]').isDisabled(),
    false,
    'disabled application must still allow deleting keys',
  );
  await clickWithConfirm(
    appRow().locator('button[data-action="toggle-application"]'),
    'PATCH',
    `/api/v1/applications/${appId}`,
    200,
    /确定启用应用/,
  );
  await appRow().locator('.badge', { hasText: '已启用' }).waitFor({ state: 'visible' });
  assert.equal(await appRow().locator('button[data-action="new-application-key"]').isDisabled(), false);
  assert.equal(
    await keyRow('rotated').locator('button[data-action="rotate-send-key"]').isDisabled(),
    false,
  );

  // 4. Admin manual send through the UI keeps explicit channel selection,
  // required severity (default info) and the debug log channel fails.
  await goNav('send', '#send-title');
  assert.equal(await page.inputValue('#send-severity'), 'info', 'manual send severity must default to info');
  await page.fill('#send-title', notificationTitle);
  await page.selectOption('#send-severity', 'warning');
  await page.fill('#send-idempotency', `browser-idempotency-${suffix}`);
  await page.fill('#send-content', notificationContent);
  await page.fill('#send-metadata', '{"source":"browser-e2e"}');
  const channelCheckbox = page.locator(`input[name="send-channel"][value="${channelName}"]`);
  await channelCheckbox.waitFor({ state: 'visible' });
  await channelCheckbox.check();
  const sendResponse = await submitAndWait('form[data-form="send"]', 'POST', '/api/v1/notifications', 201);
  const sentNotification = await sendResponse.json();
  const notificationId = sentNotification.id;
  assert.equal(sentNotification.status, 'failed', 'debug log channel should fail at info log level');
  await page.locator('.result-card').waitFor({ state: 'visible' });
  assert.equal((await page.locator('.result-card .badge-status').first().textContent()).trim(), '失败');

  // 5. Notifications: route/skipped filters and detail, then manual filters,
  // exports, attempts, retry and deletion.
  await goNav('notifications', '#filter-q');
  await page.locator(`#filter-channel option[value="${channelId}"]`).waitFor({ state: 'attached' });
  await page.locator(`#filter-route option[value="${route1.id}"]`).waitFor({ state: 'attached' });
  await page.locator(`#filter-route option[value="${route2.id}"]`).waitFor({ state: 'attached' });
  assert.ok(await page.locator('#filter-status option[value="skipped"]').count() === 1);
  assert.ok(await page.locator('#filter-delivery-status option[value="skipped"]').count() === 1);
  const routeFilterText = await page.locator(`#filter-route option[value="${route1.id}"]`).textContent();
  assert.ok(routeFilterText.includes(appName) && routeFilterText.includes(routeNameEdited));

  await page.fill('#filter-q', qqSkippedKeyword);
  await page.locator('form[data-form="notifications-filter"] button[type="submit"]').click();
  const qqSkippedRow = () => page.locator('.table-card tbody tr', { hasText: qqSkippedTitle });
  await qqSkippedRow().waitFor({ state: 'visible' });
  await qqSkippedRow().locator('button[data-action="open-notification"]').click();
  await page.locator('.modal-card h3', { hasText: qqSkippedTitle }).waitFor({ state: 'visible' });
  const qqSkippedDetailText = await page.locator('.modal-card').textContent();
  assert.ok(qqSkippedDetailText.includes('QQ 机器人'));
  assert.match(qqSkippedDetailText, /已跳过/);
  assert.match(qqSkippedDetailText, /跳过原因：渠道已禁用/);
  await page.locator('.modal-header button[data-action="close-modal"]').click();
  await page.locator('#detail-modal-title').waitFor({ state: 'detached' });
  await page.locator('button[data-action="reset-filters"]').click();
  await waitForNotificationsLoaded();
  await page.waitForFunction(() => document.getElementById('filter-q')?.value === '');

  await page.fill('#filter-q', skippedKeyword);
  await page.selectOption('#filter-status', 'skipped');
  await page.selectOption('#filter-route', route1.id);
  await page.selectOption('#filter-delivery-status', 'skipped');
  const skippedFilterResponse = page.waitForResponse((response) => {
    if (response.request().method() !== 'GET') return false;
    const url = new URL(response.url());
    return url.pathname === '/api/v1/notifications' &&
      url.searchParams.get('q') === skippedKeyword &&
      url.searchParams.get('status') === 'skipped' &&
      url.searchParams.get('route_id') === route1.id &&
      url.searchParams.get('delivery_status') === 'skipped';
  });
  await page.locator('form[data-form="notifications-filter"] button[type="submit"]').click();
  assert.equal((await skippedFilterResponse).status(), 200);
  const skippedRow = () => page.locator('.table-card tbody tr', { hasText: skippedTitle });
  await skippedRow().waitFor({ state: 'visible' });
  const skippedRowText = await skippedRow().textContent();
  assert.match(skippedRowText, /已跳过/);
  assert.ok(skippedRowText.includes(routeNameEdited));
  await skippedRow().locator('button[data-action="open-notification"]').click();
  await page.locator('.modal-card h3', { hasText: skippedTitle }).waitFor({ state: 'visible' });
  const skippedDetailText = await page.locator('.modal-card').textContent();
  assert.ok(skippedDetailText.includes(appName));
  assert.ok(skippedDetailText.includes(routeNameEdited));
  assert.match(skippedDetailText, /已跳过/);
  assert.match(skippedDetailText, /跳过原因：级别低于路由最低要求/);
  assert.ok(!skippedDetailText.includes('尝试记录'), 'skipped delivery must not have attempts');
  assert.equal(await page.locator('button[data-action="retry-notification"]').count(), 0);
  await page.locator('.modal-header button[data-action="close-modal"]').click();
  await page.locator('#detail-modal-title').waitFor({ state: 'detached' });

  await page.locator('button[data-action="reset-filters"]').click();
  await waitForNotificationsLoaded();
  await page.waitForFunction(() => document.getElementById('filter-q')?.value === '');
  assert.equal(await page.inputValue('#filter-route'), '');
  await page.fill('#filter-q', routeFailedKeyword);
  await page.selectOption('#filter-route', route2.id);
  await page.selectOption('#filter-delivery-status', 'failed');
  const routeFailedFilterResponse = page.waitForResponse((response) => {
    if (response.request().method() !== 'GET') return false;
    const url = new URL(response.url());
    return url.pathname === '/api/v1/notifications' &&
      url.searchParams.get('q') === routeFailedKeyword &&
      url.searchParams.get('route_id') === route2.id &&
      url.searchParams.get('delivery_status') === 'failed';
  });
  await page.locator('form[data-form="notifications-filter"] button[type="submit"]').click();
  assert.equal((await routeFailedFilterResponse).status(), 200);
  const routeFailedRow = page.locator('.table-card tbody tr', { hasText: routeFailedTitle });
  await routeFailedRow.waitFor({ state: 'visible' });
  assert.ok((await routeFailedRow.textContent()).includes(route2Name));

  await page.locator('button[data-action="reset-filters"]').click();
  await waitForNotificationsLoaded();
  await page.waitForFunction(() => document.getElementById('filter-q')?.value === '');
  const now = new Date();
  const validFrom = localDateTimeInput(new Date(now.getTime() - 60 * 60 * 1000));
  const validTo = localDateTimeInput(new Date(now.getTime() + 60 * 60 * 1000));
  await page.fill('#filter-from', localDateTimeInput(new Date(now.getTime() + 2 * 60 * 60 * 1000)));
  await page.fill('#filter-to', localDateTimeInput(new Date(now.getTime() - 2 * 60 * 60 * 1000)));
  await page.locator('form[data-form="notifications-filter"] button[type="submit"]').click();
  await page.locator('.toast', { hasText: '开始时间不能晚于结束时间' }).waitFor({ state: 'visible' });

  await page.fill('#filter-from', validFrom);
  await page.fill('#filter-to', validTo);
  await page.fill('#filter-q', notificationKeyword);
  await page.selectOption('#filter-channel', channelId);
  await page.selectOption('#filter-delivery-status', 'failed');
  const filterResponsePromise = page.waitForResponse((response) => {
    if (response.request().method() !== 'GET') return false;
    const url = new URL(response.url());
    return url.pathname === '/api/v1/notifications' &&
      url.searchParams.get('q') === notificationKeyword &&
      url.searchParams.get('channel') === channelId &&
      url.searchParams.get('delivery_status') === 'failed' &&
      url.searchParams.get('from') !== null &&
      url.searchParams.get('to') !== null;
  });
  await page.locator('form[data-form="notifications-filter"] button[type="submit"]').click();
  assert.equal((await filterResponsePromise).status(), 200, 'filter request should succeed');

  const notificationRow = () => page.locator('.table-card tbody tr', { hasText: notificationTitle });
  await notificationRow().waitFor({ state: 'visible' });

  const csvHref = await page.locator('.toolbar-actions a', { hasText: '导出 CSV' }).getAttribute('href');
  const jsonHref = await page.locator('.toolbar-actions a', { hasText: '导出 JSON' }).getAttribute('href');
  for (const href of [csvHref, jsonHref]) {
    assert.ok(href, 'export link must have href');
    const exportUrl = new URL(href, base);
    assert.equal(exportUrl.searchParams.get('q'), notificationKeyword);
    assert.equal(exportUrl.searchParams.get('channel'), channelId);
    assert.equal(exportUrl.searchParams.get('delivery_status'), 'failed');
    assert.ok(exportUrl.searchParams.get('from'), 'export link must include from');
    assert.ok(exportUrl.searchParams.get('to'), 'export link must include to');
    assert.equal(exportUrl.searchParams.has('limit'), false, 'export link must not include limit');
    assert.equal(exportUrl.searchParams.has('offset'), false, 'export link must not include offset');
  }

  const csvDownload = await downloadText(page.locator('.toolbar-actions a', { hasText: '导出 CSV' }));
  assert.match(csvDownload.suggestedFilename, /^notifications-\d{8}-\d{6}\.csv$/);
  assert.equal(
    csvDownload.text.split(/\r?\n/)[0],
    'id,application_id,application_name,route_id,route_name,title,content,severity,status,created_at,finished_at,delivery_count,success_count,failed_count,pending_count,skipped_count,channels',
  );
  assert.ok(csvDownload.text.includes(notificationTitle), 'CSV export must include notification title');
  assert.ok(!csvDownload.text.includes('channel_config'), 'CSV export must not include channel_config');

  const jsonDownload = await downloadText(page.locator('.toolbar-actions a', { hasText: '导出 JSON' }));
  assert.match(jsonDownload.suggestedFilename, /^notifications-\d{8}-\d{6}\.json$/);
  const exported = JSON.parse(jsonDownload.text);
  assert.ok(Array.isArray(exported.items), 'JSON export must return items array');
  const exportedItem = exported.items.find((item) => item.id === notificationId);
  assert.ok(exportedItem, 'JSON export must include the filtered notification');
  assert.equal(exportedItem.deliveries.length, 1);
  assert.ok(exportedItem.deliveries[0].attempts.length >= 1, 'JSON export must include attempts');
  assert.equal('channel_config' in exportedItem.deliveries[0], false, 'JSON export must not include channel_config');

  await notificationRow().locator('button[data-action="open-notification"]').click();
  await page.locator('#detail-modal-title').waitFor({ state: 'visible' });
  await page.locator('.modal-card h3', { hasText: notificationTitle }).waitFor({ state: 'visible' });
  assert.match(await page.locator('.modal-card').textContent(), /尝试记录（1）/);
  assert.match(await page.locator('.modal-card').textContent(), /第 1 次/);
  assert.equal(
    (await page.locator('button[data-action="retry-notification"]').textContent()).trim(),
    '重试失败渠道（1）',
  );
  await page.locator('#detail-modal-title').waitFor({ state: 'visible' });
  await page.locator('.modal-header button[data-action="close-modal"]').click();
  await page.locator('#detail-modal-title').waitFor({ state: 'detached' });

  await goNav('channels', 'button[data-action="new-channel"]');
  await channelRow().locator('button[data-action="edit-channel"]').click();
  await page.locator('#channel-modal-title').waitFor({ state: 'visible' });
  assert.equal((await page.locator('#channel-modal-title').textContent()).trim(), '编辑渠道');
  await page.selectOption('#channel-log-level', 'info');
  await submitAndWait('form[data-form="channel"]', 'PATCH', `/api/v1/channels/${channelId}`, 200);
  await page.locator('#channel-modal-title').waitFor({ state: 'detached' });
  await page.locator('.table-card .data-table tbody tr', { hasText: channelName })
    .locator('.config-summary', { hasText: 'level=info' })
    .waitFor({ state: 'visible' });

  await goNav('notifications', '#filter-q');
  await notificationRow().waitFor({ state: 'visible' });
  await notificationRow().locator('button[data-action="open-notification"]').click();
  await page.locator('.modal-card h3', { hasText: notificationTitle }).waitFor({ state: 'visible' });
  const retryButton = page.locator('button[data-action="retry-notification"]');
  await retryButton.waitFor({ state: 'visible' });
  const retryResponse = await clickAndWait(
    retryButton,
    'POST',
    `/api/v1/notifications/${notificationId}/retry`,
    200,
  );
  const retried = await retryResponse.json();
  assert.equal(retried.status, 'success');
  assert.equal(retried.deliveries[0].status, 'success');
  assert.equal(retried.deliveries[0].attempts.length, 2);
  await page.locator('.modal-card .attempt-details summary', { hasText: '尝试记录（2）' })
    .waitFor({ state: 'visible' });
  assert.equal(await page.locator('button[data-action="retry-notification"]').count(), 0);
  assert.equal((await page.locator('.modal-card .badge-status').first().textContent()).trim(), '成功');

  await clickWithConfirm(
    page.locator('button[data-action="delete-notification"]'),
    'DELETE',
    `/api/v1/notifications/${notificationId}`,
    204,
    /确定删除这条通知记录吗/,
  );
  await page.locator('#detail-modal-title').waitFor({ state: 'detached' });
  await notificationRow().waitFor({ state: 'detached' });

  await page.locator('button[data-action="reset-filters"]').click();
  await waitForNotificationsLoaded();
  await page.waitForFunction(() => document.getElementById('filter-q')?.value === '');
  assert.equal(await page.inputValue('#filter-channel'), '');
  assert.equal(await page.inputValue('#filter-delivery-status'), '');
  assert.equal(await page.inputValue('#filter-route'), '');
  assert.equal(await page.inputValue('#filter-from'), '');
  assert.equal(await page.inputValue('#filter-to'), '');

  // 5.1. Admin key creation uses days or never-expire instead of a date picker.
  await goNav('admin-keys', 'button[data-action="new-admin-key"]');
  await page.locator('button[data-action="new-admin-key"]').click();
  await page.locator('#admin-key-modal-title').waitFor({ state: 'visible' });
  assert.equal(await page.locator('form[data-form="admin-key"] input[type="datetime-local"]').count(), 0, 'admin key creation must not use a date picker');
  assert.equal(await page.inputValue('#admin-key-expires-days'), '', 'admin key validity must default to never expire');
  await page.fill('#admin-key-name', `admin-${suffix}`);
  await page.fill('#admin-key-expires-days', '7');
  const adminKeyCreatedAt = Date.now();
  const adminKeyResponse = await submitAndWait('form[data-form="admin-key"]', 'POST', '/api/v1/admin-keys', 201);
  const createdAdminKey = await adminKeyResponse.json();
  assert.ok(createdAdminKey.api_key, 'new admin key must be returned once in full');
  assert.ok(createdAdminKey.expires_at, 'admin key created with days must have expires_at');
  assert.ok(Math.abs(Date.parse(createdAdminKey.expires_at) - (adminKeyCreatedAt + 7 * 24 * 60 * 60 * 1000)) < 5 * 60 * 1000, 'admin key expiry must be about 7 days from creation');
  await page.locator('#new-admin-key-title').waitFor({ state: 'visible' });
  await page.getByRole('button', { name: '我已保存，关闭' }).click();
  await page.locator('#new-admin-key-title').waitFor({ state: 'detached' });

  // 6. Logout, reject the old password and allow login with the new password.
  await page.locator('button[data-action="logout"]').click();
  await page.locator('#login-username').waitFor({ state: 'visible' });
  assert.equal(
    (await context.cookies(base)).some((cookie) => cookie.name === 'notify_hub_session'),
    false,
    'logout must clear the session cookie',
  );
  await page.fill('#login-username', initialUsername);
  await page.fill('#login-password', initialPassword);
  await submitAndWait('form[data-form="login"]', 'POST', '/api/v1/session', 401);
  await page.locator('#login-error').waitFor({ state: 'visible' });
  assert.ok((await page.locator('#login-error').textContent()).trim().length > 0);
  await page.fill('#login-username', initialUsername);
  await page.fill('#login-password', newPassword);
  const reloginResponse = await submitAndWait('form[data-form="login"]', 'POST', '/api/v1/session', 200);
  const reloginData = await reloginResponse.json();
  assert.equal(reloginData.must_change_password, false);
  await page.locator('.app-shell').waitFor({ state: 'visible' });
  assert.equal(
    await page.evaluate(() => localStorage.length + sessionStorage.length),
    0,
    'browser storage must remain empty after login',
  );
  assert.equal(
    await page.evaluate(({ first, second }) => {
      const text = document.body.innerText;
      return text.includes(first) || text.includes(second);
    }, { first: initialPassword, second: newPassword }),
    false,
    'passwords must not be rendered into the page',
  );

  await mkdir(screenshotDir, { recursive: true, mode: 0o700 });
  await page.screenshot({ path: join(screenshotDir, 'ui-final.png'), fullPage: true });
  assert.deepEqual(pageErrors, [], `browser errors: ${pageErrors.join('\n')}`);
  console.log(`Browser E2E passed: channel=${channelId} app=${appId} route1=${route1.id} route2=${route2.id} notification=${notificationId}`);
} catch (err) {
  await mkdir(screenshotDir, { recursive: true, mode: 0o700 }).catch(() => {});
  if (page) {
    await page.screenshot({ path: join(screenshotDir, 'ui-failure.png'), fullPage: true }).catch(() => {});
    await writeFile(join(screenshotDir, 'ui-failure.txt'), `${err.stack || err}\n`).catch(() => {});
  }
  throw err;
} finally {
  if (apiClient) await apiClient.dispose().catch(() => {});
  if (context) await context.close().catch(() => {});
  if (browser) await browser.close().catch(() => {});
}
