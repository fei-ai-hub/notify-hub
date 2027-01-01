(() => {
  'use strict';

  const ROUTES = ['send', 'notifications', 'channels', 'applications', 'admin-keys'];
  const NOTIFICATION_STATUS_LABELS = {
    processing: '处理中',
    success: '成功',
    partial: '部分成功',
    failed: '失败',
    skipped: '已跳过',
  };
  const DELIVERY_STATUS_LABELS = {
    pending: '等待中',
    success: '成功',
    failed: '失败',
    skipped: '已跳过',
  };
  const SKIP_REASON_LABELS = {
    channel_unavailable: '渠道不可用',
    channel_disabled: '渠道已禁用',
    severity_below_minimum: '级别低于路由最低要求',
    previous_channel_succeeded: '前序渠道已成功',
    dispatch_timeout: '派发超时',
  };
  const DELIVERY_MODE_LABELS = {
    broadcast: '全部投递',
    failover: '顺序故障转移',
  };
  const SEVERITY_LABELS = {
    info: '信息',
    warning: '警告',
    critical: '严重',
  };
  const CHANNEL_TYPE_LABELS = {
    webhook: 'Webhook',
    email: 'SMTP 邮件',
    log: '本地日志',
    im_push_bridge: 'IM 推送桥',
    bark: 'Bark',
    qq_bot: 'QQ 机器人',
  };
  const LOG_LEVELS = ['debug', 'info', 'warn', 'error'];
  const TLS_MODES = [
    { value: 'starttls', label: 'STARTTLS' },
    { value: 'implicit', label: 'Implicit TLS' },
    { value: 'none', label: '不加密（仅本地测试）' },
  ];

  const emptyNotificationState = () => ({
    items: [],
    total: 0,
    limit: 20,
    offset: 0,
    filters: { status: '', severity: '', applicationId: '', routeId: '', channel: '', deliveryStatus: '', from: '', to: '', q: '' },
    loading: false,
    error: '',
  });

  const state = {
    username: '',
    csrfToken: '',
    mustChangePassword: false,
    authenticated: false,
    booting: true,
    loginError: '',
    changePasswordError: '',
    route: 'send',
    channels: [],
    senders: [],
    qqbotAccounts: [],
    channelsLoading: false,
    channelsLoaded: false,
    channelsError: '',
    channelTab: 'channels',
    notifications: emptyNotificationState(),
    sendResult: null,
    channelEditor: null,
    senderEditor: null,
    qqbotAccountEditor: null,
    applications: [],
    applicationsLoading: false,
    applicationsLoaded: false,
    applicationsError: '',
    expandedApplications: {},
    applicationEditor: null,
    routes: [],
    routeEditor: null,
    sendKeys: [],
    sendKeyEditor: null,
    newSendKey: null,
    adminKeys: [],
    adminKeysLoading: false,
    adminKeysLoaded: false,
    adminKeysError: '',
    adminKeyEditor: null,
    newAdminKey: null,
    detail: { id: null, loading: false, data: null, error: '' },
  };

  let notificationsSeq = 0;
  let qqbotBindPollTimer = null;
  let qqbotBindPollSeq = 0;

  // ---------------------------------------------------------------------------
  // Utilities
  // ---------------------------------------------------------------------------

  function byId(id) {
    return document.getElementById(id);
  }

  function valueOf(id) {
    const node = byId(id);
    return node ? node.value : '';
  }

  function isChecked(id) {
    const node = byId(id);
    return !!(node && node.checked);
  }

  function esc(value) {
    return String(value == null ? '' : value).replace(/[&<>"']/g, (ch) => ({
      '&': '&amp;',
      '<': '&lt;',
      '>': '&gt;',
      '"': '&quot;',
      "'": '&#39;',
    }[ch]));
  }

  function formatTime(value) {
    if (!value) return '—';
    const date = new Date(value);
    if (Number.isNaN(date.getTime())) return String(value);
    return date.toLocaleString('zh-CN', { hour12: false });
  }

  function splitList(raw) {
    const seen = new Set();
    const out = [];
    String(raw || '').split(/[,\n;，；]+/).forEach((part) => {
      const value = part.trim();
      if (!value || seen.has(value)) return;
      seen.add(value);
      out.push(value);
    });
    return out;
  }

  function prettyJSON(value) {
    if (value === undefined || value === null) return '—';
    try {
      return JSON.stringify(value, null, 2);
    } catch (err) {
      return String(value);
    }
  }

  function truncate(value, max) {
    const text = String(value == null ? '' : value);
    if (text.length <= max) return text;
    return text.slice(0, max) + '…';
  }

  function showToast(message, type) {
    const root = byId('toast-root');
    if (!root) return;
    const item = document.createElement('div');
    item.className = `toast toast-${type || 'info'}`;
    item.textContent = message;
    root.appendChild(item);
    window.setTimeout(() => {
      item.classList.add('toast-out');
      window.setTimeout(() => item.remove(), 220);
    }, 3600);
  }

  function showFormError(id, message) {
    const node = byId(id);
    if (!node) return;
    node.textContent = message || '';
    node.hidden = !message;
  }

  function setButtonLoading(button, loading, loadingText) {
    if (!button) return;
    if (loading) {
      if (!button.dataset.originalText) button.dataset.originalText = button.textContent;
      button.disabled = true;
      button.textContent = loadingText || '处理中…';
    } else {
      button.disabled = false;
      if (button.dataset.originalText) button.textContent = button.dataset.originalText;
    }
  }

  function option(value, label, current) {
    return `<option value="${esc(value)}" ${String(value) === String(current) ? 'selected' : ''}>${esc(label)}</option>`;
  }

  // ---------------------------------------------------------------------------
  // API client
  // ---------------------------------------------------------------------------

  class ApiError extends Error {
    constructor(status, message, code, retryAfter) {
      super(message);
      this.name = 'ApiError';
      this.status = status;
      this.code = code || '';
      this.retryAfter = retryAfter || '';
    }
  }

  async function apiRequest(path, options) {
    const opts = options || {};
    const method = opts.method || 'GET';
    const headers = Object.assign({ Accept: 'application/json' }, opts.headers || {});
    if (opts.body !== undefined) headers['Content-Type'] = 'application/json';
    if (!['GET', 'HEAD', 'OPTIONS'].includes(method) && state.csrfToken) {
      headers['X-CSRF-Token'] = state.csrfToken;
    }
    const fetchOptions = {
      method,
      headers,
      cache: 'no-store',
      credentials: 'same-origin',
    };
    if (opts.body !== undefined) {
      fetchOptions.body = JSON.stringify(opts.body);
    }

    let response;
    try {
      response = await fetch('/api/v1' + path, fetchOptions);
    } catch (err) {
      throw new ApiError(0, '无法连接服务，请检查网络或服务状态');
    }

    const text = await response.text();
    let data = null;
    if (text) {
      try {
        data = JSON.parse(text);
      } catch (err) {
        data = null;
      }
    }

    if (!response.ok) {
      const message = data && data.error && data.error.message
        ? data.error.message
        : `请求失败（HTTP ${response.status}）`;
      const code = data && data.error ? data.error.code : '';
      throw new ApiError(response.status, message, code, response.headers.get('Retry-After'));
    }
    return data;
  }

  function handleUnauthorized(err) {
    if (!err) return false;
    if (err.status === 401) {
      clearSession('登录已失效，请重新登录');
      return true;
    }
    if (err.status === 403 && err.code === 'password_change_required') {
      state.mustChangePassword = true;
      render();
      return true;
    }
    if (err.status === 403 && err.code === 'csrf_invalid') {
      clearSession('会话校验失败，请重新登录');
      return true;
    }
    return false;
  }

  function applySession(data) {
    state.username = (data && data.username) || '';
    state.csrfToken = (data && data.csrf_token) || '';
    state.mustChangePassword = !!(data && data.must_change_password);
    state.authenticated = true;
    state.loginError = '';
    state.changePasswordError = '';
  }

  function clearSession(message) {
    cancelActiveQQBotBindSession();
    notificationsSeq += 1;
    state.username = '';
    state.csrfToken = '';
    state.mustChangePassword = false;
    state.authenticated = false;
    state.route = 'send';
    state.channels = [];
    state.senders = [];
    state.qqbotAccounts = [];
    state.channelsLoading = false;
    state.channelsLoaded = false;
    state.channelsError = '';
    state.channelTab = 'channels';
    state.notifications = emptyNotificationState();
    state.sendResult = null;
    state.channelEditor = null;
    state.senderEditor = null;
    state.qqbotAccountEditor = null;
    state.applications = [];
    state.applicationsLoading = false;
    state.applicationsLoaded = false;
    state.applicationsError = '';
    state.expandedApplications = {};
    state.applicationEditor = null;
    state.routeEditor = null;
    state.routes = [];
    state.sendKeys = [];
    state.sendKeyEditor = null;
    state.newSendKey = null;
    state.adminKeys = [];
    state.adminKeysLoading = false;
    state.adminKeysLoaded = false;
    state.adminKeysError = '';
    state.adminKeyEditor = null;
    state.newAdminKey = null;
    state.detail = { id: null, loading: false, data: null, error: '' };
    state.loginError = message || '';
    state.changePasswordError = '';
    state.booting = false;
    render();
  }

  function enterApp() {
    state.booting = false;
    state.route = parseRoute();
    if (window.location.hash !== '#/' + state.route) {
      window.location.hash = '#/' + state.route;
    }
    render();
    ensureRouteData();
  }

  // ---------------------------------------------------------------------------
  // Routing and data loading
  // ---------------------------------------------------------------------------

  function parseRoute() {
    const raw = String(window.location.hash || '').replace(/^#\/?/, '');
    if (raw === 'send-keys') return 'applications';
    return ROUTES.includes(raw) ? raw : 'send';
  }

  function ensureRouteData() {
    if (!state.authenticated || state.mustChangePassword) return;
    if (state.route === 'notifications') {
      loadNotifications();
    } else if (state.route === 'channels') {
      loadChannels();
    } else if (state.route === 'applications') {
      loadApplications();
    } else if (state.route === 'admin-keys') {
      loadAdminKeys();
    } else if (state.route === 'send' && !state.channelsLoaded && !state.channelsLoading) {
      loadChannels();
    }
  }

  async function loadAdminKeys() {
    if (!state.authenticated) return;
    const routeAtStart = state.route;
    state.adminKeysLoading = true;
    if (routeAtStart === 'admin-keys') render();
    try {
      const keyData = await apiRequest('/admin-keys');
      state.adminKeys = (keyData && keyData.items) || [];
      state.adminKeysError = '';
      state.adminKeysLoaded = true;
    } catch (err) {
      if (handleUnauthorized(err)) return;
      state.adminKeysError = err.message;
      state.adminKeysLoaded = true;
    } finally {
      state.adminKeysLoading = false;
      if (state.route === routeAtStart && routeAtStart === 'admin-keys') render();
    }
  }

  async function loadApplications() {
    if (!state.authenticated) return;
    const routeAtStart = state.route;
    state.applicationsLoading = true;
    if (routeAtStart === 'applications') render();
    try {
      const [appData, keyData, channelData, senderData, routeData, qqbotAccountData] = await Promise.all([
        apiRequest('/applications'),
        apiRequest('/send-keys'),
        apiRequest('/channels'),
        apiRequest('/senders'),
        apiRequest('/routes'),
        apiRequest('/qqbot-accounts'),
      ]);
      state.applications = (appData && appData.items) || [];
      state.applicationsError = '';
      state.applicationsLoaded = true;
      state.sendKeys = (keyData && keyData.items) || [];
      state.channels = (channelData && channelData.items) || [];
      state.senders = (senderData && senderData.items) || [];
      state.qqbotAccounts = (qqbotAccountData && qqbotAccountData.items) || [];
      state.routes = (routeData && routeData.items) || [];
      state.channelsError = '';
      state.channelsLoaded = true;
    } catch (err) {
      if (handleUnauthorized(err)) return;
      state.applicationsError = err.message;
      state.applicationsLoaded = true;
    } finally {
      state.applicationsLoading = false;
      if (state.route === routeAtStart && routeAtStart === 'applications') render();
    }
  }

  async function loadChannels() {
    if (!state.authenticated) return;
    const routeAtStart = state.route;
    state.channelsLoading = true;
    if (routeAtStart === 'channels' || routeAtStart === 'send') render();
    try {
      const [channelData, senderData, qqbotAccountData] = await Promise.all([
        apiRequest('/channels'),
        apiRequest('/senders'),
        apiRequest('/qqbot-accounts'),
      ]);
      state.channels = (channelData && channelData.items) || [];
      state.senders = (senderData && senderData.items) || [];
      state.qqbotAccounts = (qqbotAccountData && qqbotAccountData.items) || [];
      state.channelsError = '';
      state.channelsLoaded = true;
    } catch (err) {
      if (handleUnauthorized(err)) return;
      state.channelsError = err.message;
      state.channelsLoaded = true;
    } finally {
      state.channelsLoading = false;
      if (state.route === routeAtStart && (routeAtStart === 'channels' || routeAtStart === 'send')) render();
    }
  }

  function localDateTimeToISO(raw) {
    const value = String(raw || '').trim();
    if (!value) return '';
    const date = new Date(value);
    if (Number.isNaN(date.getTime())) return '';
    return date.toISOString();
  }

  function buildNotificationParams(includePagination) {
    const n = state.notifications;
    const params = new URLSearchParams();
    if (includePagination) {
      params.set('limit', String(n.limit));
      params.set('offset', String(n.offset));
    }
    const f = n.filters;
    if (f.status) params.set('status', f.status);
    if (f.severity) params.set('severity', f.severity);
    if (f.applicationId) params.set('application_id', f.applicationId);
    if (f.routeId) params.set('route_id', f.routeId);
    if (f.channel) params.set('channel', f.channel);
    if (f.deliveryStatus) params.set('delivery_status', f.deliveryStatus);
    if (f.from) {
      const from = localDateTimeToISO(f.from);
      if (from) params.set('from', from);
    }
    if (f.to) {
      const to = localDateTimeToISO(f.to);
      if (to) params.set('to', to);
    }
    if (f.q) params.set('q', f.q);
    return params;
  }

  async function loadNotifications() {
    if (!state.authenticated) return;
    const seq = ++notificationsSeq;
    state.notifications.loading = true;
    state.notifications.error = '';
    if (state.route === 'notifications') render();

    const params = buildNotificationParams(true);
    try {
      const [data, appData, channelData, routeData] = await Promise.all([
        apiRequest('/notifications?' + params.toString()),
        apiRequest('/applications'),
        apiRequest('/channels'),
        apiRequest('/routes'),
      ]);
      if (seq !== notificationsSeq) return;
      state.applications = (appData && appData.items) || [];
      state.applicationsError = '';
      state.applicationsLoaded = true;
      state.channels = (channelData && channelData.items) || [];
      state.channelsError = '';
      state.channelsLoaded = true;
      state.routes = (routeData && routeData.items) || [];
      state.notifications.items = (data && Array.isArray(data.items)) ? data.items : [];
      state.notifications.total = Number(data && data.total) || 0;
      state.notifications.limit = Number(data && data.limit) || state.notifications.limit;
      state.notifications.offset = Number(data && data.offset) || 0;
    } catch (err) {
      if (seq !== notificationsSeq) return;
      if (handleUnauthorized(err)) return;
      state.notifications.error = err.message;
    } finally {
      if (seq === notificationsSeq) {
        state.notifications.loading = false;
        if (state.route === 'notifications') render();
      }
    }
  }

  function openNotificationDetail(id) {
    if (!id) return;
    state.channelEditor = null;
    state.qqbotAccountEditor = null;
    state.senderEditor = null;
    state.sendKeyEditor = null;
    state.newSendKey = null;
    state.adminKeyEditor = null;
    state.newAdminKey = null;
    state.applicationEditor = null;
    state.routeEditor = null;
    state.detail = { id, loading: true, data: null, error: '' };
    renderModal();
    apiRequest('/notifications/' + encodeURIComponent(id))
      .then((data) => {
        if (!state.detail.id || state.detail.id !== id) return;
        state.detail = { id, loading: false, data, error: '' };
        renderModal();
      })
      .catch((err) => {
        if (!state.detail.id || state.detail.id !== id) return;
        if (handleUnauthorized(err)) return;
        state.detail = { id, loading: false, data: null, error: err.message };
        renderModal();
      });
  }

  function openChannelEditor(channel) {
    cancelActiveQQBotBindSession();
    state.detail = { id: null, loading: false, data: null, error: '' };
    state.qqbotAccountEditor = null;
    state.senderEditor = null;
    state.sendKeyEditor = null;
    state.newSendKey = null;
    state.adminKeyEditor = null;
    state.newAdminKey = null;
    state.applicationEditor = null;
    state.routeEditor = null;
    state.channelEditor = {
      mode: channel ? 'edit' : 'create',
      type: channel ? channel.type : 'webhook',
      channel: channel || null,
      error: '',
      qqbotTargets: null,
      qqbotTargetsError: '',
      qqbotStatus: null,
      qqbotStatusError: '',
    };
    renderModal();
    {
      const name = byId('channel-name');
      if (name) name.focus();
    }
  }

  function openSenderEditor(sender) {
    state.detail = { id: null, loading: false, data: null, error: '' };
    state.channelEditor = null;
    state.qqbotAccountEditor = null;
    state.sendKeyEditor = null;
    state.newSendKey = null;
    state.adminKeyEditor = null;
    state.newAdminKey = null;
    state.applicationEditor = null;
    state.routeEditor = null;
    state.senderEditor = {
      mode: sender ? 'edit' : 'create',
      sender: sender || null,
      error: '',
    };
    renderModal();
    {
      const name = byId('sender-name');
      if (name) name.focus();
    }
  }

  function openQQBotAccountEditor(account) {
    cancelActiveQQBotBindSession();
    state.detail = { id: null, loading: false, data: null, error: '' };
    state.channelEditor = null;
    state.senderEditor = null;
    state.sendKeyEditor = null;
    state.newSendKey = null;
    state.adminKeyEditor = null;
    state.newAdminKey = null;
    state.applicationEditor = null;
    state.routeEditor = null;
    state.qqbotAccountEditor = {
      mode: account ? 'edit' : 'create',
      account: account || null,
      error: '',
      draftName: account ? account.name || '' : '',
      draftAppId: account ? account.app_id || '' : '',
      bindSessionId: '',
      bindQrUrl: '',
      bindStatus: '',
      bindAppId: '',
      bindExpiresAt: '',
      bindError: '',
      bindStarting: false,
    };
    renderModal();
    {
      const name = byId('qqbot-account-name');
      if (name) name.focus();
    }
  }

  function openSendKeyEditor(applicationId, sourceKey) {
    const targetApplicationId = (applicationId || '').trim();
    if (!targetApplicationId) return;
    state.detail = { id: null, loading: false, data: null, error: '' };
    state.channelEditor = null;
    state.qqbotAccountEditor = null;
    state.senderEditor = null;
    state.newSendKey = null;
    state.adminKeyEditor = null;
    state.newAdminKey = null;
    state.applicationEditor = null;
    state.routeEditor = null;
    state.sendKeyEditor = {
      mode: sourceKey ? 'rotate' : 'create',
      applicationId: targetApplicationId,
      routeId: sourceKey ? (sourceKey.route_id || '') : '',
      sourceKeyId: sourceKey ? sourceKey.id : '',
      sourceKeyName: sourceKey ? sourceKey.name : '',
      error: '',
    };
    renderModal();
    {
      const name = byId('send-key-name');
      if (name) name.focus();
    }
  }

  function openSendKeyRouteEditor(applicationId, key) {
    const targetApplicationId = (applicationId || '').trim();
    if (!targetApplicationId || !key) return;
    state.detail = { id: null, loading: false, data: null, error: '' };
    state.channelEditor = null;
    state.qqbotAccountEditor = null;
    state.senderEditor = null;
    state.newSendKey = null;
    state.adminKeyEditor = null;
    state.newAdminKey = null;
    state.applicationEditor = null;
    state.routeEditor = null;
    state.sendKeyEditor = {
      mode: 'rebind',
      applicationId: targetApplicationId,
      keyId: key.id,
      keyName: key.name,
      routeId: key.route_id || '',
      error: '',
    };
    renderModal();
    {
      const routeSelect = byId('send-key-route-id');
      if (routeSelect) routeSelect.focus();
    }
  }

  function openRouteEditor(applicationId, route) {
    const targetApplicationId = (applicationId || '').trim();
    if (!targetApplicationId) return;
    const application = (state.applications || []).find((app) => app.id === targetApplicationId);
    state.detail = { id: null, loading: false, data: null, error: '' };
    state.channelEditor = null;
    state.qqbotAccountEditor = null;
    state.senderEditor = null;
    state.sendKeyEditor = null;
    state.newSendKey = null;
    state.adminKeyEditor = null;
    state.newAdminKey = null;
    state.applicationEditor = null;
    const bindings = route && Array.isArray(route.channels) && route.channels.length
      ? route.channels.map((binding) => ({
          channel_id: binding.channel_id || '',
          min_severity: binding.min_severity || 'info',
        }))
      : [{ channel_id: '', min_severity: 'info' }];
    state.routeEditor = {
      mode: route ? 'edit' : 'create',
      applicationId: targetApplicationId,
      applicationName: application ? application.name : (route && route.application_name) || '',
      route: route || null,
      draftName: route ? route.name || '' : '',
      draftEnabled: route ? route.enabled !== false : true,
      deliveryMode: route && route.delivery_mode === 'failover' ? 'failover' : 'broadcast',
      channels: bindings,
      error: '',
    };
    renderModal();
    {
      const name = byId('route-name');
      if (name) name.focus();
    }
  }

  function openNewSendKey(created, rotationSource) {
    state.detail = { id: null, loading: false, data: null, error: '' };
    state.channelEditor = null;
    state.qqbotAccountEditor = null;
    state.senderEditor = null;
    state.sendKeyEditor = null;
    state.adminKeyEditor = null;
    state.newAdminKey = null;
    state.applicationEditor = null;
    state.routeEditor = null;
    state.newSendKey = Object.assign({}, created, rotationSource ? {
      rotateFromId: rotationSource.id || '',
      rotateFromName: rotationSource.name || '',
    } : {});
    renderModal();
  }

  function openAdminKeyEditor() {
    state.detail = { id: null, loading: false, data: null, error: '' };
    state.channelEditor = null;
    state.qqbotAccountEditor = null;
    state.senderEditor = null;
    state.sendKeyEditor = null;
    state.newSendKey = null;
    state.newAdminKey = null;
    state.applicationEditor = null;
    state.routeEditor = null;
    state.adminKeyEditor = { error: '' };
    renderModal();
    {
      const name = byId('admin-key-name');
      if (name) name.focus();
    }
  }

  function openNewAdminKey(created) {
    state.detail = { id: null, loading: false, data: null, error: '' };
    state.channelEditor = null;
    state.qqbotAccountEditor = null;
    state.senderEditor = null;
    state.sendKeyEditor = null;
    state.newSendKey = null;
    state.adminKeyEditor = null;
    state.applicationEditor = null;
    state.routeEditor = null;
    state.newAdminKey = created;
    renderModal();
  }

  function openApplicationEditor(application) {
    state.detail = { id: null, loading: false, data: null, error: '' };
    state.channelEditor = null;
    state.qqbotAccountEditor = null;
    state.senderEditor = null;
    state.sendKeyEditor = null;
    state.newSendKey = null;
    state.adminKeyEditor = null;
    state.newAdminKey = null;
    state.routeEditor = null;
    state.applicationEditor = {
      mode: application ? 'edit' : 'create',
      application: application || null,
      error: '',
    };
    renderModal();
    {
      const name = byId('application-name');
      if (name) name.focus();
    }
  }

  function closeModal() {
    cancelActiveQQBotBindSession();
    state.detail = { id: null, loading: false, data: null, error: '' };
    state.channelEditor = null;
    state.qqbotAccountEditor = null;
    state.senderEditor = null;
    state.sendKeyEditor = null;
    state.newSendKey = null;
    state.adminKeyEditor = null;
    state.newAdminKey = null;
    state.applicationEditor = null;
    state.routeEditor = null;
    renderModal();
  }

  // ---------------------------------------------------------------------------
  // Badges and summaries
  // ---------------------------------------------------------------------------

  function statusBadge(status) {
    const key = String(status || '');
    const label = NOTIFICATION_STATUS_LABELS[key] || DELIVERY_STATUS_LABELS[key] || key || '未知';
    return `<span class="badge badge-status status-${esc(key)}">${esc(label)}</span>`;
  }

  function severityBadge(severity) {
    const key = String(severity || 'info');
    const label = SEVERITY_LABELS[key] || key;
    return `<span class="badge badge-severity sev-${esc(key)}">${esc(label)}</span>`;
  }

  function typeBadge(type) {
    const key = String(type || '');
    return `<span class="badge badge-type type-${esc(key)}">${esc(CHANNEL_TYPE_LABELS[key] || key || '未知')}</span>`;
  }

  function channelConfigObject(channel) {
    const cfg = channel && channel.config;
    return cfg && typeof cfg === 'object' && !Array.isArray(cfg) ? cfg : {};
  }

  function summarizeChannelConfig(channel) {
    const cfg = channelConfigObject(channel);
    switch (channel && channel.type) {
      case 'webhook':
        return `${cfg.method || 'POST'} ${cfg.url || ''}`;
      case 'email': {
        const sender = (state.senders || []).find((item) => item.id === cfg.sender_id);
        const senderName = sender ? sender.name : (cfg.sender_id || '未指定发信配置');
        const recipients = Array.isArray(cfg.to) ? cfg.to.join(', ') : '';
        return `${senderName} → ${recipients}`;
      }
      case 'log':
        return `level=${cfg.level || 'info'}`;
      case 'im_push_bridge': {
        const parts = [cfg.url || '未设置推送桥 URL'];
        if (cfg.alias) parts.push(`alias=${cfg.alias}`);
        if (cfg.target) parts.push(`target=${cfg.target}`);
        if (cfg.bot) parts.push(`bot=${cfg.bot}`);
        return parts.join(' · ');
      }
      case 'bark':
        return `${cfg.url || '未设置 Bark 地址'} · group=${cfg.group || 'notify-hub'} · level=${cfg.level || 'active'} · device_key=***`;
      case 'qq_bot': {
        const account = (state.qqbotAccounts || []).find((item) => item.id === cfg.account_id);
        const accountLabel = account ? account.name : '未知机器人账号';
        const targetLabel = cfg.target_type === 'c2c' ? '单聊' : '群聊';
        const sandbox = cfg.sandbox ? ' · sandbox' : '';
        return `${accountLabel} (${cfg.account_id || '未指定'}) · ${targetLabel} → ${cfg.target_id || '未设置目标'}${sandbox} · timeout=${cfg.timeout_seconds || 10}s`;
      }
      default:
        return '—';
    }
  }

  function summarizeSenderConfig(sender) {
    const cfg = channelConfigObject(sender);
    const tls = cfg.tls_mode || 'starttls';
    return `${cfg.host || ''}:${cfg.port || 587} · ${cfg.from || '未设置发件人'} · ${tls}`;
  }

  function summarizeRouteChannels(route) {
    const bindings = route && Array.isArray(route.channels) ? route.channels : [];
    if (!bindings.length) return '未绑定渠道';
    const items = bindings.map((binding) => {
      const name = binding.channel_name || binding.channel_id || '未知渠道';
      const unavailable = binding.channel_enabled === false || !binding.channel_name ? '（不可用）' : '';
      return `${name}${unavailable} >= ${SEVERITY_LABELS[binding.min_severity] || binding.min_severity || '信息'}`;
    });
    if (route && route.delivery_mode === 'failover') {
      return `顺序：${items.join(' → ')}`;
    }
    return items.join('；');
  }

  function routeOptionLabel(route) {
    const disabled = route.enabled === false ? '（已禁用）' : '';
    return `${route.name}${disabled} · ${summarizeRouteChannels(route)}`;
  }

  function expiryBadge(expiresAt) {
    if (!expiresAt) return '<span class="badge badge-muted">永不过期</span>';
    const timestamp = new Date(expiresAt).getTime();
    if (Number.isNaN(timestamp)) return `<span class="nowrap">${esc(formatTime(expiresAt))}</span>`;
    const expired = timestamp <= Date.now();
    return `<span class="badge ${expired ? 'badge-expired' : 'badge-success'}">${expired ? '已过期' : '有效'}</span> <span class="nowrap">${esc(formatTime(expiresAt))}</span>`;
  }

  function readOptionalExpiryDays(id) {
    const raw = valueOf(id).trim();
    if (!raw) return { value: null };
    if (!/^\d+$/.test(raw)) return { error: '有效期天数必须是正整数' };
    const days = Number(raw);
    if (!Number.isSafeInteger(days) || days < 1 || days > 36500) {
      return { error: '有效期天数必须在 1-36500 之间' };
    }
    return { value: new Date(Date.now() + days * 24 * 60 * 60 * 1000).toISOString() };
  }

  // ---------------------------------------------------------------------------
  // Rendering: shell and pages
  // ---------------------------------------------------------------------------

  function render() {
    const app = byId('app');
    if (!app) return;
    if (state.booting) {
      app.innerHTML = '<div class="boot-screen"><div class="spinner" aria-hidden="true"></div><p>正在加载 notify-hub…</p></div>';
    } else if (!state.authenticated) {
      app.innerHTML = renderLogin();
    } else if (state.mustChangePassword) {
      app.innerHTML = renderChangePassword();
    } else {
      app.innerHTML = renderShell();
    }
    renderModal();
  }

  function renderLogin() {
    const error = state.loginError
      ? `<div class="form-error" id="login-error">${esc(state.loginError)}</div>`
      : '<div class="form-error" id="login-error" hidden></div>';
    return `
      <div class="login-page">
        <div class="login-card">
          <div class="login-brand">
            <div class="brand-mark brand-mark-lg" aria-hidden="true">N</div>
            <div>
              <div class="eyebrow">notify-hub</div>
              <h1>统一通知网关</h1>
            </div>
          </div>
          <p class="login-lead">使用用户名和密码登录管理台。首次登录后需要修改初始密码。</p>
          <form data-form="login" class="form-stack" novalidate>
            <div class="field">
              <label for="login-username">用户名</label>
              <input id="login-username" name="username" type="text" autocomplete="username" placeholder="admin" required autofocus>
            </div>
            <div class="field">
              <label for="login-password">密码</label>
              <input id="login-password" name="password" type="password" autocomplete="current-password" placeholder="请输入密码" required>
            </div>
            ${error}
            <button class="btn btn-primary btn-block" type="submit">登录</button>
          </form>
          <p class="login-foot">登录状态由 HttpOnly Cookie 保护，退出登录会清除会话。</p>
        </div>
      </div>
    `;
  }

  function renderChangePassword() {
    const error = state.changePasswordError
      ? `<div class="form-error" id="change-password-error">${esc(state.changePasswordError)}</div>`
      : '<div class="form-error" id="change-password-error" hidden></div>';
    return `
      <div class="login-page">
        <div class="login-card">
          <div class="login-brand">
            <div class="brand-mark brand-mark-lg" aria-hidden="true">N</div>
            <div>
              <div class="eyebrow">notify-hub</div>
              <h1>修改初始密码</h1>
            </div>
          </div>
          <p class="login-lead">首次登录需要先修改密码，完成之后才能使用管理台。</p>
          <div class="notice">当前账号：${esc(state.username)}</div>
          <form data-form="change-password" class="form-stack" novalidate>
            <div class="field">
              <label for="change-current-password">当前密码</label>
              <input id="change-current-password" name="current_password" type="password" autocomplete="current-password" placeholder="请输入当前密码" required autofocus>
            </div>
            <div class="field">
              <label for="change-new-password">新密码</label>
              <input id="change-new-password" name="new_password" type="password" autocomplete="new-password" minlength="12" placeholder="至少 12 个字符" required>
            </div>
            <div class="field">
              <label for="change-confirm-password">确认新密码</label>
              <input id="change-confirm-password" name="confirm_password" type="password" autocomplete="new-password" minlength="12" placeholder="再次输入新密码" required>
            </div>
            ${error}
            <button class="btn btn-primary btn-block" type="submit">修改密码并进入管理台</button>
            <button class="btn btn-ghost btn-block" type="button" data-action="logout">退出登录</button>
          </form>
        </div>
      </div>
    `;
  }

  function renderShell() {
    const pages = {
      send: { title: '发送通知', subtitle: '通过已配置的渠道快速投递一条通知' },
      notifications: { title: '通知记录', subtitle: '查看投递结果与历史记录' },
      channels: { title: '渠道管理', subtitle: '配置 Webhook、SMTP 邮件、IM 推送桥、Bark、QQ 机器人和日志渠道' },
      applications: { title: '应用', subtitle: '管理业务调用方及归属的发送密钥' },
      'admin-keys': { title: '管理员密钥', subtitle: '默认关闭；仅在需要程序化管理时创建管理员 API Key' },
    };
    const page = pages[state.route] || pages.send;
    const nav = [
      { id: 'send', label: '发送通知', glyph: '↗' },
      { id: 'notifications', label: '通知记录', glyph: '☰' },
      { id: 'channels', label: '渠道管理', glyph: '⚙' },
      { id: 'applications', label: '应用', glyph: '▣' },
      { id: 'admin-keys', label: '管理员密钥', glyph: '★' },
    ];

    return `
      <div class="app-shell">
        <aside class="sidebar">
          <div class="sidebar-brand">
            <div class="brand-mark" aria-hidden="true">N</div>
            <div>
              <div class="brand-name">notify-hub</div>
              <div class="brand-sub">统一通知网关</div>
            </div>
          </div>
          <nav class="nav" aria-label="主导航">
            ${nav.map((item) => `
              <a class="nav-item ${state.route === item.id ? 'active' : ''}" href="#/${item.id}" ${state.route === item.id ? 'aria-current="page"' : ''}>
                <span class="nav-glyph" aria-hidden="true">${item.glyph}</span>
                <span>${item.label}</span>
              </a>
            `).join('')}
          </nav>
          <div class="sidebar-footer">
            <div class="role-box">
              <span class="role-dot admin" aria-hidden="true"></span>
              <div>
                <div class="role-label">${esc(state.username || '管理员')}</div>
                <div class="role-sub">管理员</div>
              </div>
            </div>
            <button class="btn btn-sidebar" type="button" data-action="logout">退出登录</button>
          </div>
        </aside>
        <main class="main">
          <header class="topbar">
            <div>
              <h1>${page.title}</h1>
              <p class="topbar-sub">${page.subtitle}</p>
            </div>
            <div class="topbar-badge">管理员</div>
          </header>
          <div class="content">${renderPage()}</div>
        </main>
      </div>
    `;
  }

  function renderPage() {
    if (state.route === 'notifications') return renderNotificationsPage();
    if (state.route === 'channels') return renderChannelsPage();
    if (state.route === 'applications') return renderApplicationsPage();
    if (state.route === 'admin-keys') return renderAdminKeysPage();
    return renderSendPage();
  }

  function renderSendPage() {
    const result = state.sendResult ? renderSendResult(state.sendResult) : '';
    return `
      <div class="page-stack">
        ${result}
        <div class="card form-card">
          <div class="card-header">
            <div>
              <h2>新建通知</h2>
              <p class="muted small">一次请求可同时投递到多个渠道，投递完成后返回最终结果。</p>
            </div>
            <span class="badge badge-muted">${state.channels.filter((c) => c.enabled).length} 个启用渠道</span>
          </div>
          <form data-form="send" class="form-stack" novalidate>
            <div class="field">
              <label for="send-title">标题</label>
              <input id="send-title" type="text" maxlength="200" placeholder="例如：部署完成" required>
            </div>
            <div class="form-row">
              <div class="field">
                <label for="send-severity">严重级别</label>
                <select id="send-severity" required>
                  ${option('info', '信息', 'info')}
                  ${option('warning', '警告', 'info')}
                  ${option('critical', '严重', 'info')}
                </select>
              </div>
              <div class="field">
                <label for="send-idempotency">Idempotency-Key（可选）</label>
                <input id="send-idempotency" type="text" maxlength="200" placeholder="例如：deploy-2026-12-10-api" autocomplete="off">
              </div>
            </div>
            <div class="field">
              <label for="send-content">内容</label>
              <textarea id="send-content" rows="8" maxlength="100000" placeholder="通知正文…" required></textarea>
            </div>
            <div class="field">
              <label for="send-metadata">Metadata（可选，JSON 对象）</label>
              <textarea id="send-metadata" rows="3" placeholder='{"env":"prod","service":"api"}'></textarea>
              <p class="hint">留空表示不附加 metadata；必须是合法 JSON 对象，最大 64KB。</p>
            </div>
            ${renderSendChannelSelector()}
            <div class="form-error" id="send-error" hidden></div>
            <div class="form-actions">
              <button class="btn btn-primary" type="submit">发送通知</button>
            </div>
          </form>
        </div>
      </div>
    `;
  }

  function renderSendChannelSelector() {
    if (state.channelsLoading && !state.channelsLoaded) {
      return `
        <div class="field">
          <label>目标渠道</label>
          <div class="empty-inline">正在加载渠道…</div>
        </div>
      `;
    }
    if (state.channelsError) {
      return `
        <div class="field">
          <label>目标渠道</label>
          <div class="inline-error">
            <span>${esc(state.channelsError)}</span>
            <button class="btn btn-sm btn-ghost" type="button" data-action="refresh-channels">重试</button>
          </div>
        </div>
      `;
    }

    if (!state.channels.length) {
      return `
        <div class="field">
          <label>目标渠道</label>
          <div class="empty-inline">还没有渠道，<a href="#/channels">前往渠道管理创建</a>。</div>
        </div>
      `;
    }

    const options = state.channels.map((channel) => {
      const disabled = !channel.enabled;
      return `
        <label class="channel-option ${disabled ? 'is-disabled' : ''}">
          <input type="checkbox" name="send-channel" value="${esc(channel.name)}" ${disabled ? 'disabled' : ''}>
          <span class="channel-option-main">
            <span class="channel-option-name">${esc(channel.name)}</span>
            <span class="muted small">${esc(CHANNEL_TYPE_LABELS[channel.type] || channel.type)} · ${esc(summarizeChannelConfig(channel))}</span>
          </span>
          ${disabled ? '<span class="badge badge-muted">已禁用</span>' : ''}
        </label>
      `;
    }).join('');

    return `
      <div class="field">
        <label>目标渠道</label>
        <div class="channel-picker">${options}</div>
        <p class="hint">发送前必须至少勾选一个目标渠道（当前可选 ${state.channels.filter((c) => c.enabled).length} 个）；已禁用的渠道不可选择。</p>
      </div>
    `;
  }

  function renderSendResult(notification) {
    const deliveries = Array.isArray(notification.deliveries) ? notification.deliveries : [];
    return `
      <div class="card result-card">
        <div class="card-header">
          <div>
            <div class="eyebrow">发送结果</div>
            <h2>${esc(notification.title)}</h2>
          </div>
          ${statusBadge(notification.status)}
        </div>
        <div class="meta-row">
          <span class="meta-item"><span class="meta-label">ID</span><code>${esc(notification.id)}</code></span>
          ${notification.application_name ? `<span class="meta-item"><span class="meta-label">应用</span>${esc(notification.application_name)}</span>` : ''}
          ${notification.route_name || notification.route_id ? `<span class="meta-item"><span class="meta-label">任务路由</span>${esc(notification.route_name || notification.route_id)}</span>` : ''}
          <span class="meta-item"><span class="meta-label">级别</span>${severityBadge(notification.severity)}</span>
          <span class="meta-item"><span class="meta-label">创建时间</span>${esc(formatTime(notification.created_at))}</span>
        </div>
        <div class="detail-section">
          <h4>投递结果（${deliveries.length}）</h4>
          ${deliveries.length
            ? `<div class="delivery-list">${deliveries.map((delivery) => renderDeliveryItem(delivery, false)).join('')}</div>`
            : '<p class="muted">没有投递记录。</p>'}
        </div>
        <div class="form-actions">
          <button class="btn btn-ghost" type="button" data-action="clear-send-result">继续发送</button>
          <button class="btn btn-secondary" type="button" data-action="open-notification" data-id="${esc(notification.id)}">查看详情</button>
        </div>
      </div>
    `;
  }

  function renderNotificationsPage() {
    const n = state.notifications;
    let body = '';

    if (n.loading) {
      body = renderLoading('正在加载通知记录…');
    } else if (n.error) {
      body = renderError(n.error, 'refresh-notifications');
    } else if (!n.items.length) {
      body = renderEmpty('暂无通知记录', '发送一条通知后，记录会显示在这里。');
    } else {
      const rows = n.items.map((item) => `
        <tr>
          <td>
            <div class="cell-title">${esc(item.title)}</div>
            <div class="cell-sub">${esc(truncate(item.content, 72))}</div>
          </td>
          <td>${item.application_name ? esc(item.application_name) : '—'}</td>
          <td>${item.route_name || item.route_id ? esc(item.route_name || item.route_id) : '—'}</td>
          <td>${severityBadge(item.severity)}</td>
          <td>${statusBadge(item.status)}</td>
          <td class="nowrap">${esc(formatTime(item.created_at))}</td>
          <td class="cell-actions">
            <button class="btn btn-sm btn-ghost" type="button" data-action="open-notification" data-id="${esc(item.id)}">查看</button>
          </td>
        </tr>
      `).join('');

      body = `
        <div class="table-wrap">
          <table class="data-table">
            <thead>
              <tr>
                <th>标题</th>
                <th>应用</th>
                <th>任务路由</th>
                <th>级别</th>
                <th>状态</th>
                <th>创建时间</th>
                <th></th>
              </tr>
            </thead>
            <tbody>${rows}</tbody>
          </table>
        </div>
        ${renderPagination(n)}
      `;
    }

    return `
      <div class="page-stack">
        <form class="card filter-card" data-form="notifications-filter" novalidate>
          <div class="filter-grid">
            <div class="field">
              <label for="filter-status">状态</label>
              <select id="filter-status">
                ${option('', '全部状态', n.filters.status)}
                ${option('processing', '处理中', n.filters.status)}
                ${option('success', '成功', n.filters.status)}
                ${option('partial', '部分成功', n.filters.status)}
                ${option('failed', '失败', n.filters.status)}
                ${option('skipped', '已跳过', n.filters.status)}
              </select>
            </div>
            <div class="field">
              <label for="filter-severity">严重级别</label>
              <select id="filter-severity">
                ${option('', '全部级别', n.filters.severity)}
                ${option('info', '信息', n.filters.severity)}
                ${option('warning', '警告', n.filters.severity)}
                ${option('critical', '严重', n.filters.severity)}
              </select>
            </div>
            <div class="field">
              <label for="filter-application">应用</label>
              <select id="filter-application">
                ${option('', '全部应用', n.filters.applicationId)}
                ${(state.applications || []).map((app) => option(app.id, app.name, n.filters.applicationId)).join('')}
              </select>
            </div>
            <div class="field">
              <label for="filter-route">任务路由</label>
              <select id="filter-route">
                ${option('', '全部任务路由', n.filters.routeId)}
                ${(state.routes || []).map((route) => option(
                  route.id,
                  `${route.application_name || route.application_id || '未知应用'} / ${route.name}${route.enabled === false ? '（已禁用）' : ''}`,
                  n.filters.routeId,
                )).join('')}
              </select>
            </div>
            <div class="field">
              <label for="filter-channel">渠道</label>
              <select id="filter-channel">
                ${option('', '全部渠道', n.filters.channel)}
                ${(state.channels || []).map((channel) => option(channel.id, channel.name, n.filters.channel)).join('')}
              </select>
            </div>
            <div class="field">
              <label for="filter-delivery-status">投递状态</label>
              <select id="filter-delivery-status">
                ${option('', '全部投递结果', n.filters.deliveryStatus)}
                ${option('pending', '存在等待中投递', n.filters.deliveryStatus)}
                ${option('success', '存在成功投递', n.filters.deliveryStatus)}
                ${option('failed', '存在失败投递', n.filters.deliveryStatus)}
                ${option('skipped', '存在已跳过投递', n.filters.deliveryStatus)}
              </select>
            </div>
            <div class="field">
              <label for="filter-from">开始时间</label>
              <input id="filter-from" type="datetime-local" value="${esc(n.filters.from)}">
            </div>
            <div class="field">
              <label for="filter-to">结束时间</label>
              <input id="filter-to" type="datetime-local" value="${esc(n.filters.to)}">
            </div>
            <div class="field filter-field-wide">
              <label for="filter-q">关键词</label>
              <input id="filter-q" type="text" maxlength="100" value="${esc(n.filters.q)}" placeholder="搜索标题或内容">
            </div>
            <div class="field">
              <label for="filter-limit">每页</label>
              <select id="filter-limit">
                ${option('10', '10 条', n.limit)}
                ${option('20', '20 条', n.limit)}
                ${option('50', '50 条', n.limit)}
                ${option('100', '100 条', n.limit)}
              </select>
            </div>
            <div class="filter-actions">
              <button class="btn btn-primary" type="submit">筛选</button>
              <button class="btn btn-ghost" type="button" data-action="reset-filters">重置</button>
            </div>
          </div>
        </form>

        <div class="card table-card">
          <div class="card-header">
            <div>
              <h2>发送记录</h2>
              <p class="muted small">共 ${n.total} 条</p>
            </div>
            ${(() => {
              const exportParams = buildNotificationParams(false);
              const csvParams = new URLSearchParams(exportParams);
              csvParams.set('format', 'csv');
              const jsonParams = new URLSearchParams(exportParams);
              jsonParams.set('format', 'json');
              return `<div class="toolbar-actions">
                <a class="btn btn-ghost" href="/api/v1/notifications/export?${esc(csvParams.toString())}" download>导出 CSV</a>
                <a class="btn btn-ghost" href="/api/v1/notifications/export?${esc(jsonParams.toString())}" download>导出 JSON</a>
                <button class="btn btn-ghost" type="button" data-action="refresh-notifications" ${n.loading ? 'disabled' : ''}>刷新</button>
              </div>`;
            })()}
          </div>
          ${body}
        </div>
      </div>
    `;
  }

  function renderPagination(n) {
    const start = n.total === 0 ? 0 : n.offset + 1;
    const end = Math.min(n.offset + n.limit, n.total);
    return `
      <div class="pagination">
        <span class="muted small">第 ${start}-${end} 条，共 ${n.total} 条</span>
        <div class="pagination-actions">
          <button class="btn btn-sm btn-ghost" type="button" data-action="notifications-prev" ${n.offset <= 0 ? 'disabled' : ''}>上一页</button>
          <button class="btn btn-sm btn-ghost" type="button" data-action="notifications-next" ${n.offset + n.limit >= n.total ? 'disabled' : ''}>下一页</button>
        </div>
      </div>
    `;
  }

  function renderChannelsPage() {
    const tab = ['channels', 'senders', 'qqbot-accounts'].includes(state.channelTab)
      ? state.channelTab
      : 'channels';
    return `
      <div class="page-stack">
        <div class="tabs" role="tablist" aria-label="渠道管理分类">
          <button class="tab ${tab === 'channels' ? 'active' : ''}" type="button" role="tab" aria-selected="${tab === 'channels'}" data-action="switch-channel-tab" data-tab="channels">渠道</button>
          <button class="tab ${tab === 'senders' ? 'active' : ''}" type="button" role="tab" aria-selected="${tab === 'senders'}" data-action="switch-channel-tab" data-tab="senders">发信配置</button>
          <button class="tab ${tab === 'qqbot-accounts' ? 'active' : ''}" type="button" role="tab" aria-selected="${tab === 'qqbot-accounts'}" data-action="switch-channel-tab" data-tab="qqbot-accounts">机器人账号</button>
        </div>
        ${tab === 'senders' ? renderSendersPanel() : tab === 'qqbot-accounts' ? renderQQBotAccountsPanel() : renderChannelsPanel()}
      </div>
    `;
  }

  function renderChannelsPanel() {
    const enabled = state.channels.filter((c) => c.enabled).length;
    let body = '';

    if (state.channelsLoading && !state.channels.length) {
      body = renderLoading('正在加载渠道…');
    } else if (state.channelsError && !state.channels.length) {
      body = renderError(state.channelsError, 'refresh-channels');
    } else if (!state.channels.length) {
      body = renderEmpty('还没有渠道', '创建 Webhook、SMTP 邮件、IM 推送桥、Bark、QQ 机器人或日志渠道后即可发送通知。');
    } else {
      const rows = state.channels.map((channel) => `
        <tr>
          <td>
            <div class="cell-title">${esc(channel.name)}</div>
            <div class="cell-sub mono">${esc(truncate(channel.id, 18))}</div>
          </td>
          <td>${typeBadge(channel.type)}</td>
          <td>
            <div class="config-summary">${esc(summarizeChannelConfig(channel))}</div>
          </td>
          <td>
            <span class="badge ${channel.enabled ? 'badge-success' : 'badge-muted'}">${channel.enabled ? '已启用' : '已禁用'}</span>
          </td>
          <td class="nowrap">${esc(formatTime(channel.updated_at))}</td>
          <td class="cell-actions">
            <button class="btn btn-sm btn-ghost" type="button" data-action="toggle-channel" data-id="${esc(channel.id)}" ${state.channelsLoading ? 'disabled' : ''}>${channel.enabled ? '禁用' : '启用'}</button>
            <button class="btn btn-sm btn-ghost" type="button" data-action="edit-channel" data-id="${esc(channel.id)}" ${state.channelsLoading ? 'disabled' : ''}>编辑</button>
            <button class="btn btn-sm btn-danger-ghost" type="button" data-action="delete-channel" data-id="${esc(channel.id)}" ${state.channelsLoading ? 'disabled' : ''}>删除</button>
          </td>
        </tr>
      `).join('');

      body = `
        ${state.channelsError ? `<div class="inline-error table-error"><span>${esc(state.channelsError)}</span></div>` : ''}
        <div class="table-wrap">
          <table class="data-table">
            <thead>
              <tr>
                <th>名称</th>
                <th>类型</th>
                <th>配置摘要</th>
                <th>状态</th>
                <th>更新时间</th>
                <th></th>
              </tr>
            </thead>
            <tbody>${rows}</tbody>
          </table>
        </div>
      `;
    }

    return `
      <div class="toolbar">
        <div>
          <h2>渠道</h2>
          <p class="muted small">共 ${state.channels.length} 个渠道，${enabled} 个启用；邮件渠道通过“发信配置”复用 SMTP 发送端</p>
        </div>
        <div class="toolbar-actions">
          <button class="btn btn-ghost" type="button" data-action="refresh-channels" ${state.channelsLoading ? 'disabled' : ''}>刷新</button>
          <button class="btn btn-primary" type="button" data-action="new-channel">新建渠道</button>
        </div>
      </div>
      <div class="card table-card">${body}</div>
    `;
  }

  function renderSendersPanel() {
    const senders = state.senders || [];
    let body = '';
    if (state.channelsLoading && !senders.length) {
      body = renderLoading('正在加载发信配置…');
    } else if (state.channelsError && !senders.length) {
      body = renderError(state.channelsError, 'refresh-channels');
    } else if (!senders.length) {
      body = renderEmpty('还没有发信配置', '创建共享 SMTP 发信配置后，多个邮件渠道可以复用它向不同收件人发送。');
    } else {
      const rows = senders.map((sender) => {
        const used = state.channels.filter((channel) => {
          if (channel.type !== 'email') return false;
          return (channelConfigObject(channel).sender_id || '') === sender.id;
        }).length;
        return `
          <tr>
            <td>
              <div class="cell-title">${esc(sender.name)}</div>
              <div class="cell-sub mono">${esc(truncate(sender.id, 18))}</div>
            </td>
            <td><div class="config-summary">${esc(summarizeSenderConfig(sender))}</div></td>
            <td><span class="badge ${used ? 'badge-success' : 'badge-muted'}">${used} 个渠道</span></td>
            <td class="nowrap">${esc(formatTime(sender.updated_at))}</td>
            <td class="cell-actions">
              <button class="btn btn-sm btn-ghost" type="button" data-action="edit-sender" data-id="${esc(sender.id)}" ${state.channelsLoading ? 'disabled' : ''}>编辑</button>
              <button class="btn btn-sm btn-danger-ghost" type="button" data-action="delete-sender" data-id="${esc(sender.id)}" ${state.channelsLoading ? 'disabled' : ''}>删除</button>
            </td>
          </tr>
        `;
      }).join('');
      body = `
        ${state.channelsError ? `<div class="inline-error table-error"><span>${esc(state.channelsError)}</span></div>` : ''}
        <div class="table-wrap">
          <table class="data-table">
            <thead>
              <tr>
                <th>名称</th>
                <th>SMTP 发信摘要</th>
                <th>引用渠道</th>
                <th>更新时间</th>
                <th></th>
              </tr>
            </thead>
            <tbody>${rows}</tbody>
          </table>
        </div>
      `;
    }
    return `
      <div class="toolbar">
        <div>
          <h2>发信配置</h2>
          <p class="muted small">共享 SMTP 发送端，共 ${senders.length} 个；密码加密保存，修改后所有引用它的邮件渠道立即生效</p>
        </div>
        <div class="toolbar-actions">
          <button class="btn btn-ghost" type="button" data-action="refresh-channels" ${state.channelsLoading ? 'disabled' : ''}>刷新</button>
          <button class="btn btn-primary" type="button" data-action="new-sender">新建发信配置</button>
        </div>
      </div>
      <div class="card table-card">${body}</div>
    `;
  }

  function renderQQBotAccountsPanel() {
    const accounts = state.qqbotAccounts || [];
    let body = '';
    if (state.channelsLoading && !accounts.length) {
      body = renderLoading('正在加载机器人账号…');
    } else if (state.channelsError && !accounts.length) {
      body = renderError(state.channelsError, 'refresh-channels');
    } else if (!accounts.length) {
      body = renderEmpty('还没有机器人账号', '创建 QQ 官方机器人账号后，可在 qq_bot 渠道中复用它；AppSecret 加密保存且只写不显示。');
    } else {
      const rows = accounts.map((account) => `
        <tr>
          <td>
            <div class="cell-title">${esc(account.name)}</div>
            <div class="cell-sub mono">${esc(truncate(account.id, 18))}</div>
          </td>
          <td class="mono">${esc(account.app_id || '')}</td>
          <td class="mono">***</td>
          <td class="nowrap">${esc(formatTime(account.updated_at))}</td>
          <td class="cell-actions">
            <button class="btn btn-sm btn-ghost" type="button" data-action="edit-qqbot-account" data-id="${esc(account.id)}" ${state.channelsLoading ? 'disabled' : ''}>编辑</button>
            <button class="btn btn-sm btn-danger-ghost" type="button" data-action="delete-qqbot-account" data-id="${esc(account.id)}" ${state.channelsLoading ? 'disabled' : ''}>删除</button>
          </td>
        </tr>
      `).join('');
      body = `
        ${state.channelsError ? `<div class="inline-error table-error"><span>${esc(state.channelsError)}</span></div>` : ''}
        <div class="table-wrap">
          <table class="data-table">
            <thead>
              <tr>
                <th>名称</th>
                <th>AppID</th>
                <th>Client Secret</th>
                <th>更新时间</th>
                <th></th>
              </tr>
            </thead>
            <tbody>${rows}</tbody>
          </table>
        </div>
      `;
    }
    return `
      <div class="toolbar">
        <div>
          <h2>机器人账号</h2>
          <p class="muted small">共享 QQ 官方机器人凭证，共 ${accounts.length} 个；AppSecret 加密保存，只写不显示，被 qq_bot 渠道引用的账号不能删除</p>
        </div>
        <div class="toolbar-actions">
          <button class="btn btn-ghost" type="button" data-action="refresh-channels" ${state.channelsLoading ? 'disabled' : ''}>刷新</button>
          <button class="btn btn-primary" type="button" data-action="new-qqbot-account">新建机器人账号</button>
        </div>
      </div>
      <div class="card table-card">${body}</div>
    `;
  }

  function renderApplicationRoutesPanel(app, routes) {
    const rows = routes.map((route) => `
      <tr>
        <td>
          <div class="cell-title">${esc(route.name)}</div>
          <div class="cell-sub mono">${esc(truncate(route.id, 18))}</div>
        </td>
        <td><span class="badge ${route.enabled ? 'badge-success' : 'badge-muted'}">${route.enabled ? '已启用' : '已禁用'}</span></td>
        <td><div class="config-summary">${esc(summarizeRouteChannels(route))}</div></td>
        <td class="nowrap">${esc(formatTime(route.updated_at))}</td>
        <td class="cell-actions">
          <button class="btn btn-sm btn-ghost" type="button" data-action="edit-route" data-id="${esc(route.id)}" ${state.applicationsLoading ? 'disabled' : ''}>编辑</button>
        </td>
      </tr>
    `).join('');
    return `
      <div class="app-routes-panel">
        <div class="app-routes-panel-head">
          <div>
            <div class="cell-title">任务路由</div>
            <div class="muted small">共 ${routes.length} 个任务路由；发送密钥必须绑定所属应用的路由，路由只可禁用，不可删除。</div>
          </div>
          <button class="btn btn-sm btn-ghost" type="button" data-action="new-application-route" data-id="${esc(app.id)}" ${state.applicationsLoading ? 'disabled' : ''}>新建路由</button>
        </div>
        ${routes.length
          ? `<div class="table-wrap app-routes-table">
              <table class="data-table">
                <thead>
                  <tr>
                    <th>路由名称</th>
                    <th>状态</th>
                    <th>渠道绑定</th>
                    <th>更新时间</th>
                    <th></th>
                  </tr>
                </thead>
                <tbody>${rows}</tbody>
              </table>
            </div>`
          : '<div class="empty-inline">该应用下还没有任务路由。请先创建任务路由，再新建或绑定发送密钥。</div>'}
      </div>
    `;
  }

  function renderApplicationKeysPanel(app, keys) {
    const appEnabled = app.enabled !== false;
    const rows = keys.map((key) => {
      const lastUsed = key.last_used_at
        ? `${formatTime(key.last_used_at)} · ${Number(key.use_count) || 0} 次`
        : '从未使用';
      const routeCell = key.route_id
        ? `<div class="cell-title">${esc(key.route_name || key.route_id)}</div>${key.route_name ? '' : '<div class="cell-sub">路由不可用</div>'}`
        : '<span class="badge badge-expired">未绑定路由</span><div class="cell-sub">旧密钥需调整路由后才能使用</div>';
      return `
      <tr>
        <td>
          <div class="cell-title">${esc(key.name)}</div>
          <div class="cell-sub mono">${esc(truncate(key.id, 18))}</div>
        </td>
        <td><code class="key-hint">${esc(key.key_hint || '—')}</code></td>
        <td>${routeCell}</td>
        <td class="nowrap">${expiryBadge(key.expires_at)}</td>
        <td class="nowrap">${esc(lastUsed)}</td>
        <td class="nowrap">${esc(formatTime(key.created_at))}</td>
        <td class="cell-actions">
          <button class="btn btn-sm btn-ghost" type="button" data-action="edit-send-key-route" data-id="${esc(key.id)}" ${state.applicationsLoading ? 'disabled' : ''}>调整路由</button>
          <button class="btn btn-sm btn-ghost" type="button" data-action="rotate-send-key" data-id="${esc(key.id)}" ${state.applicationsLoading || !appEnabled ? 'disabled' : ''}>轮换</button>
          <button class="btn btn-sm btn-danger-ghost" type="button" data-action="delete-send-key" data-id="${esc(key.id)}" ${state.applicationsLoading ? 'disabled' : ''}>删除</button>
        </td>
      </tr>
    `;
    }).join('');
    return `
      <div class="app-keys-panel">
        <div class="app-keys-panel-head">
          <div>
            <div class="cell-title">发送密钥</div>
            <div class="muted small">共 ${keys.length} 个发送密钥；同一应用内名称唯一，创建和轮换时必须选择所属任务路由，轮换时先创建新密钥、切换调用方后再删除旧密钥。</div>
          </div>
        </div>
        ${keys.length
          ? `<div class="table-wrap app-keys-table">
              <table class="data-table">
                <thead>
                  <tr>
                    <th>名称</th>
                    <th>密钥提示</th>
                    <th>所属路由</th>
                    <th>有效期</th>
                    <th>最近使用</th>
                    <th>创建时间</th>
                    <th></th>
                  </tr>
                </thead>
                <tbody>${rows}</tbody>
              </table>
            </div>`
          : '<div class="empty-inline">该应用下还没有发送密钥。</div>'}
      </div>
    `;
  }

  function renderApplicationsPage() {
    const applications = state.applications || [];
    let body = '';
    if (state.applicationsLoading && !applications.length) {
      body = renderLoading('正在加载应用…');
    } else if (state.applicationsError && !applications.length) {
      body = renderError(state.applicationsError, 'refresh-applications');
    } else if (!applications.length) {
      body = renderEmpty('还没有应用', '创建应用后，可在应用下创建和轮换多个发送密钥，历史通知会归属于应用。');
    } else {
      const rows = applications.map((app) => {
        const appEnabled = app.enabled !== false;
        const appRoutes = (state.routes || []).filter((route) => route.application_id === app.id);
        const appKeys = (state.sendKeys || []).filter((key) => key.application_id === app.id);
        const keyCount = appKeys.length;
        const routeCount = appRoutes.length;
        const expanded = Boolean(state.expandedApplications && state.expandedApplications[app.id]);
        const appRow = `
          <tr>
            <td>
              <div class="cell-title">${esc(app.name)} <span class="badge ${appEnabled ? 'badge-success' : 'badge-muted'}">${appEnabled ? '已启用' : '已禁用'}</span></div>
              <div class="cell-sub mono">${esc(truncate(app.id, 18))}</div>
            </td>
            <td><span class="mono">${esc(app.id)}</span></td>
            <td>${routeCount}</td>
            <td>${keyCount}</td>
            <td class="nowrap">${esc(formatTime(app.created_at))}</td>
            <td class="nowrap">${esc(formatTime(app.updated_at))}</td>
            <td class="cell-actions">
              <button class="btn btn-sm btn-ghost" type="button" data-action="toggle-application-keys" data-id="${esc(app.id)}" aria-expanded="${expanded}">${expanded ? '收起路由与密钥' : '查看路由与密钥'}（${routeCount} 路由 / ${keyCount} 密钥）${expanded ? ' ▴' : ' ▾'}</button>
              <button class="btn btn-sm btn-ghost" type="button" data-action="new-application-route" data-id="${esc(app.id)}" ${state.applicationsLoading ? 'disabled' : ''}>新建路由</button>
              <button class="btn btn-sm btn-ghost" type="button" data-action="new-application-key" data-id="${esc(app.id)}" ${state.applicationsLoading || !appEnabled ? 'disabled' : ''}>新建密钥</button>
              <button class="btn btn-sm btn-ghost" type="button" data-action="rename-application" data-id="${esc(app.id)}" ${state.applicationsLoading ? 'disabled' : ''}>重命名</button>
              <button class="btn btn-sm ${appEnabled ? 'btn-danger-ghost' : 'btn-ghost'}" type="button" data-action="toggle-application" data-id="${esc(app.id)}" ${state.applicationsLoading ? 'disabled' : ''}>${appEnabled ? '禁用' : '启用'}</button>
            </td>
          </tr>
        `;
        if (!expanded) return appRow;
        return appRow + `
          <tr class="app-keys-row">
            <td colspan="7">
              <div class="app-expanded-stack">
                ${renderApplicationRoutesPanel(app, appRoutes)}
                ${renderApplicationKeysPanel(app, appKeys)}
              </div>
            </td>
          </tr>
        `;
      }).join('');
      body = `
        ${state.applicationsError ? `<div class="inline-error table-error"><span>${esc(state.applicationsError)}</span></div>` : ''}
        <div class="table-wrap">
          <table class="data-table">
            <thead>
              <tr>
                <th>名称</th>
                <th>ID</th>
                <th>路由数</th>
                <th>密钥数</th>
                <th>创建时间</th>
                <th>更新时间</th>
                <th></th>
              </tr>
            </thead>
            <tbody>${rows}</tbody>
          </table>
        </div>
      `;
    }
    return `
      <div class="page-stack">
        <div class="toolbar">
          <div>
            <h2>应用</h2>
            <p class="muted small">共 ${applications.length} 个应用；展开应用行可管理任务路由与发送密钥，密钥必须绑定所属应用的任务路由。</p>
          </div>
          <div class="toolbar-actions">
            <button class="btn btn-ghost" type="button" data-action="refresh-applications" ${state.applicationsLoading ? 'disabled' : ''}>刷新</button>
            <button class="btn btn-primary" type="button" data-action="new-application">新建应用</button>
          </div>
        </div>
        <div class="card table-card">${body}</div>
      </div>
    `;
  }

  function renderAdminKeysPage() {
    const keys = state.adminKeys || [];
    let body = '';
    if (state.adminKeysLoading && !keys.length) {
      body = renderLoading('正在加载管理员密钥…');
    } else if (state.adminKeysError && !keys.length) {
      body = renderError(state.adminKeysError, 'refresh-admin-keys');
    } else if (!keys.length) {
      body = renderEmpty('还没有管理员密钥', '管理员密钥默认关闭；如需通过 API 管理渠道、发送密钥或查询记录，可在此创建。完整密钥只在创建时显示一次。');
    } else {
      const rows = keys.map((key) => `
        <tr>
          <td>
            <div class="cell-title">${esc(key.name)}</div>
            <div class="cell-sub mono">${esc(truncate(key.id, 18))}</div>
          </td>
          <td><code class="key-hint">${esc(key.key_hint || '—')}</code></td>
          <td class="nowrap">${expiryBadge(key.expires_at)}</td>
          <td class="nowrap">${esc(formatTime(key.created_at))}</td>
          <td class="cell-actions">
            <button class="btn btn-sm btn-danger-ghost" type="button" data-action="delete-admin-key" data-id="${esc(key.id)}" ${state.adminKeysLoading ? 'disabled' : ''}>删除</button>
          </td>
        </tr>
      `).join('');
      body = `
        ${state.adminKeysError ? `<div class="inline-error table-error"><span>${esc(state.adminKeysError)}</span></div>` : ''}
        <div class="table-wrap">
          <table class="data-table">
            <thead>
              <tr>
                <th>名称</th>
                <th>密钥提示</th>
                <th>有效期</th>
                <th>创建时间</th>
                <th></th>
              </tr>
            </thead>
            <tbody>${rows}</tbody>
          </table>
        </div>
      `;
    }

    return `
      <div class="page-stack">
        <div class="toolbar">
          <div>
            <h2>管理员密钥</h2>
            <p class="muted small">共 ${keys.length} 个管理员 API 密钥；默认关闭，仅在需要程序化管理时创建。完整密钥仅在创建时显示一次，服务端只保存 SHA-256 摘要。</p>
          </div>
          <div class="toolbar-actions">
            <button class="btn btn-ghost" type="button" data-action="refresh-admin-keys" ${state.adminKeysLoading ? 'disabled' : ''}>刷新</button>
            <button class="btn btn-primary" type="button" data-action="new-admin-key" ${state.adminKeysLoading ? 'disabled' : ''}>新建管理员密钥</button>
          </div>
        </div>
        <div class="card table-card">${body}</div>
      </div>
    `;
  }

  function renderLoading(message) {
    return `<div class="state-box"><div class="spinner" aria-hidden="true"></div><p>${esc(message)}</p></div>`;
  }

  function renderError(message, action) {
    return `
      <div class="state-box state-error">
        <p>${esc(message)}</p>
        ${action ? `<button class="btn btn-sm btn-ghost" type="button" data-action="${esc(action)}">重试</button>` : ''}
      </div>
    `;
  }

  function renderEmpty(title, description) {
    return `
      <div class="state-box">
        <div class="empty-mark" aria-hidden="true">∅</div>
        <p class="empty-title">${esc(title)}</p>
        <p class="muted small">${esc(description)}</p>
      </div>
    `;
  }

  // ---------------------------------------------------------------------------
  // Rendering: modals
  // ---------------------------------------------------------------------------

  function renderModal() {
    const root = byId('modal-root');
    if (!root) return;
    let html = '';
    if (state.authenticated && !state.mustChangePassword) {
      if (state.detail.id !== null) {
        html = renderDetailModal();
      } else if (state.applicationEditor) {
        html = renderApplicationEditorModal();
      } else if (state.routeEditor) {
        html = renderRouteEditorModal();
      } else if (state.channelEditor) {
        html = renderChannelEditorModal();
      } else if (state.qqbotAccountEditor) {
        html = renderQQBotAccountEditorModal();
      } else if (state.senderEditor) {
        html = renderSenderEditorModal();
      } else if (state.sendKeyEditor) {
        html = state.sendKeyEditor.mode === 'rebind'
          ? renderSendKeyRouteEditorModal()
          : renderSendKeyEditorModal();
      } else if (state.newSendKey) {
        html = renderNewSendKeyModal();
      } else if (state.adminKeyEditor) {
        html = renderAdminKeyEditorModal();
      } else if (state.newAdminKey) {
        html = renderNewAdminKeyModal();
      }
    }
    root.innerHTML = html;
    document.body.classList.toggle('modal-open', Boolean(html));
  }

  function renderDeliveryItem(delivery, includeConfig) {
    const finished = delivery.finished_at ? formatTime(delivery.finished_at) : '';
    const error = delivery.error
      ? `<div class="delivery-error">${esc(delivery.error)}</div>`
      : '';
    const skip = delivery.skip_reason
      ? `<div class="delivery-skip">跳过原因：${esc(SKIP_REASON_LABELS[delivery.skip_reason] || delivery.skip_reason)}</div>`
      : '';
    const config = includeConfig && delivery.channel_config
      ? `<details class="config-details"><summary>渠道配置快照</summary><pre class="code-block">${esc(prettyJSON(delivery.channel_config))}</pre></details>`
      : '';
    const attempts = Array.isArray(delivery.attempts) ? delivery.attempts : [];
    const attemptItems = attempts.map((attempt) => `
      <div class="attempt-item">
        <div class="attempt-head">
          <span>第 ${esc(attempt.attempt)} 次</span>
          ${statusBadge(attempt.status)}
        </div>
        <div class="muted small">开始：${esc(formatTime(attempt.started_at))}${attempt.finished_at ? ' · 结束：' + esc(formatTime(attempt.finished_at)) : ''}</div>
        ${attempt.error ? `<div class="delivery-error">${esc(attempt.error)}</div>` : ''}
      </div>
    `).join('');
    const attemptsHtml = attempts.length
      ? `<details class="attempt-details" ${delivery.status === 'failed' ? 'open' : ''}>
          <summary>尝试记录（${attempts.length}）</summary>
          <div class="attempt-list">${attemptItems}</div>
        </details>`
      : '';
    return `
      <div class="delivery-item">
        <div class="delivery-head">
          <div>
            <div class="delivery-name">${delivery.position ? `#${esc(delivery.position)} ` : ''}${esc(delivery.channel_name || '未知渠道')}</div>
            <div class="muted small">${esc(CHANNEL_TYPE_LABELS[delivery.channel_type] || delivery.channel_type || '')}${finished ? ' · ' + esc(finished) : ''}</div>
          </div>
          ${statusBadge(delivery.status)}
        </div>
        ${error}
        ${skip}
        ${attemptsHtml}
        ${config}
      </div>
    `;
  }

  function renderDetailModal() {
    const detail = state.detail;
    let body = '';
    if (detail.loading) {
      body = renderLoading('正在加载通知详情…');
    } else if (detail.error) {
      body = renderError(detail.error);
    } else if (detail.data) {
      body = renderNotificationDetail(detail.data);
    }
    return `
      <div class="modal-backdrop">
        <div class="modal-card modal-wide" role="dialog" aria-modal="true" aria-labelledby="detail-modal-title">
          <div class="modal-header">
            <h2 id="detail-modal-title">通知详情</h2>
            <button class="icon-btn" type="button" data-action="close-modal" aria-label="关闭">×</button>
          </div>
          <div class="modal-body">${body}</div>
        </div>
      </div>
    `;
  }

  function renderNotificationDetail(notification) {
    const deliveries = Array.isArray(notification.deliveries) ? notification.deliveries : [];
    const failedCount = deliveries.filter((delivery) => delivery.status === 'failed').length;
    const hasSuccess = deliveries.some((delivery) => delivery.status === 'success');
    const canRetry = failedCount > 0 && !(notification.delivery_mode === 'failover' && hasSuccess);
    return `
      <div class="detail-head">
        <div>
          <div class="eyebrow">${severityBadge(notification.severity)} ${statusBadge(notification.status)}</div>
          <h3>${esc(notification.title)}</h3>
          <div class="meta-row">
            <span class="meta-item"><span class="meta-label">ID</span><code>${esc(notification.id)}</code></span>
            ${notification.application_id || notification.application_name ? `<span class="meta-item"><span class="meta-label">应用</span>${esc(notification.application_name || notification.application_id)}${notification.application_id && notification.application_name ? ` <code>${esc(notification.application_id)}</code>` : ''}</span>` : ''}
            ${notification.route_id || notification.route_name ? `<span class="meta-item"><span class="meta-label">任务路由</span>${esc(notification.route_name || notification.route_id)}${notification.route_id && notification.route_name ? ` <code>${esc(notification.route_id)}</code>` : ''}</span>` : ''}
            ${notification.delivery_mode ? `<span class="meta-item"><span class="meta-label">投递模式</span>${esc(DELIVERY_MODE_LABELS[notification.delivery_mode] || notification.delivery_mode)}</span>` : ''}
            <span class="meta-item"><span class="meta-label">创建</span>${esc(formatTime(notification.created_at))}</span>
            ${notification.finished_at ? `<span class="meta-item"><span class="meta-label">完成</span>${esc(formatTime(notification.finished_at))}</span>` : ''}
          </div>
        </div>
        <div class="detail-head-actions">
          ${canRetry ? `<button class="btn btn-sm btn-primary" type="button" data-action="retry-notification" data-id="${esc(notification.id)}">重试失败渠道（${failedCount}）</button>` : ''}
          <button class="btn btn-sm btn-danger-ghost" type="button" data-action="delete-notification" data-id="${esc(notification.id)}">删除通知</button>
        </div>
      </div>
      <div class="detail-section">
        <h4>内容</h4>
        <pre class="content-pre">${esc(notification.content)}</pre>
      </div>
      <div class="detail-section">
        <h4>Metadata</h4>
        <pre class="code-block">${esc(prettyJSON(notification.metadata))}</pre>
      </div>
      <div class="detail-section">
        <h4>投递记录（${deliveries.length}）</h4>
        ${deliveries.length
          ? `<div class="delivery-list">${deliveries.map((delivery) => renderDeliveryItem(delivery, true)).join('')}</div>`
          : '<p class="muted">没有投递记录。</p>'}
      </div>
    `;
  }

  function renderChannelEditorModal() {
    const editor = state.channelEditor;
    const isEdit = editor.mode === 'edit';
    const channel = editor.channel || {};
    const type = isEdit ? channel.type : editor.type;
    return `
      <div class="modal-backdrop">
        <div class="modal-card" role="dialog" aria-modal="true" aria-labelledby="channel-modal-title">
          <div class="modal-header">
            <h2 id="channel-modal-title">${isEdit ? '编辑渠道' : '新建渠道'}</h2>
            <button class="icon-btn" type="button" data-action="close-modal" aria-label="关闭">×</button>
          </div>
          <form data-form="channel" class="modal-body form-stack" novalidate>
            <div class="field">
              <label for="channel-name">名称</label>
              <input id="channel-name" type="text" maxlength="100" value="${esc(channel.name || '')}" placeholder="例如：ops-webhook" required>
            </div>
            <div class="form-row">
              <div class="field">
                <label for="channel-type">类型</label>
                <select id="channel-type" ${isEdit ? 'disabled' : ''}>
                  ${option('webhook', 'Webhook', type)}
                  ${option('email', 'SMTP 邮件', type)}
                  ${option('log', '本地日志', type)}
                  ${option('im_push_bridge', 'IM 推送桥', type)}
                  ${option('bark', 'Bark', type)}
                  ${option('qq_bot', 'QQ 机器人', type)}
                </select>
                ${isEdit ? '<p class="hint">渠道类型创建后不可修改。</p>' : ''}
              </div>
              <div class="field checkbox-field align-end">
                <label class="checkbox-label"><input id="channel-enabled" type="checkbox" ${channel.enabled !== false ? 'checked' : ''}> 启用该渠道</label>
              </div>
            </div>
            <div id="channel-config-fields">${renderChannelConfigFields(type, channelConfigObject(channel), isEdit)}</div>
            <div class="form-error" id="channel-error" ${editor.error ? '' : 'hidden'}>${esc(editor.error)}</div>
            <div class="form-actions">
              <button class="btn btn-ghost" type="button" data-action="close-modal">取消</button>
              <button class="btn btn-primary" type="submit">${isEdit ? '保存修改' : '创建渠道'}</button>
            </div>
          </form>
        </div>
      </div>
    `;
  }

  function renderQQBotBindPanel(editor) {
    const buttonLabel = editor.bindStarting
      ? '创建中…'
      : (editor.bindSessionId || editor.bindStatus === 'succeeded' ? '重新扫码' : '扫码绑定机器人');
    let statusHtml = '';
    if (editor.bindStatus === 'pending') {
      statusHtml = `
        <div id="qqbot-bind-status" class="qqbot-bind-pending">
          <img id="qqbot-bind-qr" class="qqbot-bind-qr" src="${esc(editor.bindQrUrl)}" alt="QQ 机器人绑定二维码">
          <p class="hint">请使用手机 QQ 扫描二维码并选择机器人确认授权；二维码会自动刷新。扫码成功后请在电脑上点击保存，机器人将短暂上线以完成手机端连接。</p>
        </div>
      `;
    } else if (editor.bindStatus === 'succeeded') {
      statusHtml = `<div id="qqbot-bind-status" class="notice">扫码绑定成功，已识别 AppID <code>${esc(editor.bindAppId)}</code>；点击保存即可完成账号绑定，机器人会短暂上线以完成手机端连接。</div>`;
    } else if (editor.bindStatus === 'starting') {
      statusHtml = '<div id="qqbot-bind-status" class="notice">正在生成绑定二维码…</div>';
    } else if (editor.bindStatus === 'expired' || editor.bindStatus === 'failed') {
      statusHtml = `<div id="qqbot-bind-status" class="form-error">${esc(editor.bindError || '扫码绑定失败')}</div>`;
    }
    return `
      <div class="qqbot-bind-panel">
        <div class="qqbot-bind-head">
          <div>
            <div class="cell-title">扫码绑定机器人</div>
            <p class="hint">通过手机 QQ 扫码授权并创建机器人；完成后直接保存，无需填写 Client Secret。</p>
          </div>
          <button class="btn btn-sm btn-secondary" type="button" data-action="start-qqbot-bind" ${editor.bindStarting ? 'disabled' : ''}>${esc(buttonLabel)}</button>
        </div>
        ${statusHtml}
      </div>
    `;
  }

  function renderQQBotAccountEditorModal() {
    const editor = state.qqbotAccountEditor;
    const isEdit = editor.mode === 'edit';
    const account = editor.account || {};
    const bindSucceeded = editor.bindStatus === 'succeeded';
    const draftName = editor.draftName !== undefined ? editor.draftName : (account.name || '');
    const draftAppId = editor.draftAppId !== undefined ? editor.draftAppId : (account.app_id || '');
    const appIdValue = bindSucceeded ? editor.bindAppId : draftAppId;
    const appIdDisabled = isEdit || bindSucceeded;
    return `
      <div class="modal-backdrop">
        <div class="modal-card" role="dialog" aria-modal="true" aria-labelledby="qqbot-account-modal-title">
          <div class="modal-header">
            <h2 id="qqbot-account-modal-title">${isEdit ? '编辑机器人账号' : '新建机器人账号'}</h2>
            <button class="icon-btn" type="button" data-action="close-modal" aria-label="关闭">×</button>
          </div>
          <form data-form="qqbot-account" class="modal-body form-stack" novalidate>
            <div class="field">
              <label for="qqbot-account-name">名称</label>
              <input id="qqbot-account-name" type="text" maxlength="100" value="${esc(draftName)}" placeholder="例如：运维通知机器人" required>
            </div>
            ${renderQQBotBindPanel(editor)}
            <p class="hint">也可以不扫码，直接在下方手动填写 AppID 和 Client Secret。</p>
            <div class="field">
              <label for="qqbot-account-app-id">AppID</label>
              <input id="qqbot-account-app-id" type="text" maxlength="64" inputmode="numeric" value="${esc(appIdValue)}" placeholder="QQ 开放平台机器人 AppID" ${appIdDisabled ? 'disabled' : 'required'}>
              <p class="hint">${isEdit ? 'AppID 创建后不可修改；更换 AppID 请新建机器人账号。' : (bindSucceeded ? 'AppID 来自扫码绑定结果。' : '填写 QQ 开放平台机器人的 AppID，或使用上方扫码绑定。')}</p>
            </div>
            <div class="field">
              <label for="qqbot-account-secret">Client Secret</label>
              <input id="qqbot-account-secret" type="password" value="" autocomplete="new-password" placeholder="${bindSucceeded ? '扫码成功后将使用绑定凭证' : (isEdit ? '留空保留原密钥' : 'QQ 开放平台机器人 AppSecret')}" ${isEdit || bindSucceeded ? '' : 'required'} ${bindSucceeded ? 'disabled' : ''}>
              <p class="hint">${bindSucceeded ? '已获取绑定凭证，提交时将一次性保存并销毁临时会话。' : (isEdit ? '密钥只写不显示，留空或回传 *** 会保留原密钥；输入新值会替换。' : '密钥加密保存，创建后列表和接口只显示 ***。')}</p>
            </div>
            <div class="form-error" id="qqbot-account-error" ${editor.error ? '' : 'hidden'}>${esc(editor.error)}</div>
            <div class="form-actions">
              <button class="btn btn-ghost" type="button" data-action="close-modal">取消</button>
              <button class="btn btn-primary" type="submit">${isEdit ? '保存修改' : '创建机器人账号'}</button>
            </div>
          </form>
        </div>
      </div>
    `;
  }

  function renderSenderEditorModal() {
    const editor = state.senderEditor;
    const isEdit = editor.mode === 'edit';
    const sender = editor.sender || {};
    const cfg = channelConfigObject(sender);
    const hasPassword = Boolean(cfg.password);
    const passwordHint = isEdit && hasPassword
      ? '已设置密码，留空或保持 *** 会保留原密码；输入新值会替换。清空用户名会同时清除认证信息。'
      : '用户名和密码必须同时设置；无认证时可都留空。';
    return `
      <div class="modal-backdrop">
        <div class="modal-card" role="dialog" aria-modal="true" aria-labelledby="sender-modal-title">
          <div class="modal-header">
            <h2 id="sender-modal-title">${isEdit ? '编辑发信配置' : '新建发信配置'}</h2>
            <button class="icon-btn" type="button" data-action="close-modal" aria-label="关闭">×</button>
          </div>
          <form data-form="sender" class="modal-body form-stack" novalidate>
            <div class="field">
              <label for="sender-name">名称</label>
              <input id="sender-name" type="text" maxlength="100" value="${esc(sender.name || '')}" placeholder="例如：163 发件配置" required>
            </div>
            <div class="form-row">
              <div class="field">
                <label for="sender-host">SMTP 主机</label>
                <input id="sender-host" type="text" value="${esc(cfg.host || '')}" placeholder="smtp.163.com" required>
              </div>
              <div class="field">
                <label for="sender-port">端口</label>
                <input id="sender-port" type="number" min="1" max="65535" value="${esc(cfg.port || 587)}">
              </div>
            </div>
            <div class="form-row">
              <div class="field">
                <label for="sender-tls">TLS 模式</label>
                <select id="sender-tls">
                  ${TLS_MODES.map((mode) => option(mode.value, mode.label, cfg.tls_mode || 'starttls')).join('')}
                </select>
              </div>
              <div class="field">
                <label for="sender-username">用户名（可选）</label>
                <input id="sender-username" type="text" value="${esc(cfg.username || '')}" autocomplete="off">
              </div>
            </div>
            <div class="field">
              <label for="sender-password">密码（可选）</label>
              <input id="sender-password" type="password" value="" autocomplete="new-password" placeholder="${isEdit && hasPassword ? '留空保留原密码' : '无认证可留空'}">
              <p class="hint">${esc(passwordHint)}</p>
            </div>
            <div class="field">
              <label for="sender-from">发件人</label>
              <input id="sender-from" type="text" value="${esc(cfg.from || '')}" placeholder="notify@example.com" required>
            </div>
            <div class="form-error" id="sender-error" ${editor.error ? '' : 'hidden'}>${esc(editor.error)}</div>
            <div class="form-actions">
              <button class="btn btn-ghost" type="button" data-action="close-modal">取消</button>
              <button class="btn btn-primary" type="submit">${isEdit ? '保存修改' : '创建发信配置'}</button>
            </div>
          </form>
        </div>
      </div>
    `;
  }

  function renderApplicationEditorModal() {
    const editor = state.applicationEditor;
    const isEdit = editor.mode === 'edit';
    const application = editor.application || {};
    return `
      <div class="modal-backdrop">
        <div class="modal-card" role="dialog" aria-modal="true" aria-labelledby="application-modal-title">
          <div class="modal-header">
            <h2 id="application-modal-title">${isEdit ? '重命名应用' : '新建应用'}</h2>
            <button class="icon-btn" type="button" data-action="close-modal" aria-label="关闭">×</button>
          </div>
          <form data-form="application" class="modal-body form-stack" novalidate>
            <div class="field">
              <label for="application-name">名称</label>
              <input id="application-name" type="text" maxlength="100" value="${esc(application.name || '')}" placeholder="例如：支付系统" required>
              <p class="hint">应用是稳定的调用方标识；同一应用下可创建多个发送密钥用于轮换，应用创建后不可删除。</p>
            </div>
            <div class="form-error" id="application-error" ${editor.error ? '' : 'hidden'}>${esc(editor.error)}</div>
            <div class="form-actions">
              <button class="btn btn-ghost" type="button" data-action="close-modal">取消</button>
              <button class="btn btn-primary" type="submit">${isEdit ? '保存修改' : '创建应用'}</button>
            </div>
          </form>
        </div>
      </div>
    `;
  }

  function renderRouteEditorModal() {
    const editor = state.routeEditor;
    const isEdit = editor.mode === 'edit';
    const channels = state.channels || [];
    const bindings = editor.channels || [];
    const deliveryMode = editor.deliveryMode === 'failover' ? 'failover' : 'broadcast';
    const failover = deliveryMode === 'failover';
    const channelOptions = (selectedId) => channels.length
      ? channels.map((channel) => {
          const label = `${channel.name}${channel.enabled ? '' : '（已禁用）'}`;
          return option(channel.id, label, selectedId);
        }).join('')
      : option('', '暂无可用渠道', '');
    const rows = bindings.map((binding, index) => `
      <div class="route-binding-row" data-route-binding>
        <div class="field">
          <label for="route-channel-${index}">渠道</label>
          <select id="route-channel-${index}" class="route-binding-channel" name="route-channel" ${channels.length ? '' : 'disabled'}>
            ${option('', '请选择渠道', binding.channel_id || '')}
            ${channelOptions(binding.channel_id)}
          </select>
        </div>
        <div class="field">
          <label for="route-min-severity-${index}">最低级别</label>
          <select id="route-min-severity-${index}" class="route-binding-severity" name="route-min-severity">
            ${['info', 'warning', 'critical'].map((value) => option(value, SEVERITY_LABELS[value] || value, binding.min_severity || 'info')).join('')}
          </select>
        </div>
        <div class="route-binding-row-actions">
          ${failover ? `
            <span class="route-binding-position" title="投递顺序">${index + 1}</span>
            <button class="btn btn-sm btn-ghost" type="button" data-action="move-route-binding-up" aria-label="上移" ${index === 0 ? 'disabled' : ''}>↑</button>
            <button class="btn btn-sm btn-ghost" type="button" data-action="move-route-binding-down" aria-label="下移" ${index === bindings.length - 1 ? 'disabled' : ''}>↓</button>
          ` : ''}
          <button class="btn btn-sm btn-danger-ghost route-binding-remove" type="button" data-action="remove-route-binding" ${bindings.length <= 1 ? 'disabled' : ''}>移除</button>
        </div>
      </div>
    `).join('');
    const disabled = channels.length === 0;
    return `
      <div class="modal-backdrop">
        <div class="modal-card modal-wide" role="dialog" aria-modal="true" aria-labelledby="route-modal-title">
          <div class="modal-header">
            <h2 id="route-modal-title">${isEdit ? '编辑任务路由' : '新建任务路由'}</h2>
            <button class="icon-btn" type="button" data-action="close-modal" aria-label="关闭">×</button>
          </div>
          <form data-form="route" class="modal-body form-stack" novalidate>
            <div class="field">
              <label>所属应用</label>
              <div class="cell-title">${esc(editor.applicationName || '—')}</div>
            </div>
            <div class="form-row">
              <div class="field">
                <label for="route-name">路由名称</label>
                <input id="route-name" type="text" maxlength="100" value="${esc(editor.draftName || '')}" placeholder="例如：支付成功通知" required>
                <p class="hint">同一应用内路由名称唯一；路由用于描述一个业务任务的消息投递策略。</p>
              </div>
              <div class="field checkbox-field align-end">
                <label class="checkbox-label"><input id="route-enabled" type="checkbox" ${editor.draftEnabled !== false ? 'checked' : ''}> 启用该路由</label>
              </div>
            </div>
            <div class="field">
              <label for="route-delivery-mode">投递模式</label>
              <select id="route-delivery-mode">
                ${option('broadcast', '全部投递（按最低级别筛选后全部发送）', deliveryMode)}
                ${option('failover', '顺序故障转移（按顺序发送，首个成功即停止）', deliveryMode)}
              </select>
              <p class="hint">${failover ? '按下方顺序依次尝试渠道；失败或跳过会继续下一个，首个成功后其余渠道不再发送。' : '按通知严重级别与各渠道最低级别比较，符合条件的所有渠道都会被投递。'}</p>
            </div>
            <div class="field">
              <label>渠道绑定（至少一项，重复渠道需先移除）</label>
              ${disabled ? '<div class="notice">还没有可用渠道，请先前往渠道管理创建渠道，再配置任务路由。</div>' : ''}
              <div id="route-bindings" class="route-bindings">${rows}</div>
              <div class="route-binding-actions">
                <button class="btn btn-sm btn-ghost" type="button" data-action="add-route-binding" ${disabled ? 'disabled' : ''}>添加渠道绑定</button>
                <span class="muted small">${failover ? '使用 ↑ / ↓ 调整顺序；低于最低级别、渠道禁用或不可用时记录为已跳过并继续尝试下一渠道。' : '投递时按通知严重级别与渠道最低级别比较；低于最低级别、渠道禁用或不可用时记录为已跳过。'}</span>
              </div>
            </div>
            <div class="form-error" id="route-error" ${editor.error ? '' : 'hidden'}>${esc(editor.error)}</div>
            <div class="form-actions">
              <button class="btn btn-ghost" type="button" data-action="close-modal">取消</button>
              <button class="btn btn-primary" type="submit" ${disabled ? 'disabled' : ''}>${isEdit ? '保存修改' : '创建任务路由'}</button>
            </div>
          </form>
        </div>
      </div>
    `;
  }

  function renderSendKeyEditorModal() {
    const editor = state.sendKeyEditor;
    const application = (state.applications || []).find((app) => app.id === editor.applicationId) || null;
    const routes = (state.routes || []).filter((route) => route.application_id === editor.applicationId);
    const routeOptions = routes.length
      ? `<option value="">请选择任务路由</option>${routes.map((route) => option(route.id, routeOptionLabel(route), editor.routeId || '')).join('')}`
      : '<option value="">该应用暂无任务路由</option>';
    const isRotation = Boolean(editor.sourceKeyName);
    const noRoutes = routes.length === 0;
    return `
      <div class="modal-backdrop">
        <div class="modal-card modal-wide" role="dialog" aria-modal="true" aria-labelledby="send-key-modal-title">
          <div class="modal-header">
            <h2 id="send-key-modal-title">${isRotation ? '轮换发送密钥' : '新建发送密钥'}</h2>
            <button class="icon-btn" type="button" data-action="close-modal" aria-label="关闭">×</button>
          </div>
          <form data-form="send-key" class="modal-body form-stack" novalidate>
            <div class="field">
              <label>所属应用</label>
              <div class="cell-title">${esc(application ? application.name : '—')}</div>
              <p class="hint">发送密钥将归属此应用；同一应用内名称唯一，可用于多密钥轮换。</p>
            </div>
            ${isRotation ? `<div class="notice">正在轮换密钥「${esc(editor.sourceKeyName)}」：已带入原密钥的任务路由。旧密钥不会自动删除，请先切换调用方，再在创建结果中删除旧密钥。</div>` : ''}
            ${noRoutes ? `<div class="notice notice-error">该应用下还没有任务路由，请先关闭此窗口并在应用下创建任务路由，再新建发送密钥。</div>` : ''}
            <div class="field">
              <label for="send-key-route">任务路由</label>
              <select id="send-key-route" required ${noRoutes ? 'disabled' : ''}>
                ${routeOptions}
              </select>
              <p class="hint">发送密钥的渠道与最低级别完全由绑定的任务路由决定；发送通知时不能指定渠道。</p>
            </div>
            <div class="field">
              <label for="send-key-name">名称</label>
              <input id="send-key-name" type="text" maxlength="100" placeholder="${esc(isRotation ? editor.sourceKeyName + '-rotated' : '例如：primary')}" required>
              <p class="hint">同一应用内名称唯一，不能重复。</p>
            </div>
            <div class="field">
              <label for="send-key-expires-days">有效期（天）</label>
              <input id="send-key-expires-days" type="number" min="1" max="36500" step="1" inputmode="numeric" placeholder="留空表示永不过期">
              <p class="hint">填写正整数表示从创建时起多少天后过期；留空表示永不过期。到期后该密钥请求返回 401，密钥记录仍保留供管理员查看或删除。</p>
            </div>
            <div class="form-error" id="send-key-error" ${editor.error ? '' : 'hidden'}>${esc(editor.error)}</div>
            <div class="form-actions">
              <button class="btn btn-ghost" type="button" data-action="close-modal">取消</button>
              <button class="btn btn-primary" type="submit" ${noRoutes ? 'disabled' : ''}>创建发送密钥</button>
            </div>
          </form>
        </div>
      </div>
    `;
  }

  function renderSendKeyRouteEditorModal() {
    const editor = state.sendKeyEditor;
    const application = (state.applications || []).find((app) => app.id === editor.applicationId) || null;
    const routes = (state.routes || []).filter((route) => route.application_id === editor.applicationId);
    const noRoutes = routes.length === 0;
    return `
      <div class="modal-backdrop">
        <div class="modal-card" role="dialog" aria-modal="true" aria-labelledby="send-key-route-modal-title">
          <div class="modal-header">
            <h2 id="send-key-route-modal-title">调整发送密钥路由</h2>
            <button class="icon-btn" type="button" data-action="close-modal" aria-label="关闭">×</button>
          </div>
          <form data-form="send-key-route" class="modal-body form-stack" novalidate>
            <div class="field">
              <label>所属应用</label>
              <div class="cell-title">${esc(application ? application.name : '—')}</div>
            </div>
            <div class="field">
              <label>发送密钥</label>
              <div class="cell-title">${esc(editor.keyName || '—')}</div>
            </div>
            ${noRoutes ? `<div class="notice notice-error">该应用下还没有任务路由，请先创建任务路由再调整密钥绑定。</div>` : ''}
            <div class="field">
              <label for="send-key-route-id">任务路由</label>
              <select id="send-key-route-id" required ${noRoutes ? 'disabled' : ''}>
                <option value="">请选择任务路由</option>
                ${routes.map((route) => option(route.id, routeOptionLabel(route), editor.routeId || '')).join('')}
              </select>
              <p class="hint">调整后该发送密钥立即改用新任务路由的渠道与最低级别；历史通知归属保持不变。</p>
            </div>
            <div class="form-error" id="send-key-route-error" ${editor.error ? '' : 'hidden'}>${esc(editor.error)}</div>
            <div class="form-actions">
              <button class="btn btn-ghost" type="button" data-action="close-modal">取消</button>
              <button class="btn btn-primary" type="submit" ${noRoutes ? 'disabled' : ''}>保存路由</button>
            </div>
          </form>
        </div>
      </div>
    `;
  }

  function renderNewSendKeyModal() {
    const created = state.newSendKey;
    return `
      <div class="modal-backdrop">
        <div class="modal-card modal-wide" role="dialog" aria-modal="true" aria-labelledby="new-send-key-title">
          <div class="modal-header">
            <h2 id="new-send-key-title">发送密钥已创建</h2>
            <button class="icon-btn" type="button" data-action="close-modal" aria-label="关闭">×</button>
          </div>
          <div class="modal-body form-stack">
            <div class="notice">请立即复制并妥善保存此密钥。关闭此窗口后，将无法再次查看完整密钥；服务端只保存其 SHA-256 摘要。</div>
            ${created.rotateFromName ? `<div class="notice">${created.rotateFromDeleted ? `旧密钥「${esc(created.rotateFromName)}」已删除。` : `新密钥已创建；旧密钥「${esc(created.rotateFromName)}」仍然有效。请先切换调用方，再删除旧密钥。`}</div>` : ''}
            <div class="field">
              <label>名称</label>
              <div class="cell-title">${esc(created.name)}</div>
            </div>
            <div class="field">
              <label>所属应用</label>
              <div class="cell-title">${esc(created.application_name || '—')}</div>
            </div>
            <div class="field">
              <label>任务路由</label>
              <div class="cell-title">${esc(created.route_name || created.route_id || '未绑定路由')}</div>
            </div>
            <div class="field">
              <label>发送密钥</label>
              <pre class="code-block key-secret">${esc(created.api_key)}</pre>
              <p class="hint">投递渠道由任务路由「${esc(created.route_name || created.route_id || '—')}」决定 · 有效期：${created.expires_at ? esc(formatTime(created.expires_at)) : '永不过期'}</p>
            </div>
            <div class="form-actions">
              ${created.rotateFromId && !created.rotateFromDeleted ? `<button class="btn btn-danger-ghost" type="button" data-action="delete-rotated-source-key" data-id="${esc(created.rotateFromId)}">删除旧密钥</button>` : ''}
              <button class="btn btn-ghost" type="button" data-action="close-modal">我已保存，关闭</button>
              <button class="btn btn-primary" type="button" data-action="copy-send-key">复制密钥</button>
            </div>
          </div>
        </div>
      </div>
    `;
  }

  function renderAdminKeyEditorModal() {
    const editor = state.adminKeyEditor;
    return `
      <div class="modal-backdrop">
        <div class="modal-card" role="dialog" aria-modal="true" aria-labelledby="admin-key-modal-title">
          <div class="modal-header">
            <h2 id="admin-key-modal-title">新建管理员密钥</h2>
            <button class="icon-btn" type="button" data-action="close-modal" aria-label="关闭">×</button>
          </div>
          <form data-form="admin-key" class="modal-body form-stack" novalidate>
            <div class="notice">管理员密钥可以访问全部管理接口（渠道、发信配置、发送密钥、管理员密钥、通知记录和指标）。请仅在确实需要程序化管理时创建，并妥善保管。</div>
            <div class="field">
              <label for="admin-key-name">名称</label>
              <input id="admin-key-name" type="text" maxlength="100" placeholder="例如：部署脚本" required>
              <p class="hint">用于识别调用方；名称唯一，不能重复。</p>
            </div>
            <div class="field">
              <label for="admin-key-expires-days">有效期（天）</label>
              <input id="admin-key-expires-days" type="number" min="1" max="36500" step="1" inputmode="numeric" placeholder="留空表示永不过期">
              <p class="hint">填写正整数表示从创建时起多少天后过期；留空表示永不过期。到期后该密钥请求返回 401，密钥记录仍保留供管理员查看或删除。</p>
            </div>
            <div class="form-error" id="admin-key-error" ${editor.error ? '' : 'hidden'}>${esc(editor.error)}</div>
            <div class="form-actions">
              <button class="btn btn-ghost" type="button" data-action="close-modal">取消</button>
              <button class="btn btn-primary" type="submit">创建管理员密钥</button>
            </div>
          </form>
        </div>
      </div>
    `;
  }

  function renderNewAdminKeyModal() {
    const created = state.newAdminKey;
    return `
      <div class="modal-backdrop">
        <div class="modal-card modal-wide" role="dialog" aria-modal="true" aria-labelledby="new-admin-key-title">
          <div class="modal-header">
            <h2 id="new-admin-key-title">管理员密钥已创建</h2>
            <button class="icon-btn" type="button" data-action="close-modal" aria-label="关闭">×</button>
          </div>
          <div class="modal-body form-stack">
            <div class="notice">请立即复制并妥善保存此密钥。关闭此窗口后，将无法再次查看完整密钥；服务端只保存其 SHA-256 摘要。该密钥拥有完整管理权限，请勿分发给普通业务系统。</div>
            <div class="field">
              <label>名称</label>
              <div class="cell-title">${esc(created.name)}</div>
            </div>
            <div class="field">
              <label>管理员密钥</label>
              <pre class="code-block key-secret">${esc(created.api_key)}</pre>
              <p class="hint">有效期：${created.expires_at ? esc(formatTime(created.expires_at)) : '永不过期'}</p>
            </div>
            <div class="form-actions">
              <button class="btn btn-ghost" type="button" data-action="close-modal">我已保存，关闭</button>
              <button class="btn btn-primary" type="button" data-action="copy-admin-key">复制密钥</button>
            </div>
          </div>
        </div>
      </div>
    `;
  }

  function renderQQBotTargetHelper(editor) {
    if (editor.qqbotTargetsError) {
      return `<div class="form-error">${esc(editor.qqbotTargetsError)}</div>`;
    }
    const data = editor.qqbotTargets;
    if (!data) {
      return '<p class="hint">点击「获取最近目标 ID」加载机器人最近收到的目标。请先在群内 @机器人或私聊机器人发送一条消息，目标仅在内存保留 10 分钟。</p>';
    }
    const groups = Array.isArray(data.groups) ? data.groups : [];
    const c2c = Array.isArray(data.c2c) ? data.c2c : [];
    if (!groups.length && !c2c.length) {
      return '<p class="hint">暂未捕获到目标 ID，请先在群内 @机器人或私聊机器人发送消息后重新刷新。</p>';
    }
    const candidate = (targetType, item) => `
      <button class="btn btn-sm btn-ghost qqbot-target-candidate" type="button" data-action="select-qqbot-target" data-target-type="${esc(targetType)}" data-target-id="${esc(item.id)}">
        <span class="badge badge-muted">${targetType === 'group' ? '群聊' : '单聊'}</span>
        <code>${esc(item.id)}</code>
        <span class="muted small">${esc(formatTime(item.last_seen_at))}</span>
      </button>
    `;
    return `
      <div class="qqbot-target-list">
        ${groups.map((item) => candidate('group', item)).join('')}
        ${c2c.map((item) => candidate('c2c', item)).join('')}
      </div>
    `;
  }

  function renderQQBotStatusHelper(editor) {
    if (editor.qqbotStatusError) {
      return `<div class="form-error">${esc(editor.qqbotStatusError)}</div>`;
    }
    const status = editor.qqbotStatus;
    if (!status) return '';
    const lastError = status.last_error ? ` · 最近错误：${esc(status.last_error)}` : '';
    return `<div class="notice qqbot-status-box">连接状态：${esc(status.state || 'unknown')}${lastError}</div>`;
  }

  function renderChannelConfigFields(type, config, isEdit) {
    const cfg = config || {};
    if (type === 'email') {
      const selected = cfg.sender_id || '';
      const senderOptions = (state.senders || [])
        .map((sender) => option(sender.id, sender.name, selected))
        .join('');
      return `
        <div class="field">
          <label for="channel-email-sender">发信配置</label>
          <select id="channel-email-sender" required>
            <option value="">请选择发信配置</option>
            ${senderOptions}
          </select>
          <p class="hint">SMTP 主机、账号和密码由共享发信配置维护；修改发信配置会对所有引用它的邮件渠道生效。${(state.senders || []).length ? '' : '还没有发信配置，请先到「渠道管理 → 发信配置」创建。'}</p>
        </div>
        <div class="field">
          <label for="channel-email-to">收件人（逗号或换行分隔）</label>
          <textarea id="channel-email-to" rows="2" placeholder="ops@example.com" required>${esc(Array.isArray(cfg.to) ? cfg.to.join(', ') : '')}</textarea>
          <p class="hint">一个邮件渠道允许填写多个收件人；需要分别统计时，可拆分为多个邮件渠道分别选择同一发信配置。</p>
        </div>
      `;
    }

    if (type === 'log') {
      return `
        <div class="field">
          <label for="channel-log-level">日志级别</label>
          <select id="channel-log-level">
            ${LOG_LEVELS.map((level) => option(level, level, cfg.level || 'info')).join('')}
          </select>
          <p class="hint">渠道级别不能低于应用日志级别，否则投递会失败。</p>
        </div>
      `;
    }

    if (type === 'im_push_bridge') {
      const hasSecret = Boolean(cfg.secret);
      return `
        <div class="field">
          <label for="channel-im-push-url">推送桥发送端点 URL</label>
          <input id="channel-im-push-url" type="url" value="${esc(cfg.url || '')}" placeholder="http://127.0.0.1:3179/api/dsh-im-push/send" required>
          <p class="hint">填写完整的 <code>/send</code> 端点（如 <code>http://127.0.0.1:3179/api/dsh-im-push/send</code>）。默认只允许公网目标；本机或内网桥需要由管理员在服务端配置 NOTIFY_WEBHOOK_ALLOWED_HOSTS 白名单。</p>
        </div>
        <div class="field">
          <label for="channel-im-push-alias">目标别名 alias（推荐，可选）</label>
          <input id="channel-im-push-alias" type="text" maxlength="256" value="${esc(cfg.alias || '')}" placeholder="wechat-pf">
          <p class="hint">在 DSH Plugins 的 <code>im-push-bridge</code> 配置中维护别名；通常只填 alias 即可指定目标会话，留空时由上游在唯一会话下自动选择。</p>
        </div>
        <details id="channel-im-push-advanced" class="advanced-fields"${cfg.target || cfg.bot ? ' open' : ''}>
          <summary>高级覆盖：target / bot（通常无需填写）</summary>
          <div class="form-row">
            <div class="field">
              <label for="channel-im-push-target">目标会话 target（可选）</label>
              <input id="channel-im-push-target" type="text" maxlength="256" value="${esc(cfg.target || '')}" placeholder="tgt_xxx 或 botId/tgt_xxx">
              <p class="hint">仅需覆盖 alias 中的 target 或未配置别名时填写；留空则不发送。</p>
            </div>
            <div class="field">
              <label for="channel-im-push-bot">机器人 bot（可选）</label>
              <input id="channel-im-push-bot" type="text" maxlength="256" value="${esc(cfg.bot || '')}" placeholder="wechat-pf">
              <p class="hint">仅需覆盖 alias 中的 botId，或用于同名 target 去歧义；留空则不发送。</p>
            </div>
          </div>
        </details>
        <div class="form-row">
          <div class="field">
            <label for="channel-im-push-secret">推送密钥</label>
            <input id="channel-im-push-secret" type="password" value="" autocomplete="new-password" placeholder="${isEdit && hasSecret ? '留空保留原密钥' : '至少 16 个字符'}" ${isEdit ? '' : 'required'}>
            <p class="hint">${isEdit && hasSecret ? '密钥只写不显示，留空会保留原密钥；输入新值会替换。' : '通过 x-push-secret 请求头发送，长度至少 16 个字符。'}</p>
          </div>
          <div class="field">
            <label for="channel-im-push-timeout">超时（秒）</label>
            <input id="channel-im-push-timeout" type="number" min="1" max="120" value="${esc(cfg.timeout_seconds || 10)}">
          </div>
        </div>
        <p class="hint">投递内容为纯文本「标题 + 换行 + 正文」，最多 4000 个字符；超过限制会投递失败，不会自动截断。</p>
      `;
    }

    if (type === 'qq_bot') {
      const accounts = state.qqbotAccounts || [];
      const selected = cfg.account_id || '';
      const accountOptions = accounts
        .map((account) => option(account.id, `${account.name} (${account.app_id})`, selected))
        .join('');
      return `
        <div class="field">
          <label for="channel-qqbot-account">机器人账号</label>
          <select id="channel-qqbot-account" required>
            <option value="">请选择机器人账号</option>
            ${accountOptions}
          </select>
          <p class="hint">机器人凭证由「机器人账号」标签统一管理；${accounts.length ? '修改账号密钥后引用它的 qq_bot 渠道会使用新密钥。' : '还没有机器人账号，请先到「渠道管理 → 机器人账号」创建。'}</p>
        </div>
        <div class="form-row">
          <div class="field">
            <label for="channel-qqbot-target-type">目标类型</label>
            <select id="channel-qqbot-target-type">
              ${option('group', '群聊（group）', cfg.target_type || 'group')}
              ${option('c2c', '单聊（c2c）', cfg.target_type || 'group')}
            </select>
          </div>
          <div class="field">
            <label for="channel-qqbot-target-id">目标 ID</label>
            <input id="channel-qqbot-target-id" type="text" maxlength="256" value="${esc(cfg.target_id || '')}" placeholder="group_openid 或 user_openid" required>
          </div>
        </div>
        <p class="hint">目标 ID 与机器人 AppID 及环境绑定；更换机器人账号或切换沙箱后需要重新获取目标 ID。</p>
        ${isEdit ? `
          <div class="qqbot-target-helper">
            <div class="qqbot-target-helper-actions">
              <button class="btn btn-sm btn-ghost" type="button" data-action="load-qqbot-targets">获取最近目标 ID</button>
              <button class="btn btn-sm btn-ghost" type="button" data-action="load-qqbot-status">刷新连接状态</button>
            </div>
            <div id="qqbot-target-helper">${renderQQBotTargetHelper(state.channelEditor || {})}</div>
            <div id="qqbot-status-helper">${renderQQBotStatusHelper(state.channelEditor || {})}</div>
          </div>
        ` : '<p class="hint">保存渠道后可在编辑时获取最近目标 ID 和连接状态。</p>'}
        <div class="form-row">
          <div class="field checkbox-field">
            <label class="checkbox-label"><input id="channel-qqbot-sandbox" type="checkbox" ${cfg.sandbox ? 'checked' : ''}> 使用沙箱环境（sandbox）</label>
          </div>
          <div class="field">
            <label for="channel-qqbot-timeout">超时（秒）</label>
            <input id="channel-qqbot-timeout" type="number" min="1" max="120" value="${esc(cfg.timeout_seconds || 10)}">
          </div>
        </div>
        <p class="hint">投递内容为纯文本「标题 + 换行 + 正文」，最多 5000 个字符；超过限制会投递失败，不会自动截断。</p>
      `;
    }

    if (type === 'bark') {
      const hasDeviceKey = Boolean(cfg.device_key);
      const level = cfg.level || 'active';
      return `
        <div class="field">
          <label for="channel-bark-url">Bark 服务地址</label>
          <input id="channel-bark-url" type="url" value="${esc(cfg.url || '')}" placeholder="https://bark.example.com" required>
          <p class="hint">填写 Bark 服务器地址，可省略或包含 <code>/push</code> 路径；默认只允许公网目标，内网地址需要服务端配置 NOTIFY_WEBHOOK_ALLOWED_HOSTS 白名单。</p>
        </div>
        <div class="form-row">
          <div class="field">
            <label for="channel-bark-group">通知分组 group</label>
            <input id="channel-bark-group" type="text" maxlength="256" value="${esc(cfg.group || 'notify-hub')}" placeholder="notify-hub">
            <p class="hint">用于 iOS 通知分组，留空默认使用 notify-hub。</p>
          </div>
          <div class="field">
            <label for="channel-bark-level">通知级别 level</label>
            <select id="channel-bark-level">
              ${option('active', 'active（默认，正常提醒）', level)}
              ${option('passive', 'passive（静默通知）', level)}
              ${option('timeSensitive', 'timeSensitive（时效性通知）', level)}
              ${option('critical', 'critical（重要警告）', level)}
            </select>
            <p class="hint">critical 需要 iOS 重要警告权限。</p>
          </div>
        </div>
        <div class="form-row">
          <div class="field">
            <label for="channel-bark-device-key">设备密钥 device_key</label>
            <input id="channel-bark-device-key" type="password" value="" autocomplete="new-password" placeholder="${isEdit && hasDeviceKey ? '留空保留原密钥' : 'Bark App 中的设备推送密钥'}" ${isEdit ? '' : 'required'}>
            <p class="hint">${isEdit && hasDeviceKey ? '密钥只写不显示，留空会保留原密钥；输入新值会替换。' : '密钥只写保存，不会在列表或详情中回显。'}</p>
          </div>
          <div class="field">
            <label for="channel-bark-timeout">超时（秒）</label>
            <input id="channel-bark-timeout" type="number" min="1" max="120" value="${esc(cfg.timeout_seconds || 10)}">
          </div>
        </div>
        <p class="hint">通知标题和正文会作为 Bark 推送的 title 和 body 发送；group 和 level 随请求发送到 Bark。</p>
      `;
    }

    const headers = cfg.headers && typeof cfg.headers === 'object' && !Array.isArray(cfg.headers) ? cfg.headers : {};
    return `
      <div class="field">
        <label for="channel-webhook-url">Webhook URL</label>
        <input id="channel-webhook-url" type="url" value="${esc(cfg.url || '')}" placeholder="https://example.com/hooks/notify" required>
        <p class="hint">默认只允许公网目标；内网地址需要服务端配置 NOTIFY_WEBHOOK_ALLOWED_HOSTS 白名单。</p>
      </div>
      <div class="form-row">
        <div class="field">
          <label for="channel-webhook-method">HTTP 方法</label>
          <select id="channel-webhook-method">
            ${option('POST', 'POST', cfg.method || 'POST')}
            ${option('PUT', 'PUT', cfg.method || 'POST')}
            ${option('PATCH', 'PATCH', cfg.method || 'POST')}
          </select>
        </div>
        <div class="field">
          <label for="channel-webhook-timeout">超时（秒）</label>
          <input id="channel-webhook-timeout" type="number" min="1" max="120" value="${esc(cfg.timeout_seconds || 10)}">
        </div>
      </div>
      <div class="field checkbox-field">
        <label class="checkbox-label"><input id="channel-webhook-follow" type="checkbox" ${cfg.follow_redirects ? 'checked' : ''}> 跟随同一主机重定向</label>
        <p class="hint">默认关闭；开启后只允许同主机、同 scheme 的 3xx 重定向。</p>
      </div>
      <div class="field">
        <label for="channel-webhook-headers">自定义 Headers（JSON 对象）</label>
        <textarea id="channel-webhook-headers" rows="3" placeholder='{"Authorization":"Bearer token"}'>${esc(JSON.stringify(headers, null, 2))}</textarea>
        <p class="hint">值为 *** 表示保留现有 Header 值；删除某个键会移除对应 Header。</p>
      </div>
    `;
  }

  // ---------------------------------------------------------------------------
  // Form data readers and submit handlers
  // ---------------------------------------------------------------------------

  function readSendForm(form) {
    const title = valueOf('send-title').trim();
    if (!title) throw new Error('请填写通知标题');
    const content = valueOf('send-content');
    if (!content.trim()) throw new Error('请填写通知内容');
    const severity = valueOf('send-severity') || 'info';

    let metadata;
    const metadataRaw = valueOf('send-metadata').trim();
    if (metadataRaw) {
      try {
        metadata = JSON.parse(metadataRaw);
      } catch (err) {
        throw new Error('Metadata 必须是合法的 JSON 对象');
      }
      if (!metadata || typeof metadata !== 'object' || Array.isArray(metadata)) {
        throw new Error('Metadata 必须是 JSON 对象');
      }
    }

    const channels = Array.from(form.querySelectorAll('input[name="send-channel"]:checked')).map((input) => input.value);
    if (!channels.length) {
      throw new Error('请至少选择一个目标渠道');
    }

    const idempotencyKey = valueOf('send-idempotency').trim();
    const body = { title, content, severity, channels };
    if (metadata !== undefined) body.metadata = metadata;
    return {
      body,
      headers: idempotencyKey ? { 'Idempotency-Key': idempotencyKey } : {},
    };
  }

  function readChannelConfig(type, existingChannel) {
    if (type === 'webhook') {
      const url = valueOf('channel-webhook-url').trim();
      if (!url) throw new Error('请填写 Webhook URL');
      const rawHeaders = valueOf('channel-webhook-headers').trim();
      let headers = {};
      if (rawHeaders) {
        try {
          headers = JSON.parse(rawHeaders);
        } catch (err) {
          throw new Error('自定义 Headers 必须是合法的 JSON 对象');
        }
        if (!headers || typeof headers !== 'object' || Array.isArray(headers)) {
          throw new Error('自定义 Headers 必须是 JSON 对象');
        }
        Object.keys(headers).forEach((name) => {
          if (typeof headers[name] !== 'string') {
            throw new Error(`Header ${name} 的值必须是字符串`);
          }
        });
      }
      const timeoutRaw = valueOf('channel-webhook-timeout').trim();
      const timeout = timeoutRaw ? Number(timeoutRaw) : 10;
      if (!Number.isInteger(timeout) || timeout < 1 || timeout > 120) {
        throw new Error('Webhook 超时必须是 1-120 的整数');
      }
      return {
        url,
        method: valueOf('channel-webhook-method') || 'POST',
        timeout_seconds: timeout,
        follow_redirects: isChecked('channel-webhook-follow'),
        headers,
      };
    }

    if (type === 'email') {
      const senderId = valueOf('channel-email-sender').trim();
      if (!senderId) throw new Error('请选择发信配置');
      const to = splitList(valueOf('channel-email-to'));
      if (!to.length) throw new Error('请至少填写一个收件人');
      return { sender_id: senderId, to };
    }

    if (type === 'log') {
      return { level: valueOf('channel-log-level') || 'info' };
    }

    if (type === 'im_push_bridge') {
      const url = valueOf('channel-im-push-url').trim();
      if (!url) throw new Error('请填写推送桥发送端点 URL');
      const existingConfig = existingChannel ? channelConfigObject(existingChannel) : {};
      const secret = valueOf('channel-im-push-secret');
      if (!secret.trim() && !existingConfig.secret) {
        throw new Error('请填写推送密钥');
      }
      const timeoutRaw = valueOf('channel-im-push-timeout').trim();
      const timeout = timeoutRaw ? Number(timeoutRaw) : 10;
      if (!Number.isInteger(timeout) || timeout < 1 || timeout > 120) {
        throw new Error('IM 推送桥超时必须是 1-120 的整数');
      }
      const alias = valueOf('channel-im-push-alias').trim();
      const target = valueOf('channel-im-push-target').trim();
      const bot = valueOf('channel-im-push-bot').trim();
      const config = { url, timeout_seconds: timeout };
      if (secret) config.secret = secret;
      if (alias) config.alias = alias;
      if (target) config.target = target;
      if (bot) config.bot = bot;
      return config;
    }

    if (type === 'qq_bot') {
      const accountId = valueOf('channel-qqbot-account').trim();
      if (!accountId) throw new Error('请选择机器人账号');
      const targetType = valueOf('channel-qqbot-target-type') || 'group';
      if (!['group', 'c2c'].includes(targetType)) throw new Error('请选择群聊或单聊目标类型');
      const targetId = valueOf('channel-qqbot-target-id').trim();
      if (!targetId) throw new Error('请填写目标 ID');
      if ([...targetId].length > 256) throw new Error('QQ 机器人目标 ID 最多 256 个字符');
      if (/[\u0000-\u001f\u007f]/.test(targetId)) throw new Error('QQ 机器人目标 ID 不能包含控制字符');
      const timeoutRaw = valueOf('channel-qqbot-timeout').trim();
      const timeout = timeoutRaw ? Number(timeoutRaw) : 10;
      if (!Number.isInteger(timeout) || timeout < 1 || timeout > 120) {
        throw new Error('QQ 机器人超时必须是 1-120 的整数');
      }
      return {
        account_id: accountId,
        target_type: targetType,
        target_id: targetId,
        sandbox: isChecked('channel-qqbot-sandbox'),
        timeout_seconds: timeout,
      };
    }

    if (type === 'bark') {
      const url = valueOf('channel-bark-url').trim();
      if (!url) throw new Error('请填写 Bark 服务地址');
      const timeoutRaw = valueOf('channel-bark-timeout').trim();
      const timeout = timeoutRaw ? Number(timeoutRaw) : 10;
      if (!Number.isInteger(timeout) || timeout < 1 || timeout > 120) {
        throw new Error('Bark 超时必须是 1-120 的整数');
      }
      const existingConfig = existingChannel ? channelConfigObject(existingChannel) : {};
      const hasExistingKey = Boolean(existingConfig.device_key);
      const deviceKey = valueOf('channel-bark-device-key').trim();
      if (!hasExistingKey && (!deviceKey || deviceKey === '***')) {
        throw new Error('请填写 Bark 设备密钥');
      }
      const group = valueOf('channel-bark-group').trim() || 'notify-hub';
      if ([...group].length > 256) throw new Error('Bark 通知分组最多 256 个字符');
      if (/[\u0000-\u001f\u007f]/.test(group)) throw new Error('Bark 通知分组不能包含控制字符');
      const level = valueOf('channel-bark-level') || 'active';
      const config = { url, group, level, timeout_seconds: timeout };
      if (deviceKey && deviceKey !== '***') config.device_key = deviceKey;
      return config;
    }
    throw new Error('不支持的渠道类型');
  }

  function readSenderConfig(existingSender) {
    const host = valueOf('sender-host').trim();
    if (!host) throw new Error('请填写 SMTP 主机');
    const portRaw = valueOf('sender-port').trim();
    const port = portRaw ? Number(portRaw) : 587;
    if (!Number.isInteger(port) || port < 1 || port > 65535) {
      throw new Error('SMTP 端口必须是 1-65535 的整数');
    }
    const username = valueOf('sender-username').trim();
    const passwordInput = valueOf('sender-password');
    const from = valueOf('sender-from').trim();
    if (!from) throw new Error('请填写发件人');

    const config = {
      host,
      port,
      tls_mode: valueOf('sender-tls') || 'starttls',
      username,
      from,
    };
    const existingHasPassword = Boolean(existingSender && channelConfigObject(existingSender).password);
    if (passwordInput) {
      config.password = passwordInput;
    } else if (!username) {
      if (existingHasPassword) config.password = '';
    } else if (existingHasPassword) {
      // Omit password so the server preserves the existing value.
    } else {
      throw new Error('填写了用户名时必须填写密码');
    }
    return config;
  }

  async function handleSenderSubmit(form) {
    const editor = state.senderEditor;
    if (!editor) return;
    const name = valueOf('sender-name').trim();
    if (!name) {
      showFormError('sender-error', '请输入发信配置名称');
      return;
    }
    let config;
    try {
      config = readSenderConfig(editor.mode === 'edit' ? editor.sender : null);
    } catch (err) {
      showFormError('sender-error', err.message);
      return;
    }
    const button = form.querySelector('button[type="submit"]');
    setButtonLoading(button, true, editor.mode === 'edit' ? '保存中…' : '创建中…');
    showFormError('sender-error', '');
    try {
      if (editor.mode === 'edit') {
        await apiRequest('/senders/' + encodeURIComponent(editor.sender.id), {
          method: 'PATCH',
          body: { name, config },
        });
      } else {
        await apiRequest('/senders', { method: 'POST', body: { name, config } });
      }
      const wasEdit = editor.mode === 'edit';
      state.senderEditor = null;
      renderModal();
      showToast(wasEdit ? '发信配置已更新' : '发信配置已创建', 'success');
      await loadChannels();
    } catch (err) {
      setButtonLoading(button, false);
      if (handleUnauthorized(err)) return;
      showFormError('sender-error', err.message);
      showToast(err.message, 'error');
    }
  }

  async function deleteSender(button) {
    const sender = state.senders.find((item) => item.id === button.dataset.id);
    if (!sender) return;
    if (!window.confirm(`确定删除发信配置「${sender.name}」吗？被渠道引用的发信配置无法删除。`)) return;
    setButtonLoading(button, true, '删除中…');
    try {
      await apiRequest('/senders/' + encodeURIComponent(sender.id), { method: 'DELETE' });
      showToast('发信配置已删除', 'success');
      await loadChannels();
    } catch (err) {
      setButtonLoading(button, false);
      if (handleUnauthorized(err)) return;
      showToast(err.message, 'error');
      render();
    }
  }

  function stopQQBotBindPolling() {
    qqbotBindPollSeq += 1;
    if (qqbotBindPollTimer !== null) {
      window.clearTimeout(qqbotBindPollTimer);
      qqbotBindPollTimer = null;
    }
  }

  function clearQQBotBindFields(editor) {
    if (!editor) return;
    editor.bindSessionId = '';
    editor.bindQrUrl = '';
    editor.bindStatus = '';
    editor.bindAppId = '';
    editor.bindExpiresAt = '';
    editor.bindError = '';
    editor.bindStarting = false;
  }

  function cancelQQBotBindSession(editor, options) {
    if (!editor) return;
    const opts = options || {};
    const sessionId = editor.bindSessionId;
    stopQQBotBindPolling();
    clearQQBotBindFields(editor);
    if (sessionId && !opts.skipRemote) {
      apiRequest('/qqbot/bind-sessions/' + encodeURIComponent(sessionId), { method: 'DELETE' }).catch(() => {});
    }
  }

  function cancelActiveQQBotBindSession() {
    if (state.qqbotAccountEditor) {
      cancelQQBotBindSession(state.qqbotAccountEditor);
    } else {
      stopQQBotBindPolling();
    }
  }

  function syncQQBotAccountDraft() {
    const editor = state.qqbotAccountEditor;
    if (!editor) return;
    const nameInput = byId('qqbot-account-name');
    if (nameInput) editor.draftName = nameInput.value;
    const appIdInput = byId('qqbot-account-app-id');
    if (appIdInput && !appIdInput.disabled) editor.draftAppId = appIdInput.value;
  }

  function scheduleQQBotBindPoll(editor, seq) {
    if (qqbotBindPollTimer !== null) window.clearTimeout(qqbotBindPollTimer);
    qqbotBindPollTimer = window.setTimeout(() => {
      qqbotBindPollTimer = null;
      pollQQBotBind(editor, seq);
    }, 1500);
  }

  async function pollQQBotBind(editor, seq) {
    if (
      seq !== qqbotBindPollSeq ||
      state.qqbotAccountEditor !== editor ||
      editor.bindStatus !== 'pending' ||
      !editor.bindSessionId
    ) return;
    const sessionId = editor.bindSessionId;
    try {
      const result = await apiRequest('/qqbot/bind-sessions/' + encodeURIComponent(sessionId));
      if (
        seq !== qqbotBindPollSeq ||
        state.qqbotAccountEditor !== editor ||
        editor.bindStatus !== 'pending'
      ) return;
      if (result.status === 'pending') {
        if (result.qr_svg_url && result.qr_svg_url !== editor.bindQrUrl) {
          editor.bindQrUrl = result.qr_svg_url;
          const qrImage = byId('qqbot-bind-qr');
          if (qrImage) qrImage.src = result.qr_svg_url;
        }
        scheduleQQBotBindPoll(editor, seq);
        return;
      }
      if (result.status === 'succeeded') {
        editor.bindStatus = 'succeeded';
        editor.bindAppId = result.app_id || '';
        editor.bindError = '';
        renderModal();
        return;
      }
      if (result.status === 'failed') {
        editor.bindStatus = 'failed';
        editor.bindError = result.error || '扫码绑定失败';
        editor.bindSessionId = '';
        editor.bindQrUrl = '';
        apiRequest('/qqbot/bind-sessions/' + encodeURIComponent(sessionId), { method: 'DELETE' }).catch(() => {});
        renderModal();
        return;
      }
      scheduleQQBotBindPoll(editor, seq);
    } catch (err) {
      if (
        seq !== qqbotBindPollSeq ||
        state.qqbotAccountEditor !== editor
      ) return;
      if (handleUnauthorized(err)) return;
      editor.bindSessionId = '';
      editor.bindQrUrl = '';
      apiRequest('/qqbot/bind-sessions/' + encodeURIComponent(sessionId), { method: 'DELETE' }).catch(() => {});
      if (err.status === 404 || err.status === 410 || err.code === 'bind_session_expired') {
        editor.bindStatus = 'expired';
        editor.bindError = '二维码或绑定会话已过期，请重新扫码';
      } else {
        editor.bindStatus = 'failed';
        editor.bindError = err.message || '扫码绑定状态查询失败';
      }
      renderModal();
    }
  }

  async function startQQBotBind() {
    const editor = state.qqbotAccountEditor;
    if (!editor || editor.bindStarting) return;
    syncQQBotAccountDraft();
    cancelQQBotBindSession(editor);
    const seq = qqbotBindPollSeq;
    editor.bindStarting = true;
    editor.bindStatus = 'starting';
    editor.bindError = '';
    renderModal();
    try {
      const created = await apiRequest('/qqbot/bind-sessions', { method: 'POST' });
      if (state.qqbotAccountEditor !== editor || seq !== qqbotBindPollSeq) {
        apiRequest('/qqbot/bind-sessions/' + encodeURIComponent(created.id), { method: 'DELETE' }).catch(() => {});
        return;
      }
      editor.bindStarting = false;
      editor.bindStatus = 'pending';
      editor.bindSessionId = created.id;
      editor.bindQrUrl = created.qr_svg_url;
      editor.bindExpiresAt = created.expires_at;
      editor.bindAppId = '';
      editor.bindError = '';
      renderModal();
      scheduleQQBotBindPoll(editor, seq);
    } catch (err) {
      if (state.qqbotAccountEditor !== editor || seq !== qqbotBindPollSeq) return;
      if (handleUnauthorized(err)) return;
      editor.bindStarting = false;
      editor.bindStatus = 'failed';
      editor.bindError = err.message || '无法创建扫码绑定会话';
      renderModal();
      showToast(editor.bindError, 'error');
    }
  }

  async function loadQQBotTargets(button) {
    const editor = state.channelEditor;
    if (!editor || editor.mode !== 'edit' || !editor.channel || !editor.channel.id) return;
    setButtonLoading(button, true, '获取中…');
    try {
      const data = await apiRequest('/channels/' + encodeURIComponent(editor.channel.id) + '/qqbot-targets');
      if (state.channelEditor !== editor) return;
      editor.qqbotTargets = {
        groups: Array.isArray(data && data.groups) ? data.groups : [],
        c2c: Array.isArray(data && data.c2c) ? data.c2c : [],
      };
      editor.qqbotTargetsError = '';
      const helper = byId('qqbot-target-helper');
      if (helper) helper.innerHTML = renderQQBotTargetHelper(editor);
    } catch (err) {
      if (state.channelEditor !== editor) return;
      if (handleUnauthorized(err)) return;
      editor.qqbotTargetsError = err.message || '获取最近目标失败';
      const helper = byId('qqbot-target-helper');
      if (helper) helper.innerHTML = renderQQBotTargetHelper(editor);
      showToast(editor.qqbotTargetsError, 'error');
    } finally {
      if (button && button.isConnected) setButtonLoading(button, false);
    }
  }

  async function loadQQBotStatus(button) {
    const editor = state.channelEditor;
    if (!editor || editor.mode !== 'edit' || !editor.channel || !editor.channel.id) return;
    setButtonLoading(button, true, '刷新中…');
    try {
      const status = await apiRequest('/channels/' + encodeURIComponent(editor.channel.id) + '/qqbot-status');
      if (state.channelEditor !== editor) return;
      editor.qqbotStatus = status || null;
      editor.qqbotStatusError = '';
    } catch (err) {
      if (state.channelEditor !== editor) return;
      if (handleUnauthorized(err)) return;
      editor.qqbotStatus = null;
      editor.qqbotStatusError = err.message || '刷新连接状态失败';
      showToast(editor.qqbotStatusError, 'error');
    } finally {
      if (button && button.isConnected) setButtonLoading(button, false);
    }
    const helper = byId('qqbot-status-helper');
    if (helper) helper.innerHTML = renderQQBotStatusHelper(editor);
  }

  function selectQQBotTarget(element) {
    const targetType = element.dataset.targetType || '';
    const targetId = element.dataset.targetId || '';
    if (!['group', 'c2c'].includes(targetType) || !targetId) return;
    const typeSelect = byId('channel-qqbot-target-type');
    if (typeSelect) typeSelect.value = targetType;
    const targetInput = byId('channel-qqbot-target-id');
    if (targetInput) {
      targetInput.value = targetId;
      targetInput.focus();
    }
    showToast('已填入最近目标 ID', 'success');
  }

  async function handleQQBotAccountSubmit(form) {
    const editor = state.qqbotAccountEditor;
    if (!editor) return;
    syncQQBotAccountDraft();
    const isEdit = editor.mode === 'edit';
    const name = valueOf('qqbot-account-name').trim();
    if (!name) {
      showFormError('qqbot-account-error', '请输入机器人账号名称');
      return;
    }
    const usingBind = editor.bindStatus === 'succeeded' && Boolean(editor.bindSessionId);
    const body = { name };
    if (usingBind) {
      body.bind_session_id = editor.bindSessionId;
    } else if (!isEdit) {
      const appId = valueOf('qqbot-account-app-id').trim();
      const secret = valueOf('qqbot-account-secret').trim();
      if (!appId) {
        showFormError('qqbot-account-error', '请输入 AppID');
        return;
      }
      if (!secret) {
        showFormError('qqbot-account-error', '请输入 Client Secret');
        return;
      }
      body.app_id = appId;
      body.client_secret = secret;
    } else {
      const secret = valueOf('qqbot-account-secret').trim();
      if (secret && secret !== '***') body.client_secret = secret;
    }
    const button = form.querySelector('button[type="submit"]');
    setButtonLoading(button, true, isEdit ? '保存中…' : '创建中…');
    showFormError('qqbot-account-error', '');
    try {
      if (isEdit) {
        await apiRequest('/qqbot-accounts/' + encodeURIComponent(editor.account.id), {
          method: 'PATCH',
          body,
        });
      } else {
        await apiRequest('/qqbot-accounts', { method: 'POST', body });
      }
      stopQQBotBindPolling();
      clearQQBotBindFields(editor);
      state.qqbotAccountEditor = null;
      renderModal();
      showToast(isEdit ? '机器人账号已更新' : '机器人账号已创建', 'success');
      await loadChannels();
    } catch (err) {
      setButtonLoading(button, false);
      if (handleUnauthorized(err)) return;
      if (usingBind) {
        stopQQBotBindPolling();
        clearQQBotBindFields(editor);
      }
      editor.error = err.message;
      renderModal();
      showToast(err.message, 'error');
    }
  }

  async function deleteQQBotAccount(button) {
    const account = (state.qqbotAccounts || []).find((item) => item.id === button.dataset.id);
    if (!account) return;
    if (!window.confirm(`确定删除机器人账号「${account.name}」吗？被 qq_bot 渠道引用的账号无法删除。`)) return;
    setButtonLoading(button, true, '删除中…');
    try {
      await apiRequest('/qqbot-accounts/' + encodeURIComponent(account.id), { method: 'DELETE' });
      showToast('机器人账号已删除', 'success');
      await loadChannels();
    } catch (err) {
      setButtonLoading(button, false);
      if (handleUnauthorized(err)) return;
      showToast(err.message, 'error');
      render();
    }
  }

  async function handleApplicationSubmit(form) {
    const editor = state.applicationEditor;
    if (!editor) return;
    const name = valueOf('application-name').trim();
    if (!name) {
      showFormError('application-error', '请输入应用名称');
      return;
    }
    const button = form.querySelector('button[type="submit"]');
    setButtonLoading(button, true, editor.mode === 'edit' ? '保存中…' : '创建中…');
    showFormError('application-error', '');
    try {
      if (editor.mode === 'edit') {
        await apiRequest('/applications/' + encodeURIComponent(editor.application.id), {
          method: 'PATCH',
          body: { name },
        });
      } else {
        await apiRequest('/applications', { method: 'POST', body: { name } });
      }
      const wasEdit = editor.mode === 'edit';
      state.applicationEditor = null;
      state.routeEditor = null;
      renderModal();
      showToast(wasEdit ? '应用已重命名' : '应用已创建', 'success');
      await loadApplications();
    } catch (err) {
      setButtonLoading(button, false);
      if (handleUnauthorized(err)) return;
      showFormError('application-error', err.message);
      showToast(err.message, 'error');
    }
  }

  async function toggleApplication(button) {
    const application = (state.applications || []).find((item) => item.id === button.dataset.id);
    if (!application) return;
    const nextEnabled = application.enabled === false;
    const actionLabel = nextEnabled ? '启用' : '禁用';
    const message = nextEnabled
      ? `确定启用应用「${application.name}」吗？启用后其未过期发送密钥将恢复调用。`
      : `确定禁用应用「${application.name}」吗？禁用后该应用所有发送密钥将立即无法调用接口；历史通知和密钥会保留。`;
    if (!window.confirm(message)) return;
    setButtonLoading(button, true, '处理中…');
    try {
      await apiRequest('/applications/' + encodeURIComponent(application.id), {
        method: 'PATCH',
        body: { enabled: nextEnabled },
      });
      showToast(`应用已${actionLabel}`, 'success');
      await loadApplications();
    } catch (err) {
      setButtonLoading(button, false);
      if (handleUnauthorized(err)) return;
      showToast(err.message, 'error');
      render();
    }
  }

  async function deleteRotatedSourceKey(button) {
    const created = state.newSendKey;
    if (!created || !created.rotateFromId) return;
    const sourceName = created.rotateFromName || created.rotateFromId;
    if (!window.confirm(`确认已完成调用方切换并删除旧密钥「${sourceName}」吗？删除后旧密钥立即可失效。`)) return;
    setButtonLoading(button, true, '删除中…');
    try {
      await apiRequest('/send-keys/' + encodeURIComponent(created.rotateFromId), { method: 'DELETE' });
      state.newSendKey = Object.assign({}, created, { rotateFromId: '', rotateFromDeleted: true });
      renderModal();
      showToast('旧密钥已删除', 'success');
      await loadApplications();
    } catch (err) {
      setButtonLoading(button, false);
      if (handleUnauthorized(err)) return;
      showToast(err.message, 'error');
    }
  }

  function syncRouteBindingsFromModal() {
    const editor = state.routeEditor;
    if (!editor) return;
    const nameInput = byId('route-name');
    if (nameInput) editor.draftName = nameInput.value;
    const enabledInput = byId('route-enabled');
    if (enabledInput) editor.draftEnabled = enabledInput.checked;
    const modeSelect = byId('route-delivery-mode');
    if (modeSelect) editor.deliveryMode = modeSelect.value === 'failover' ? 'failover' : 'broadcast';
    const rows = Array.from(document.querySelectorAll('#route-bindings [data-route-binding]'));
    if (!rows.length) return;
    editor.channels = rows.map((row) => {
      const channelSelect = row.querySelector('.route-binding-channel');
      const severitySelect = row.querySelector('.route-binding-severity');
      return {
        channel_id: channelSelect ? channelSelect.value : '',
        min_severity: severitySelect ? severitySelect.value : 'info',
      };
    });
  }

  function addRouteBinding() {
    if (!state.routeEditor) return;
    syncRouteBindingsFromModal();
    state.routeEditor.channels.push({ channel_id: '', min_severity: 'info' });
    state.routeEditor.error = '';
    renderModal();
  }

  function removeRouteBinding(element) {
    if (!state.routeEditor) return;
    const row = element.closest('[data-route-binding]');
    const rows = Array.from(document.querySelectorAll('#route-bindings [data-route-binding]'));
    const index = rows.indexOf(row);
    syncRouteBindingsFromModal();
    if (index >= 0 && state.routeEditor.channels.length > 1) {
      state.routeEditor.channels.splice(index, 1);
      state.routeEditor.error = '';
      renderModal();
    }
  }

  function moveRouteBinding(element, direction) {
    if (!state.routeEditor) return;
    const row = element.closest('[data-route-binding]');
    const rows = Array.from(document.querySelectorAll('#route-bindings [data-route-binding]'));
    const index = rows.indexOf(row);
    if (index < 0) return;
    syncRouteBindingsFromModal();
    const channels = state.routeEditor.channels || [];
    const target = index + direction;
    if (target < 0 || target >= channels.length) return;
    const moved = channels[index];
    channels[index] = channels[target];
    channels[target] = moved;
    state.routeEditor.error = '';
    renderModal();
  }

  async function handleRouteSubmit(form) {
    const editor = state.routeEditor;
    if (!editor) return;
    const name = valueOf('route-name').trim();
    if (!name) {
      showFormError('route-error', '请输入任务路由名称');
      return;
    }
    const rows = Array.from(form.querySelectorAll('#route-bindings [data-route-binding]'));
    if (!rows.length) {
      showFormError('route-error', '至少需要一个渠道绑定');
      return;
    }
    const channels = [];
    const seen = new Set();
    for (let i = 0; i < rows.length; i += 1) {
      const channelId = rows[i].querySelector('.route-binding-channel')?.value || '';
      const minSeverity = rows[i].querySelector('.route-binding-severity')?.value || '';
      if (!channelId) {
        showFormError('route-error', `第 ${i + 1} 个渠道绑定尚未选择渠道`);
        return;
      }
      if (seen.has(channelId)) {
        showFormError('route-error', '同一任务路由不能重复绑定同一个渠道');
        return;
      }
      seen.add(channelId);
      if (!['info', 'warning', 'critical'].includes(minSeverity)) {
        showFormError('route-error', `第 ${i + 1} 个渠道的最低级别无效`);
        return;
      }
      channels.push({ channel_id: channelId, min_severity: minSeverity });
    }
    const deliveryMode = valueOf('route-delivery-mode') === 'failover' ? 'failover' : 'broadcast';
    const body = {
      name,
      enabled: isChecked('route-enabled'),
      delivery_mode: deliveryMode,
      channels,
    };
    const button = form.querySelector('button[type="submit"]');
    setButtonLoading(button, true, editor.mode === 'edit' ? '保存中…' : '创建中…');
    showFormError('route-error', '');
    try {
      if (editor.mode === 'edit') {
        await apiRequest('/routes/' + encodeURIComponent(editor.route.id), {
          method: 'PATCH',
          body,
        });
      } else {
        await apiRequest('/routes', {
          method: 'POST',
          body: Object.assign({ application_id: editor.applicationId }, body),
        });
      }
      const wasEdit = editor.mode === 'edit';
      state.routeEditor = null;
      renderModal();
      showToast(wasEdit ? '任务路由已更新' : '任务路由已创建', 'success');
      await loadApplications();
    } catch (err) {
      setButtonLoading(button, false);
      if (handleUnauthorized(err)) return;
      showFormError('route-error', err.message);
      showToast(err.message, 'error');
    }
  }

  async function handleSendKeySubmit(form) {
    const editor = state.sendKeyEditor;
    if (!editor) return;
    const applicationId = (editor.applicationId || '').trim();
    if (!applicationId) {
      showFormError('send-key-error', '应用信息缺失，请关闭后重新打开');
      return;
    }
    const routeId = valueOf('send-key-route');
    if (!routeId) {
      showFormError('send-key-error', '请选择所属任务路由；应用下没有任务路由时请先创建');
      return;
    }
    const name = valueOf('send-key-name').trim();
    if (!name) {
      showFormError('send-key-error', '请输入发送密钥名称');
      return;
    }
    const expiry = readOptionalExpiryDays('send-key-expires-days');
    if (expiry.error) {
      showFormError('send-key-error', expiry.error);
      return;
    }
    const body = { application_id: applicationId, route_id: routeId, name };
    if (expiry.value) body.expires_at = expiry.value;
    const button = form.querySelector('button[type="submit"]');
    setButtonLoading(button, true, '创建中…');
    showFormError('send-key-error', '');
    try {
      const created = await apiRequest('/send-keys', {
        method: 'POST',
        body,
      });
      state.expandedApplications[applicationId] = true;
      const rotationSource = editor.sourceKeyId ? { id: editor.sourceKeyId, name: editor.sourceKeyName } : null;
      openNewSendKey(created, rotationSource);
      showToast('发送密钥已创建，请立即复制保存', 'success');
      await loadApplications();
    } catch (err) {
      setButtonLoading(button, false);
      if (handleUnauthorized(err)) return;
      showFormError('send-key-error', err.message);
      showToast(err.message, 'error');
    }
  }

  async function handleSendKeyRouteSubmit(form) {
    const editor = state.sendKeyEditor;
    if (!editor || editor.mode !== 'rebind') return;
    const routeId = valueOf('send-key-route-id');
    if (!routeId) {
      showFormError('send-key-route-error', '请选择任务路由');
      return;
    }
    const button = form.querySelector('button[type="submit"]');
    setButtonLoading(button, true, '保存中…');
    showFormError('send-key-route-error', '');
    try {
      await apiRequest('/send-keys/' + encodeURIComponent(editor.keyId), {
        method: 'PATCH',
        body: { route_id: routeId },
      });
      const applicationId = editor.applicationId;
      state.expandedApplications[applicationId] = true;
      state.sendKeyEditor = null;
      renderModal();
      showToast('发送密钥路由已调整', 'success');
      await loadApplications();
    } catch (err) {
      setButtonLoading(button, false);
      if (handleUnauthorized(err)) return;
      showFormError('send-key-route-error', err.message);
      showToast(err.message, 'error');
    }
  }

  async function deleteSendKey(button) {
    const key = state.sendKeys.find((item) => item.id === button.dataset.id);
    if (!key) return;
    if (!window.confirm(`确定删除发送密钥「${key.name}」吗？使用该密钥的外部程序将立即无法调用接口。`)) return;
    setButtonLoading(button, true, '删除中…');
    try {
      await apiRequest('/send-keys/' + encodeURIComponent(key.id), { method: 'DELETE' });
      showToast('发送密钥已删除', 'success');
      await loadApplications();
    } catch (err) {
      setButtonLoading(button, false);
      if (handleUnauthorized(err)) return;
      showToast(err.message, 'error');
      render();
    }
  }

  async function handleAdminKeySubmit(form) {
    const editor = state.adminKeyEditor;
    if (!editor) return;
    const name = valueOf('admin-key-name').trim();
    if (!name) {
      showFormError('admin-key-error', '请输入管理员密钥名称');
      return;
    }
    const expiry = readOptionalExpiryDays('admin-key-expires-days');
    if (expiry.error) {
      showFormError('admin-key-error', expiry.error);
      return;
    }
    const body = { name };
    if (expiry.value) body.expires_at = expiry.value;
    const button = form.querySelector('button[type="submit"]');
    setButtonLoading(button, true, '创建中…');
    showFormError('admin-key-error', '');
    try {
      const created = await apiRequest('/admin-keys', {
        method: 'POST',
        body,
      });
      openNewAdminKey(created);
      showToast('管理员密钥已创建，请立即复制保存', 'success');
      await loadAdminKeys();
    } catch (err) {
      setButtonLoading(button, false);
      if (handleUnauthorized(err)) return;
      showFormError('admin-key-error', err.message);
      showToast(err.message, 'error');
    }
  }

  async function deleteAdminKey(button) {
    const key = state.adminKeys.find((item) => item.id === button.dataset.id);
    if (!key) return;
    if (!window.confirm(`确定删除管理员密钥「${key.name}」吗？使用该密钥的程序将立即无法访问管理后台 API。`)) return;
    setButtonLoading(button, true, '删除中…');
    try {
      await apiRequest('/admin-keys/' + encodeURIComponent(key.id), { method: 'DELETE' });
      state.adminKeys = state.adminKeys.filter((item) => item.id !== key.id);
      showToast('管理员密钥已删除', 'success');
      await loadAdminKeys();
    } catch (err) {
      setButtonLoading(button, false);
      if (handleUnauthorized(err)) return;
      showToast(err.message, 'error');
      render();
    }
  }

  async function copySecretValue(value, successMessage) {
    if (!value) return;
    try {
      if (navigator.clipboard && window.isSecureContext) {
        await navigator.clipboard.writeText(value);
      } else {
        const textarea = document.createElement('textarea');
        textarea.value = value;
        textarea.setAttribute('readonly', '');
        textarea.style.position = 'fixed';
        textarea.style.opacity = '0';
        document.body.appendChild(textarea);
        textarea.select();
        const copied = document.execCommand && document.execCommand('copy');
        textarea.remove();
        if (!copied) throw new Error('copy failed');
      }
      showToast(successMessage, 'success');
    } catch (err) {
      showToast('复制失败，请手动选择密钥复制', 'error');
    }
  }

  async function copyNewSendKey() {
    const key = state.newSendKey && state.newSendKey.api_key;
    await copySecretValue(key, '已复制发送密钥');
  }

  async function copyNewAdminKey() {
    const key = state.newAdminKey && state.newAdminKey.api_key;
    await copySecretValue(key, '已复制管理员密钥');
  }

  async function handleLoginSubmit(form) {
    const username = valueOf('login-username').trim();
    const password = valueOf('login-password');
    if (!username || !password) {
      const errorEl = byId('login-error');
      if (errorEl) {
        errorEl.textContent = '请输入用户名和密码';
        errorEl.hidden = false;
      }
      return;
    }
    const button = form.querySelector('button[type="submit"]');
    setButtonLoading(button, true, '登录中…');
    try {
      const data = await apiRequest('/session', {
        method: 'POST',
        body: { username, password },
      });
      applySession(data);
      if (state.mustChangePassword) {
        state.booting = false;
        render();
        return;
      }
      state.channels = [];
      state.channelsLoaded = false;
      enterApp();
    } catch (err) {
      setButtonLoading(button, false);
      state.loginError = err.message;
      const errorEl = byId('login-error');
      if (errorEl) {
        errorEl.textContent = err.message;
        errorEl.hidden = false;
      }
    }
  }

  async function handleChangePasswordSubmit(form) {
    const currentPassword = valueOf('change-current-password');
    const newPassword = valueOf('change-new-password');
    const confirmPassword = valueOf('change-confirm-password');
    if (!currentPassword || !newPassword || !confirmPassword) {
      const errorEl = byId('change-password-error');
      if (errorEl) {
        errorEl.textContent = '请填写当前密码、新密码和确认密码';
        errorEl.hidden = false;
      }
      return;
    }
    if (newPassword !== confirmPassword) {
      const errorEl = byId('change-password-error');
      if (errorEl) {
        errorEl.textContent = '两次输入的新密码不一致';
        errorEl.hidden = false;
      }
      return;
    }
    if (new TextEncoder().encode(newPassword).length < 12) {
      const errorEl = byId('change-password-error');
      if (errorEl) {
        errorEl.textContent = '新密码至少需要 12 个字符';
        errorEl.hidden = false;
      }
      return;
    }
    const button = form.querySelector('button[type="submit"]');
    setButtonLoading(button, true, '提交中…');
    try {
      const data = await apiRequest('/session/password', {
        method: 'POST',
        body: { current_password: currentPassword, new_password: newPassword },
      });
      applySession(data);
      state.channels = [];
      state.channelsLoaded = false;
      enterApp();
      showToast('密码已修改', 'success');
    } catch (err) {
      setButtonLoading(button, false);
      if (handleUnauthorized(err)) return;
      state.changePasswordError = err.message;
      const errorEl = byId('change-password-error');
      if (errorEl) {
        errorEl.textContent = err.message;
        errorEl.hidden = false;
      }
    }
  }

  async function performLogout() {
    try {
      await apiRequest('/session', { method: 'DELETE' });
    } catch (err) {
      if (err.status === 401) {
        clearSession('');
        showToast('会话已失效', 'info');
        return;
      }
      showToast(err.message || '退出登录失败', 'error');
      return;
    }
    clearSession('');
    showToast('已退出登录', 'info');
  }

  async function handleSendSubmit(form) {
    let payload;
    try {
      payload = readSendForm(form);
    } catch (err) {
      showFormError('send-error', err.message);
      showToast(err.message, 'error');
      return;
    }
    const button = form.querySelector('button[type="submit"]');
    setButtonLoading(button, true, '发送中…');
    showFormError('send-error', '');
    try {
      const result = await apiRequest('/notifications', {
        method: 'POST',
        body: payload.body,
        headers: payload.headers,
      });
      state.sendResult = result;
      render();
      showToast('通知已发送', 'success');
    } catch (err) {
      setButtonLoading(button, false);
      if (handleUnauthorized(err)) return;
      showFormError('send-error', err.message);
      showToast(err.message, 'error');
    }
  }

  async function retryNotification(button) {
    const id = button.dataset.id;
    if (!id) return;
    setButtonLoading(button, true, '重试中…');
    try {
      const updated = await apiRequest('/notifications/' + encodeURIComponent(id) + '/retry', { method: 'POST' });
      if (state.detail.id === id) {
        state.detail = { id, loading: false, data: updated, error: '' };
        renderModal();
      }
      const label = updated.status === 'success' ? '全部成功' : updated.status === 'partial' ? '部分成功' : '全部失败';
      showToast(`重试完成：${label}`, updated.status === 'success' ? 'success' : 'info');
      await loadNotifications();
    } catch (err) {
      setButtonLoading(button, false);
      if (handleUnauthorized(err)) return;
      showToast(err.message, 'error');
    }
  }

  async function deleteNotification(button) {
    const id = button.dataset.id;
    if (!id) return;
    if (!window.confirm('确定删除这条通知记录吗？删除后不可恢复，关联投递与尝试记录将一并删除，对应幂等键也会释放。')) return;
    setButtonLoading(button, true, '删除中…');
    try {
      await apiRequest('/notifications/' + encodeURIComponent(id), { method: 'DELETE' });
      state.detail = { id: null, loading: false, data: null, error: '' };
      renderModal();
      showToast('通知已删除', 'success');
      await loadNotifications();
    } catch (err) {
      setButtonLoading(button, false);
      if (handleUnauthorized(err)) return;
      showToast(err.message, 'error');
    }
  }

  function handleFilterSubmit(form) {
    const fromRaw = valueOf('filter-from').trim();
    const toRaw = valueOf('filter-to').trim();
    const fromIso = localDateTimeToISO(fromRaw);
    const toIso = localDateTimeToISO(toRaw);
    if ((fromRaw && !fromIso) || (toRaw && !toIso)) {
      showToast('筛选时间格式无效', 'error');
      return;
    }
    if (fromIso && toIso && fromIso > toIso) {
      showToast('开始时间不能晚于结束时间', 'error');
      return;
    }
    state.notifications.filters = {
      status: valueOf('filter-status'),
      severity: valueOf('filter-severity'),
      applicationId: valueOf('filter-application'),
      routeId: valueOf('filter-route'),
      channel: valueOf('filter-channel'),
      deliveryStatus: valueOf('filter-delivery-status'),
      from: fromRaw,
      to: toRaw,
      q: valueOf('filter-q').trim(),
    };
    state.notifications.limit = Number(valueOf('filter-limit')) || 20;
    state.notifications.offset = 0;
    loadNotifications();
  }

  async function handleChannelSubmit(form) {
    const editor = state.channelEditor;
    if (!editor) return;
    const type = editor.mode === 'edit' ? editor.channel.type : valueOf('channel-type');
    const name = valueOf('channel-name').trim();
    if (!name) {
      showFormError('channel-error', '请输入渠道名称');
      return;
    }
    let config;
    try {
      config = readChannelConfig(type, editor.mode === 'edit' ? editor.channel : null);
    } catch (err) {
      showFormError('channel-error', err.message);
      return;
    }

    const button = form.querySelector('button[type="submit"]');
    setButtonLoading(button, true, editor.mode === 'edit' ? '保存中…' : '创建中…');
    showFormError('channel-error', '');
    try {
      if (editor.mode === 'edit') {
        await apiRequest('/channels/' + encodeURIComponent(editor.channel.id), {
          method: 'PATCH',
          body: { name, enabled: isChecked('channel-enabled'), config },
        });
      } else {
        await apiRequest('/channels', {
          method: 'POST',
          body: { name, type, enabled: isChecked('channel-enabled'), config },
        });
      }
      const wasEdit = editor.mode === 'edit';
      state.channelEditor = null;
    state.qqbotAccountEditor = null;
      renderModal();
      showToast(wasEdit ? '渠道已更新' : '渠道已创建', 'success');
      await loadChannels();
    } catch (err) {
      setButtonLoading(button, false);
      if (handleUnauthorized(err)) return;
      showFormError('channel-error', err.message);
      showToast(err.message, 'error');
    }
  }

  async function deleteChannel(button) {
    const channel = state.channels.find((item) => item.id === button.dataset.id);
    if (!channel) return;
    if (!window.confirm(`确定删除渠道「${channel.name}」吗？所有包含该渠道投递记录的通知及其投递记录也会一并删除。`)) return;
    setButtonLoading(button, true, '删除中…');
    try {
      await apiRequest('/channels/' + encodeURIComponent(channel.id), { method: 'DELETE' });
      state.channels = state.channels.filter((item) => item.id !== channel.id);
      showToast('渠道已删除', 'success');
      await loadChannels();
    } catch (err) {
      setButtonLoading(button, false);
      if (handleUnauthorized(err)) return;
      showToast(err.message, 'error');
      render();
    }
  }

  async function toggleChannel(button) {
    const channel = state.channels.find((item) => item.id === button.dataset.id);
    if (!channel) return;
    setButtonLoading(button, true, '处理中…');
    try {
      await apiRequest('/channels/' + encodeURIComponent(channel.id), {
        method: 'PATCH',
        body: { enabled: !channel.enabled },
      });
      showToast(channel.enabled ? '渠道已禁用' : '渠道已启用', 'success');
      await loadChannels();
    } catch (err) {
      setButtonLoading(button, false);
      if (handleUnauthorized(err)) return;
      showToast(err.message, 'error');
      render();
    }
  }

  async function handleAction(action, element, event) {
    switch (action) {
      case 'logout':
        performLogout();
        break;
      case 'refresh-notifications':
        loadNotifications();
        break;
      case 'notifications-prev':
        if (state.notifications.offset > 0) {
          state.notifications.offset = Math.max(0, state.notifications.offset - state.notifications.limit);
          loadNotifications();
        }
        break;
      case 'notifications-next':
        if (state.notifications.offset + state.notifications.limit < state.notifications.total) {
          state.notifications.offset += state.notifications.limit;
          loadNotifications();
        }
        break;
      case 'reset-filters':
        state.notifications.filters = {
          status: '', severity: '', applicationId: '', routeId: '', channel: '', deliveryStatus: '', from: '', to: '', q: '',
        };
        state.notifications.limit = 20;
        state.notifications.offset = 0;
        loadNotifications();
        break;
      case 'open-notification':
        openNotificationDetail(element.dataset.id);
        break;
      case 'clear-send-result':
        state.sendResult = null;
        render();
        break;
      case 'refresh-channels':
        loadChannels();
        break;
      case 'switch-channel-tab':
        state.channelTab = ['senders', 'qqbot-accounts'].includes(element.dataset.tab)
          ? element.dataset.tab
          : 'channels';
        render();
        break;
      case 'new-channel':
        openChannelEditor(null);
        break;
      case 'edit-channel': {
        const channel = state.channels.find((item) => item.id === element.dataset.id);
        if (channel) openChannelEditor(channel);
        break;
      }
      case 'delete-channel':
        deleteChannel(element);
        break;
      case 'toggle-channel':
        toggleChannel(element);
        break;
      case 'new-qqbot-account':
        openQQBotAccountEditor(null);
        break;
      case 'edit-qqbot-account': {
        const account = (state.qqbotAccounts || []).find((item) => item.id === element.dataset.id);
        if (account) openQQBotAccountEditor(account);
        break;
      }
      case 'delete-qqbot-account':
        deleteQQBotAccount(element);
        break;
      case 'start-qqbot-bind':
        startQQBotBind();
        break;
      case 'load-qqbot-targets':
        loadQQBotTargets(element);
        break;
      case 'load-qqbot-status':
        loadQQBotStatus(element);
        break;
      case 'select-qqbot-target':
        selectQQBotTarget(element);
        break;
      case 'new-sender':
        openSenderEditor(null);
        break;
      case 'edit-sender': {
        const sender = state.senders.find((item) => item.id === element.dataset.id);
        if (sender) openSenderEditor(sender);
        break;
      }
      case 'delete-sender':
        deleteSender(element);
        break;
      case 'refresh-applications':
        loadApplications();
        break;
      case 'new-application':
        openApplicationEditor(null);
        break;
      case 'new-application-route':
        openRouteEditor(element.dataset.id, null);
        break;
      case 'edit-route': {
        const route = (state.routes || []).find((item) => item.id === element.dataset.id);
        if (route) openRouteEditor(route.application_id, route);
        break;
      }
      case 'add-route-binding':
        addRouteBinding();
        break;
      case 'remove-route-binding':
        removeRouteBinding(element);
        break;
      case 'move-route-binding-up':
        moveRouteBinding(element, -1);
        break;
      case 'move-route-binding-down':
        moveRouteBinding(element, 1);
        break;
      case 'edit-send-key-route': {
        const key = (state.sendKeys || []).find((item) => item.id === element.dataset.id);
        if (key) openSendKeyRouteEditor(key.application_id, key);
        break;
      }
      case 'toggle-application-keys': {
        const appId = element.dataset.id;
        if (appId) {
          state.expandedApplications[appId] = !state.expandedApplications[appId];
          render();
        }
        break;
      }
      case 'toggle-application':
        toggleApplication(element);
        break;
      case 'rotate-send-key': {
        const key = (state.sendKeys || []).find((item) => item.id === element.dataset.id);
        if (key) openSendKeyEditor(key.application_id, key);
        break;
      }
      case 'delete-rotated-source-key':
        deleteRotatedSourceKey(element);
        break;
      case 'retry-notification':
        retryNotification(element);
        break;
      case 'delete-notification':
        deleteNotification(element);
        break;
      case 'rename-application': {
        const application = (state.applications || []).find((item) => item.id === element.dataset.id);
        if (application) openApplicationEditor(application);
        break;
      }
      case 'new-application-key':
        openSendKeyEditor(element.dataset.id);
        break;
      case 'delete-send-key':
        deleteSendKey(element);
        break;
      case 'copy-send-key':
        copyNewSendKey();
        break;
      case 'refresh-admin-keys':
        loadAdminKeys();
        break;
      case 'new-admin-key':
        openAdminKeyEditor();
        break;
      case 'delete-admin-key':
        deleteAdminKey(element);
        break;
      case 'copy-admin-key':
        copyNewAdminKey();
        break;
      case 'close-modal':
        closeModal();
        break;
      default:
        break;
    }
  }

  // ---------------------------------------------------------------------------
  // Event wiring
  // ---------------------------------------------------------------------------

  document.addEventListener('click', (event) => {
    if (event.target && event.target.classList && event.target.classList.contains('modal-backdrop')) {
      closeModal();
      return;
    }
    const actionEl = event.target.closest('[data-action]');
    if (!actionEl || actionEl.disabled) return;
    handleAction(actionEl.dataset.action, actionEl, event);
  });

  document.addEventListener('submit', (event) => {
    const form = event.target;
    if (!form || !form.matches || !form.matches('form[data-form]')) return;
    event.preventDefault();
    const formType = form.dataset.form;
    if (formType === 'login') handleLoginSubmit(form);
    else if (formType === 'change-password') handleChangePasswordSubmit(form);
    else if (formType === 'send') handleSendSubmit(form);
    else if (formType === 'notifications-filter') handleFilterSubmit(form);
    else if (formType === 'channel') handleChannelSubmit(form);
    else if (formType === 'qqbot-account') handleQQBotAccountSubmit(form);
    else if (formType === 'sender') handleSenderSubmit(form);
    else if (formType === 'application') handleApplicationSubmit(form);
    else if (formType === 'route') handleRouteSubmit(form);
    else if (formType === 'send-key') handleSendKeySubmit(form);
    else if (formType === 'send-key-route') handleSendKeyRouteSubmit(form);
    else if (formType === 'admin-key') handleAdminKeySubmit(form);
  });

  document.addEventListener('change', (event) => {
    if (event.target && event.target.id === 'channel-type' && state.channelEditor && state.channelEditor.mode === 'create') {
      state.channelEditor.type = event.target.value;
      const fields = byId('channel-config-fields');
      if (fields) fields.innerHTML = renderChannelConfigFields(event.target.value, {}, false);
    }
    if (event.target && event.target.id === 'route-delivery-mode' && state.routeEditor) {
      syncRouteBindingsFromModal();
      state.routeEditor.deliveryMode = event.target.value === 'failover' ? 'failover' : 'broadcast';
      state.routeEditor.error = '';
      renderModal();
    }
  });

  document.addEventListener('keydown', (event) => {
    if (event.key === 'Escape' && (state.detail.id !== null || state.channelEditor || state.qqbotAccountEditor || state.senderEditor || state.sendKeyEditor || state.newSendKey || state.adminKeyEditor || state.newAdminKey || state.applicationEditor || state.routeEditor)) {
      closeModal();
    }
  });

  window.addEventListener('hashchange', () => {
    if (!state.authenticated || state.mustChangePassword) return;
    const raw = String(window.location.hash || '').replace(/^#\/?/, '');
    const route = parseRoute();
    if (raw === 'send-keys') {
      window.location.hash = '#/applications';
    }
    if (route === state.route) return;
    state.route = route;
    render();
    ensureRouteData();
  });

  async function boot() {
    state.booting = true;
    render();
    try {
      const data = await apiRequest('/session');
      applySession(data);
      if (state.mustChangePassword) {
        state.booting = false;
        render();
        return;
      }
      enterApp();
    } catch (err) {
      state.booting = false;
      state.loginError = err.status === 401 ? '' : err.message;
      render();
    }
  }

  boot();
})();
