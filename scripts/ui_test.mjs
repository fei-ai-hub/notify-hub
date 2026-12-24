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
import { chromium } from 'playwright';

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
const appName = `浏览器应用-${suffix}`;
const notificationTitle = `浏览器通知-${suffix}`;
const notificationKeyword = `browser-e2e-keyword-${suffix}`;
const notificationContent = `浏览器端到端测试内容 ${notificationKeyword}`;
const newPassword = `Browser-E2E-${Date.now()}-${Math.random().toString(36).slice(2, 8)}`;

let browser;
let context;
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

async function downloadText(trigger) {
  const downloadPromise = page.waitForEvent('download');
  await trigger.click();
  const download = await downloadPromise;
  const suggestedFilename = download.suggestedFilename();
  const target = join(downloadDir, `${Date.now()}-${suggestedFilename}`);
  await download.saveAs(target);
  return { suggestedFilename, text: await readFile(target, 'utf8') };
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

  // 3. Applications: create app, create/rotate a send key, delete the old key
  // from the creation modal, disable/re-enable the app.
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
  await page.locator('.app-keys-panel').waitFor({ state: 'visible' });
  assert.match(await page.locator('.app-keys-panel').textContent(), /该应用下还没有发送密钥/);

  await appRow().locator('button[data-action="new-application-key"]').click();
  await page.locator('#send-key-modal-title').waitFor({ state: 'visible' });
  assert.equal((await page.locator('#send-key-modal-title').textContent()).trim(), '新建发送密钥');
  assert.match(await page.locator('.modal-card').textContent(), new RegExp(appName));
  await page.locator('.modal-card .channel-option', { hasText: channelName })
    .locator('input[name="send-key-channel"]')
    .check();
  await page.fill('#send-key-name', 'primary');
  const keyResponse = await submitAndWait('form[data-form="send-key"]', 'POST', '/api/v1/send-keys', 201);
  const createdKey = await keyResponse.json();
  assert.match(createdKey.api_key, /^nh_send_/, 'new send key must be returned once in full');
  await page.locator('#new-send-key-title').waitFor({ state: 'visible' });
  assert.equal((await page.locator('.key-secret').textContent()).trim(), createdKey.api_key);
  await page.getByRole('button', { name: '我已保存，关闭' }).click();
  await page.locator('#new-send-key-title').waitFor({ state: 'detached' });
  const keyRow = (name) => page.locator('.app-keys-panel tbody tr', { hasText: name });
  await keyRow('primary').waitFor({ state: 'visible' });
  assert.match(await page.locator('.app-keys-panel').textContent(), new RegExp(channelName));
  assert.match(await keyRow('primary').textContent(), /从未使用/);

  await keyRow('primary').locator('button[data-action="rotate-send-key"]').click();
  await page.locator('#send-key-modal-title').waitFor({ state: 'visible' });
  assert.equal((await page.locator('#send-key-modal-title').textContent()).trim(), '轮换发送密钥');
  assert.equal(await page.inputValue('#send-key-name'), '', 'rotation must leave name empty');
  assert.equal(
    await page.locator(`input[name="send-key-channel"][value="${channelId}"]`).isChecked(),
    true,
    'rotation must preselect the original allowed channels',
  );
  await page.fill('#send-key-name', 'rotated');
  const rotatedResponse = await submitAndWait('form[data-form="send-key"]', 'POST', '/api/v1/send-keys', 201);
  const rotatedKey = await rotatedResponse.json();
  assert.match(rotatedKey.api_key, /^nh_send_/);
  await page.locator('#new-send-key-title').waitFor({ state: 'visible' });
  assert.match(await page.locator('.modal-card').textContent(), /旧密钥「primary」仍然有效/);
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
  assert.match(await page.locator('.modal-card').textContent(), /旧密钥「primary」已删除/);
  assert.equal(await page.locator('button[data-action="delete-rotated-source-key"]').count(), 0);
  await page.getByRole('button', { name: '我已保存，关闭' }).click();
  await page.locator('#new-send-key-title').waitFor({ state: 'detached' });
  await keyRow('rotated').waitFor({ state: 'visible' });
  assert.equal(await keyRow('primary').count(), 0, 'old send key must be removed after rotation');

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

  // 4. Send a notification through the UI; the debug log channel fails.
  await goNav('send', '#send-title');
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

  // 5. Notifications: filters, export downloads, attempts, retry and deletion.
  await goNav('notifications', '#filter-q');
  await page.locator(`#filter-channel option[value="${channelId}"]`).waitFor({ state: 'attached' });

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
    'id,application_id,application_name,title,content,severity,status,created_at,finished_at,delivery_count,success_count,failed_count,pending_count,channels',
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
  await page.waitForFunction(() => document.getElementById('filter-q')?.value === '');
  assert.equal(await page.inputValue('#filter-channel'), '');
  assert.equal(await page.inputValue('#filter-delivery-status'), '');
  assert.equal(await page.inputValue('#filter-from'), '');
  assert.equal(await page.inputValue('#filter-to'), '');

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
  console.log(`Browser E2E passed: channel=${channelId} app=${appId} notification=${notificationId}`);
} catch (err) {
  await mkdir(screenshotDir, { recursive: true, mode: 0o700 }).catch(() => {});
  if (page) {
    await page.screenshot({ path: join(screenshotDir, 'ui-failure.png'), fullPage: true }).catch(() => {});
    await writeFile(join(screenshotDir, 'ui-failure.txt'), `${err.stack || err}\n`).catch(() => {});
  }
  throw err;
} finally {
  if (context) await context.close().catch(() => {});
  if (browser) await browser.close().catch(() => {});
}
