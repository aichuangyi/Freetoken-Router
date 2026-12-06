/* FreeToken Router 桌面界面逻辑：Console / Models / Chat / Logs / Settings */

const $ = (id) => document.getElementById(id);

const state = {
  status: null,
  config: null,
  token: (typeof localStorage !== 'undefined' && localStorage.getItem('ftr_token')) || '',
  channels: [],
  selected: '',
  profiles: {},
  probe: null,
  logTimer: null,
};

let lang = 'zh';
let theme = 'dark';
let resultTouched = false;

/* ---------------- 文案字典 ---------------- */

const I18N = {
  zh: {
    'nav.console': '概览', 'nav.models': '模型', 'nav.chat': '对话', 'nav.logs': '日志', 'nav.settings': '设置',
    'page.console': '概览', 'page.models': '模型', 'page.chat': '对话', 'page.logs': '日志', 'page.settings': '设置',
    'pill.api': 'API', 'pill.live': '在线', 'pill.authOn': '鉴权开启', 'pill.authOff': '本机', 'pill.needToken': '需要界面令牌',
    'token.placeholder': '访问令牌（设了 auth_token 时必填）',
    'foot.endpoint': '端点',
    'console.sub': '{enabled}/{total} 个服务商在线 · {models} 个模型 · 端点 {addr}',
  'console.channels': '服务商', 'console.routing': '路由',
    'console.routeLabel': '路由模式：',
    'route.smart': '能力优先，同档位摊平流量，失败降级',
    'route.balance': '简单请求走快模型，复杂请求走强模型',
    'route.fast': '按实测首 token 延迟排序，同档位摊平',
    'console.routeMode': '当前路由模式',
    'settings.routeMode': '路由模式',
    'settings.routeModeSelect': '当前模式',
    'route.desc.smart': '按能力分从高到低排序，同档位内摊平流量，失败自动降级',
    'route.desc.balance': '自动判断请求复杂度：简单请求走快模型，复杂请求走强模型',
    'route.desc.fast': '按实测首 token 延迟从低到高排序，同档位内摊平',
    'stat.requests': '总请求成功数', 'stat.requestsHint': '全部模型累计',
    'stat.daySuccess': '当日请求成功数', 'stat.daySuccessHint': '今日累计',
  'stat.channels': '服务商', 'stat.channelsHint': '启用 / 总数',
    'models.sub': '模型画像与实测数据；能力分和速度档可在设置里修改。',
    'models.keys': 'Key 池',
    'table.model': '模型', 'table.capability': '能力分', 'table.tier': '速度档',
    'table.ttft': 'TTFT ms', 'table.tps': 'TPS', 'table.requests': '请求', 'table.status': '状态',
    'table.key': 'Key（哈希）', 'table.dayReqs': '当日请求', 'table.dayTokens': '当日 token',
    'table.quota': '今日配额', 'table.minute': '本分钟',
    'quota.unlimited': '无上限', 'quota.resetIn': 'UTC 零点重置，还有 {t}',
    'table.modelEmpty': '还没有模型',
    'table.keyEmpty': '还没有 key 用量记录（发一次请求后出现）',
    'badge.on': '启用', 'badge.off': '停用', 'badge.normal': '正常',
    'badge.cooling': '冷却中', 'badge.unused': '未使用', 'badge.disabled': '禁用', 'badge.cooldown': '冷却',
    'badge.keyDisabled': '{n} key 禁用', 'badge.keyCooling': '{n} key 冷却',
    'channel.models': '{n} 个模型 · {k} 把 key', 'channel.dayReqs': '当日 {n} 次请求',
    'channel.empty': '还没有配置服务商，去「模型」页添加',
    'channel.noEnabled': '没有已启用的服务商（去「模型」页启用）',
    'channel.modelsOnly': '{n} 个模型', 'channel.shareShort': '{p}% 份额',
    'channel.total': '总请求',
    'channel.success': '成功率 {p}',
    'channel.ttft': '首token {ms}',
    'channel.tokens': '共 {n} tokens',
  'chat.sub': '直接发一条消息，看它实际路由到哪个服务商。',
    'chat.placeholder': '输入内容，例如：帮我把这段文案翻译成英文',
    'chat.stream': '流式', 'chat.send': '发送', 'chat.clear': '清空',
    'chat.waiting': '等待发送…', 'chat.sending': '发送中…', 'chat.noInput': '请输入内容', 'chat.emptyResponse': '（上游返回空响应）',
    'chat.requestFailed': '请求失败：', 'chat.http': 'HTTP {code} · 路由 {route} · {ms}',
    'chat.defaultMode': '默认模式',
    'logs.refresh': '刷新', 'logs.auto': '自动刷新（2s）', 'logs.recent': '显示最近 300 行',
    'logs.loading': '加载中…', 'logs.empty': '(日志为空)', 'logs.failed': '读取失败：',
    'settings.appearance': '外观', 'settings.language': '界面语言', 'settings.theme': '主题',
    'theme.dark': '暗色', 'theme.light': '亮色',
    'settings.service': '服务', 'settings.listen': '监听地址', 'settings.port': '端口',
    'settings.token': '访问令牌（留空不鉴权）', 'settings.openWindow': '启动时打开桌面窗口',
    'settings.uiToken': '界面令牌（远程访问时填 auth_token）', 'settings.uiTokenPh': '只保存在本浏览器',
    'settings.channels': '服务商', 'settings.addChannel': '+ 添加服务商',
    'settings.profiles': '模型画像', 'settings.profilesHint': 'capability 0–100；speed_tier：ultra / fast / medium / slow',
    'settings.addProfile': '+ 添加模型', 'settings.newProfile': '新模型',
    'settings.save': '保存并热重载', 'settings.saved': '已保存并热重载', 'settings.saveFailed': '保存失败：',
    'settings.delete': '删除', 'settings.name': '名称', 'settings.baseUrl': 'Base URL',
    'settings.apiKeys': 'API Keys（逗号分隔）', 'settings.models': '模型（逗号分隔）',
    'settings.rpm': 'RPM（0=不限）', 'settings.rpd': 'RPD（0=不限）', 'settings.tpm': 'TPM（0=不限）', 'settings.tpd': 'TPD（0=不限）',
    'settings.enable': '启用', 'settings.profileName': '模型', 'settings.profileCap': '能力分',
    'settings.profileTier': '速度档', 'settings.noProfiles': '暂无模型画像', 'settings.newChannel': '新服务商',
  'common.refresh': '刷新', 'common.cancel': '取消',
  'providers.title': '模型服务商',
  'providers.sub': '左侧选服务商，右侧改配置；内置服务商不可删除。',
  'providers.add': '+ 添加自定义服务商',
  'providers.addTitle': '添加自定义服务商',
  'providers.addHint': '这里只填基础配置，模型在右侧详情页里增删修改。',
  'providers.addSave': '添加',
  'providers.enableNow': '添加后立即启用',
  'providers.builtin': '内置',
  'providers.custom': '自定义',
  'providers.builtinTip': '内置服务商不可删除',
  'providers.enable': '启用',
  'providers.delete': '删除',
  'providers.basic': '基础配置',
  'providers.models': '模型',
  'providers.keys': 'Key 池',
  'providers.modelQuota': '按模型配额',
  'providers.modelQuotaTip': '留空 = 沿用渠道级',
  'providers.save': '保存并热重载',
  'providers.modelAdd': '+ 添加模型',
  'providers.modelInputPh': '模型名，多个用逗号分隔',
  'providers.removeModel': '移除',
  'providers.pickOne': '左侧选一个服务商',
  'providers.meta': '{models} 个模型 · {keys} 个 Key · {reqs} 次请求',
  'providers.noModels': '未配置模型，先在上面添加',
  'providers.empty': '还没有服务商，点右上角「添加自定义服务商」开始。',
  'providers.formName': '名称',
  'providers.formUrl': 'Base URL',
  'providers.formKey': 'API Key（可留空）',
  'providers.required': '名称和 Base URL 必填',
  'providers.dup': '名称已存在，换一个',
  'providers.saved': '已保存并热重载',
  'providers.confirmDelete': '确定删除服务商「{name}」？其下的模型与 Key 会一起移除。',
  'probe.never': '未体检', 'probe.rowOk': '{ok}/{n} 个模型可用', 'probe.rowBad': '{kind} · {ok}/{n} 可用',
  'probe.summary': '{ok}/{n} 个模型可用', 'probe.runOne': '立即体检', 'probe.runAll': '全部体检',
  'probe.running': '体检中…', 'probe.done': '体检完成', 'probe.failed': '体检失败：',
  'probe.justNow': '刚刚', 'probe.minAgo': '{n} 分钟前', 'probe.hourAgo': '{n} 小时前', 'probe.dayAgo': '{n} 天前',
  'probe.banner': '体检：{n} 个服务商里 {ok} 个可用（{when}）',
  'probe.kind.ok': '可用', 'probe.kind.auth': 'key 无效', 'probe.kind.quota': '限流',
  'probe.kind.missing': '模型不存在', 'probe.kind.empty': '空响应', 'probe.kind.upstream': '上游故障',
  'probe.kind.rejected': '请求被拒', 'probe.kind.timeout': '超时', 'probe.kind.neterr': '网络错误',
  'probe.kind.skipped': '未探测',
  'discover.fetch': '拉取模型清单', 'discover.fetching': '正在向上游拉取…',
  'discover.title': '选择要启用的模型',
  'discover.hint': '上游返回 {n} 个模型；勾选后保存。上游清单里没有的已配置模型会保留。',
  'discover.all': '全选', 'discover.none': '清空', 'discover.search': '搜索模型名…',
  'discover.count': '已选 {n} / {total}', 'discover.save': '保存勾选',
  'discover.noMatch': '没有匹配的模型',
  'discover.failed': '拉取失败：', 'discover.empty': '上游没返回任何模型',
  'discover.noBase': '先填 Base URL 再拉取', 'discover.nokey': '先填 API Key 再拉取',
  },
  en: {
    'nav.console': 'Console', 'nav.models': 'Models', 'nav.chat': 'Chat', 'nav.logs': 'Logs', 'nav.settings': 'Settings',
    'page.console': 'Console', 'page.models': 'Models', 'page.chat': 'Chat', 'page.logs': 'Logs', 'page.settings': 'Settings',
    'pill.api': 'API', 'pill.live': 'Live', 'pill.authOn': 'auth on', 'pill.authOff': 'local', 'pill.needToken': 'UI token required',
    'token.placeholder': 'Access token (required if auth_token is set)',
    'foot.endpoint': 'Endpoint',
    'console.sub': '{enabled}/{total} providers online · {models} models · endpoint {addr}',
  'console.channels': 'Providers', 'console.routing': 'Routing',
    'console.routeLabel': 'Routing mode: ',
    'route.smart': 'Capability first, spread load within tier, fail over',
    'route.balance': 'Fast models for simple prompts, strong models for complex ones',
    'route.fast': 'Sorted by measured time-to-first-token, spread within tier',
    'console.routeMode': 'Current routing mode',
    'settings.routeMode': 'Routing mode',
    'settings.routeModeSelect': 'Current mode',
    'route.desc.smart': 'Sorted by capability, spreading load within each tier, fail over on errors',
    'route.desc.balance': 'Classifies prompt complexity: fast models for simple requests, strong models for complex ones',
    'route.desc.fast': 'Sorted by measured time-to-first-token, spreading load within each tier',
    'stat.requests': 'Successful requests', 'stat.requestsHint': 'Across all models',
    'stat.daySuccess': 'Successful today', 'stat.daySuccessHint': 'today',
  'stat.channels': 'Providers', 'stat.channelsHint': 'Enabled / total',
    'models.sub': 'Model profiles and measurements; edit capability and speed tier in Settings.',
    'models.keys': 'Key pools',
    'table.model': 'Model', 'table.capability': 'Capability', 'table.tier': 'Speed tier',
    'table.ttft': 'TTFT ms', 'table.tps': 'TPS', 'table.requests': 'Requests', 'table.status': 'Status',
    'table.key': 'Key (hash)', 'table.dayReqs': 'Requests today', 'table.dayTokens': 'Tokens today',
    'table.quota': 'Quota today', 'table.minute': 'This minute',
    'quota.unlimited': 'no cap', 'quota.resetIn': 'UTC 00:00 reset in {t}',
    'table.modelEmpty': 'No models yet',
    'table.keyEmpty': 'No key usage yet (appears after the first request)',
    'badge.on': 'Enabled', 'badge.off': 'Disabled', 'badge.normal': 'OK',
    'badge.cooling': 'Cooling down', 'badge.unused': 'Unused', 'badge.disabled': 'Disabled', 'badge.cooldown': 'Cooling',
    'badge.keyDisabled': '{n} keys disabled', 'badge.keyCooling': '{n} keys cooling',
    'channel.models': '{n} models · {k} keys', 'channel.dayReqs': '{n} requests today',
    'channel.modelsOnly': '{n} models',
    'channel.empty': 'No providers yet — add one in Models',
    'channel.noEnabled': 'No enabled providers (enable one in Models)',
    'channel.total': 'total requests',
    'channel.success': '{p} success',
    'channel.ttft': 'TTFT {ms}',
    'channel.tokens': '{n} tokens',
    'channel.shareShort': '{p}% share',
    'chat.sub': 'Send a message to see which channel it routes to.',
    'chat.placeholder': 'Type something, e.g. translate this into English',
    'chat.stream': 'Stream', 'chat.send': 'Send', 'chat.clear': 'Clear',
    'chat.waiting': 'Ready.', 'chat.sending': 'Sending…', 'chat.noInput': 'Enter some text first', 'chat.emptyResponse': '(upstream returned an empty response)',
    'chat.requestFailed': 'Request failed: ', 'chat.http': 'HTTP {code} · route {route} · {ms}',
    'chat.defaultMode': 'default mode',
    'logs.refresh': 'Refresh', 'logs.auto': 'Auto refresh (2s)', 'logs.recent': 'Last 300 lines',
    'logs.loading': 'Loading…', 'logs.empty': '(log is empty)', 'logs.failed': 'Failed to read: ',
    'settings.appearance': 'Appearance', 'settings.language': 'Language', 'settings.theme': 'Theme',
    'theme.dark': 'Dark', 'theme.light': 'Light',
    'settings.service': 'Service', 'settings.listen': 'Listen address', 'settings.port': 'Port',
    'settings.token': 'Access token (blank = no auth)', 'settings.openWindow': 'Open desktop window on start',
    'settings.uiToken': 'UI token (fill auth_token for remote access)', 'settings.uiTokenPh': 'stored in this browser only',
    'settings.channels': 'Channels', 'settings.addChannel': '+ Add channel',
    'settings.profiles': 'Model profiles', 'settings.profilesHint': 'capability 0–100; speed_tier: ultra / fast / medium / slow',
    'settings.addProfile': '+ Add model', 'settings.newProfile': 'new model',
    'settings.save': 'Save and hot reload', 'settings.saved': 'Saved and reloaded', 'settings.saveFailed': 'Save failed: ',
    'settings.delete': 'Delete', 'settings.name': 'Name', 'settings.baseUrl': 'Base URL',
    'settings.apiKeys': 'API Keys (comma separated)', 'settings.models': 'Models (comma separated)',
    'settings.rpm': 'RPM (0 = unlimited)', 'settings.rpd': 'RPD (0 = unlimited)', 'settings.tpm': 'TPM (0 = unlimited)', 'settings.tpd': 'TPD (0 = unlimited)',
    'settings.enable': 'Enabled', 'settings.profileName': 'Model', 'settings.profileCap': 'Capability',
    'settings.profileTier': 'Speed tier', 'settings.noProfiles': 'No profiles yet', 'settings.newChannel': 'New channel',
  'common.refresh': 'Refresh', 'common.cancel': 'Cancel',
  'providers.title': 'Model providers',
  'providers.sub': 'Pick a provider on the left, edit it on the right. Built-in providers cannot be deleted.',
  'providers.add': '+ Add custom provider',
  'providers.addTitle': 'Add custom provider',
  'providers.addHint': 'Basics only — add or remove models in the detail pane on the right.',
  'providers.addSave': 'Add',
  'providers.enableNow': 'Enable right away',
  'providers.builtin': 'built-in',
  'providers.custom': 'custom',
  'providers.builtinTip': 'Built-in providers cannot be deleted',
  'providers.enable': 'Enabled',
  'providers.delete': 'Delete',
  'providers.basic': 'Basics',
  'providers.models': 'Models',
  'providers.keys': 'Key pool',
  'providers.modelQuota': 'Per-model quota',
  'providers.modelQuotaTip': 'blank = use the provider-level value',
  'providers.save': 'Save and hot-reload',
  'providers.modelAdd': '+ Add model',
  'providers.modelInputPh': 'Model name, comma separated',
  'providers.removeModel': 'Remove',
  'providers.pickOne': 'Pick a provider on the left',
  'providers.meta': '{models} models · {keys} keys · {reqs} requests',
  'providers.noModels': 'No models yet — add one above',
  'providers.empty': 'No providers yet. Use “Add custom provider” in the top right corner.',
  'providers.formName': 'Name',
  'providers.formUrl': 'Base URL',
  'providers.formKey': 'API key (optional)',
  'providers.required': 'Name and Base URL are required',
  'providers.dup': 'That name already exists',
  'providers.saved': 'Saved and hot-reloaded',
  'providers.confirmDelete': 'Delete provider “{name}”? Its models and keys will be removed too.',
  'probe.never': 'Not probed yet', 'probe.rowOk': '{ok}/{n} models OK', 'probe.rowBad': '{kind} · {ok}/{n} OK',
  'probe.summary': '{ok}/{n} models OK', 'probe.runOne': 'Probe now', 'probe.runAll': 'Probe all',
  'probe.running': 'Probing…', 'probe.done': 'Probe finished', 'probe.failed': 'Probe failed: ',
  'probe.justNow': 'just now', 'probe.minAgo': '{n} min ago', 'probe.hourAgo': '{n} h ago', 'probe.dayAgo': '{n} d ago',
  'probe.banner': 'Health check: {ok}/{n} providers usable ({when})',
  'probe.kind.ok': 'usable', 'probe.kind.auth': 'invalid key', 'probe.kind.quota': 'rate limited',
  'probe.kind.missing': 'model missing', 'probe.kind.empty': 'empty reply', 'probe.kind.upstream': 'upstream error',
  'probe.kind.rejected': 'request rejected', 'probe.kind.timeout': 'timeout', 'probe.kind.neterr': 'network error',
  'probe.kind.skipped': 'skipped',
  'discover.fetch': 'Fetch models', 'discover.fetching': 'Fetching from upstream…',
  'discover.title': 'Pick models to enable',
  'discover.hint': '{n} models returned. Models already configured but missing upstream are kept.',
  'discover.all': 'All', 'discover.none': 'None', 'discover.search': 'Search model name…',
  'discover.count': '{n} / {total} selected', 'discover.save': 'Save selection',
  'discover.noMatch': 'No matching model',
  'discover.failed': 'Fetch failed: ', 'discover.empty': 'Upstream returned no models',
  'discover.noBase': 'Fill in the Base URL first', 'discover.nokey': 'Fill in an API key first',
  },
};

function t(key, vars) {
  let s = (I18N[lang] && I18N[lang][key]) || I18N.zh[key] || key;
  if (vars) {
    Object.keys(vars).forEach((k) => {
      s = s.split('{' + k + '}').join(String(vars[k]));
    });
  }
  return s;
}

/* ---------------- 基础工具 ---------------- */

function getToken() { return state.token || ''; }

function authHeaders() {
  const h = { 'Content-Type': 'application/json' };
  const token = getToken();
  if (token) h['Authorization'] = 'Bearer ' + token;
  return h;
}

async function api(path, opts = {}) {
  const resp = await fetch(path, Object.assign({}, opts, { headers: authHeaders() }));
  const text = await resp.text();
  let data = null;
  try { data = text ? JSON.parse(text) : null; } catch (e) { data = text; }
  if (!resp.ok) {
    const msg = (data && data.error && data.error.message) || text || resp.status;
    throw new Error(msg);
  }
  return data;
}

function esc(s) {
  return String(s == null ? '' : s).replace(/[&<>"']/g,
    (c) => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' }[c]));
}

function fmt(v, digits = 1) {
  return v ? Number(v).toFixed(digits) : '—';
}

/* ---------------- 语言与主题 ---------------- */

function applyLanguage(next) {
  lang = next === 'en' ? 'en' : 'zh';
  localStorage.setItem('ftr_lang', lang);
  document.documentElement.lang = lang === 'en' ? 'en' : 'zh-CN';

  document.querySelectorAll('[data-i18n]').forEach((el) => {
    el.textContent = t(el.dataset.i18n);
  });
  document.querySelectorAll('[data-i18n-ph]').forEach((el) => {
    el.placeholder = t(el.dataset.i18nPh);
  });

  const active = document.querySelector('.nav.active');
  if (active) $('pageTitle').textContent = t('page.' + active.dataset.page);
  if (!resultTouched) $('testResult').textContent = t('chat.waiting');
  if (state.status) renderStatus(state.status);
  if (state.config) renderConfig();
  $('cfgLanguage').value = lang;
}

function applyTheme(next) {
  theme = next === 'light' ? 'light' : 'dark';
  document.documentElement.dataset.theme = theme;
  localStorage.setItem('ftr_theme', theme);
  $('cfgTheme').value = theme;
}

/* ---------------- 页面切换 ---------------- */

function showPage(name) {
  document.querySelectorAll('.nav').forEach((b) => b.classList.toggle('active', b.dataset.page === name));
  document.querySelectorAll('.page').forEach((p) => p.classList.toggle('hidden', p.id !== 'page-' + name));
  $('pageTitle').textContent = t('page.' + name);
  if (name === 'console') loadStatus();
  if (name === 'logs') loadLogs();
  if (name === 'settings' && !state.config) loadConfig();
  if (name === 'models') { if (!state.config) loadConfig(); loadStatus(); }
}

/* ---------------- 概览 / 模型 ---------------- */

async function loadStatus() {
  try {
    const s = await api('/api/status');
    state.status = s;
    renderStatus(s);
  } catch (e) {
    // 远程访问且没填界面令牌时会 401：给出提示，引导去设置页填写
    if (String(e.message || '').indexOf('invalid api key') >= 0 && $('routePill')) {
      $('routePill').textContent = t('pill.needToken');
    }
  }
}

function renderStatus(s) {
  const models = s.models || [];
  const channels = s.channels || [];
  const enabled = channels.filter((c) => c.enabled).length;
  const totalReqs = models.reduce((a, m) => a + (m.reqs || 0), 0);

  $('footEndpoint').textContent = s.address;
  $('verText').textContent = 'v' + (s.version || '');

  $('statCards').innerHTML = [
    [t('stat.requests'), String(totalReqs), t('stat.requestsHint')],
    [t('stat.daySuccess'), String(s.day_success || 0), t('stat.daySuccessHint')],
    [t('stat.channels'), `${enabled}/${channels.length}`, t('stat.channelsHint')],
  ].map(([k, v, hint], i) => `
    <div class="card">
      <div class="k">${esc(k)}</div>
      <div class="v ${i === 0 ? 'green' : ''}">${esc(v)}</div>
      <div class="hint">${esc(hint)}</div>
    </div>`).join('');

  renderProbeBanner(channels);

  const mode = s.route_mode || 'auto-smart';
  if ($('routePill')) {
    $('routePill').innerHTML = `${esc(t('console.routeLabel'))}<b>${esc(mode)}</b>`;
  }

  const enabledChannels = channels
    .filter((c) => c.enabled)
    .sort((a, b) => (b.reqs || 0) - (a.reqs || 0));
  const totalTraffic = enabledChannels.reduce((a, c) => a + (c.reqs || 0), 0);
  $('channelList').innerHTML = enabledChannels.map((c, i) => {
    const reqs = c.reqs || 0;
    const errs = c.errs || 0;
    const succ = reqs ? ((reqs - errs) / reqs * 100) : null;
    const share = totalTraffic ? (reqs / totalTraffic * 100) : 0;
    const dayReqs = (c.keys || []).reduce((a, k) => a + (k.day_reqs || 0), 0);
    const ttft = c.ttft > 0 ? Math.round(c.ttft) + ' ms' : '—';
    const succTxt = succ == null ? '—' : succ.toFixed(1) + '%';
    const meta = [
      t('channel.modelsOnly', { n: (c.models || []).length }),
      t('channel.success', { p: succTxt }),
      t('channel.ttft', { ms: ttft }),
    ].join(' · ');
    const day = `${t('channel.dayReqs', { n: dayReqs })} · ${t('channel.shareShort', { p: share.toFixed(0) })}`;
    return `<div class="channel">
      <div class="ch-line">
        <div class="name"><span class="rank">#${i + 1}</span><span>${esc(c.name)}</span></div>
        <div class="chan-total"><b>${reqs.toLocaleString()}</b><span>${t('channel.total')}</span></div>
      </div>
      <div class="ch-line">
        <div class="chan-meta">${meta}</div>
        <div class="chan-day">${day}</div>
      </div>
    </div>`;
  }).join('') || `<div class="channel">${channels.length ? t('channel.noEnabled') : t('channel.empty')}</div>`;

  renderProviders(channels);

  const select = $('testModel');
  const current = select.value;
  const names = new Set(models.map((m) => m.name));
  const options = ['auto', 'auto-smart', 'auto-balance', 'auto-fast', ...Array.from(names).sort()];
  select.innerHTML = options.map((m) => {
    const label = m === 'auto' ? `auto · ${t('chat.defaultMode')}` : m;
    return `<option value="${esc(m)}">${esc(label)}</option>`;
  }).join('');
  if (options.includes(current)) select.value = current;
}



/* ---------------- 服务商（模型页：左侧列表 + 右侧详情） ---------------- */

// config 还没加载过时先拉一次，服务商增删改都要基于 state.channels
async function ensureConfig() {
  if (!state.config) await loadConfig();
}

function findChannel(name) {
  return state.channels.find((c) => c.name === name);
}

// 当前选中的服务商；保存后名字可能变，找不到就回落到第一个
function selectedChannel() {
  return findChannel(state.selected) || state.channels[0] || null;
}

// ---------- 体检探针：只读 /api/probe 的结果，探针本身不进路由指标 ----------

function probeItemsOf(name) {
  const rep = state.probe && state.probe.report;
  if (!rep || !rep.items) return [];
  return rep.items.filter((it) => it.channel === name);
}

// 单个服务商的体检汇总：全绿 / 部分可用 / 全挂
function probeSummary(name) {
  const items = probeItemsOf(name);
  if (!items.length) return null;
  const ok = items.filter((it) => it.ok).length;
  return { ok, total: items.length, bad: items.find((it) => !it.ok) || null, items };
}

function probeKindText(kind) {
  return t('probe.kind.' + (kind || 'skipped'));
}

function agoText(ms) {
  if (!ms) return '';
  const d = Math.max(0, Date.now() - ms);
  const min = Math.floor(d / 60000);
  if (min < 1) return t('probe.justNow');
  if (min < 60) return t('probe.minAgo', { n: min });
  const h = Math.floor(min / 60);
  if (h < 24) return t('probe.hourAgo', { n: h });
  return t('probe.dayAgo', { n: Math.floor(h / 24) });
}

async function loadProbe() {
  try {
    state.probe = await api('/api/probe');
  } catch (e) {
    state.probe = null;
  }
}

// 手动体检：channel 为空则扫全部（启动时的那次由后端自己做）
async function runProbe(channel) {
  const msg = detailMsg();
  if (msg) msg.textContent = t('probe.running');
  try {
    const q = channel ? '?channel=' + encodeURIComponent(channel) : '';
    const out = await api('/api/probe' + q, { method: 'POST' });
    state.probe = { report: out.report, running: out.running, enabled: true };
  } catch (e) {
    if (msg) msg.textContent = t('probe.failed') + (e.message || e);
    return;
  }
  renderProviders(state.channels);
  if (state.status) renderStatus(state.status);
}

// 详情页顶部的体检卡：绿/黄/红 + 失败原因原文（用户要能分清「模型名错了」还是「key 过期了」）
function probeCardHtml(ch) {
  const ps = probeSummary(ch.name);
  const rep = state.probe && state.probe.report;
  let cls = 'idle';
  let body = esc(t('probe.never'));
  let when = '';
  if (ps) {
    cls = ps.ok === ps.total ? 'ok' : (ps.ok > 0 ? 'warn' : 'bad');
    when = esc(agoText(rep && rep.at));
    body = esc(t('probe.summary', { ok: ps.ok, n: ps.total }));
    if (ps.bad) {
      const parts = [probeKindText(ps.bad.kind)];
      if (ps.bad.status) parts.push('HTTP ' + ps.bad.status);
      if (ps.bad.latency_ms) parts.push(ps.bad.latency_ms + ' ms');
      body += '<br><span class="probe-detail">' + esc(parts.join(' · ')) + '</span>';
      if (ps.bad.detail) body += '<br><span class="probe-detail">' + esc(ps.bad.detail) + '</span>';
    }
  }
  return `<div class="probe-card ${cls}">
      <div class="probe-text">${body}${when ? ` <span class="probe-when">${when}</span>` : ''}</div>
      <button class="small pv-probe" data-channel="${esc(ch.name)}">${t('probe.runOne')}</button>
    </div>`;
}

// 概览页横幅：今天几家能用（只在有结果且有不健康项时醒目）
function renderProbeBanner(channels) {
  const el = $('probeBanner');
  if (!el) return;
  const rep = state.probe && state.probe.report;
  const list = (channels || []).filter((c) => c.enabled);
  if (!rep || !rep.items || !list.length) {
    el.className = 'banner hidden';
    el.innerHTML = '';
    return;
  }
  let ok = 0;
  const dead = [];
  list.forEach((c) => {
    const ps = probeSummary(c.name);
    if (!ps) return;
    if (ps.ok === ps.total) ok++;
    else dead.push(c.name + '（' + probeKindText((ps.bad || {}).kind) + '）');
  });
  el.className = 'banner ' + (dead.length ? 'warn' : 'ok');
  el.innerHTML = `<span>${esc(t('probe.banner', { ok, n: list.length, when: agoText(rep.at) }))}</span>` +
    (dead.length ? `<span class="banner-sub">${esc(dead.join('、'))}</span>` : '');
}

// 左栏一行：状态点 + 名称 + 内置/自定义标记 + 概要 + 体检结果
function providerRow(c, active) {
  const models = (c.models || []).length;
  const badge = c.builtin
    ? `<span class="badge on">${t('providers.builtin')}</span>`
    : `<span class="badge">${t('providers.custom')}</span>`;
  const ps = probeSummary(c.name);
  let probe = `<span class="pv-row-meta">${esc(t('probe.never'))}</span>`;
  if (ps) {
    const cls = ps.ok === ps.total ? 'ok' : (ps.ok > 0 ? 'warn' : 'bad');
    const label = ps.ok === ps.total
      ? t('probe.rowOk', { ok: ps.ok, n: ps.total })
      : t('probe.rowBad', { kind: probeKindText((ps.bad || {}).kind), ok: ps.ok, n: ps.total });
    probe = `<span class="pv-row-meta ${cls}">${esc(label)}</span>`;
  }
  return `<button class="pv-row${active ? ' active' : ''}${c.enabled ? '' : ' off'}" data-name="${esc(c.name)}">
      <span class="dot ${c.enabled ? 'on' : 'off'}"></span>
      <span class="pv-row-body">
        <span class="pv-row-top">${esc(c.name)}${badge}</span>
        <span class="pv-row-meta">${esc(t('providers.meta', { models, keys: c.key_count || 0, reqs: c.reqs || 0 }))}</span>
        ${probe}
      </span>
    </button>`;
}

function renderProviders(channels) {
  const list = $('providerList');
  if (!list) return;
  if (!findChannel(state.selected)) {
    const first = channels.find((c) => c.enabled) || channels[0];
    state.selected = first ? first.name : '';
  }
  list.innerHTML = channels.length
    ? channels.map((c) => providerRow(c, c.name === state.selected)).join('')
    : `<div class="channel">${t('providers.empty')}</div>`;
  list.querySelectorAll('.pv-row').forEach((el) => {
    el.addEventListener('click', () => {
      if (state.selected === el.dataset.name) return;
      state.selected = el.dataset.name;
      renderProviders(state.channels);
    });
  });
  renderProviderDetail();
}

// ---------- 额度可视化：进度条 + 重置倒计时 ----------

// 倒计时统一成 12h 34m / 5m 20s 这种短格式，中英文都不需要额外词形
function fmtDur(sec) {
  const s0 = Math.max(0, Math.round(sec || 0));
  const h = Math.floor(s0 / 3600);
  const m = Math.floor((s0 % 3600) / 60);
  const s = s0 % 60;
  if (h > 0) return `${h}h ${m}m`;
  if (m > 0) return `${m}m ${s}s`;
  return `${s}s`;
}

// 额度条：用掉 80% 变黄、满了变红；没设上限时画成灰色空条
function quotaBar(used, limit) {
  if (!(limit > 0)) return `<div class="qbar"><i class="none"></i></div>`;
  const pct = Math.min(100, Math.round(((used || 0) / limit) * 100));
  const cls = pct >= 100 ? 'err' : (pct >= 80 ? 'warn' : '');
  return `<div class="qbar ${cls}"><i style="width:${pct}%"></i></div>`;
}

function quotaCell(used, limit) {
  const u = used || 0;
  const label = limit > 0 ? `${u} / ${limit}` : `${u} · ${t('quota.unlimited')}`;
  return `<div class="qwrap">${quotaBar(u, limit)}<span class="mono">${esc(label)}</span></div>`;
}

// 本分钟窗口的 rpm/tpm 用量：配了上限就显示 used/limit，没配只显示实际值
function minuteCell(k) {
  const rpm = k.rpm > 0 ? `${k.rpm_used || 0}/${k.rpm}` : String(k.rpm_used || 0);
  const tpm = k.tpm > 0 ? `${k.tpm_used || 0}/${k.tpm}` : String(k.tpm_used || 0);
  return `${esc(rpm)} rpm · ${esc(tpm)} tpm`;
}

// 右栏：可向下滚动的基础配置 + 模型增删 + key 池
function renderProviderDetail() {
  const box = $('providerDetail');
  if (!box) return;
  const ch = selectedChannel();
  if (!ch) {
    box.innerHTML = `<div class="channel">${t('providers.pickOne')}</div>`;
    return;
  }
  state.selected = ch.name;
  const models = (ch.models || []).slice();
  // key 统计与配额只在 /api/status 里（config 只有明文 key），按名字取同一份
  const stCh = ((state.status && state.status.channels) || []).find((x) => x.name === ch.name) || {};
  const chKeys = stCh.keys || [];
  const resetTxt = t('quota.resetIn', { t: fmtDur((state.status && state.status.quota_reset_sec) || 0) });
  const stats = (state.status && state.status.models) || [];
  const rows = models.map((m) => {
    const s = stats.find((x) => x.name === m) || {};
    const p = state.profiles[m] || null;
    let st = `<span class="badge on">${t('badge.normal')}</span>`;
    if (s.cooldown) st = `<span class="badge warn">${t('badge.cooling')}</span>`;
    else if (!s.reqs) st = `<span class="badge off">${t('badge.unused')}</span>`;
    return `<tr>
      <td class="mono">${esc(m)}</td>
      <td>${p ? esc(p.capability) : '—'}</td>
      <td class="mono">${p ? esc(p.speed_tier) : '—'}</td>
      <td>${fmt(s.ttft, 0)}</td>
      <td>${s.reqs || 0}</td>
      <td>${st}</td>
      <td><button class="small danger pv-mdel" data-model="${esc(m)}">${t('providers.removeModel')}</button></td>
    </tr>`;
  }).join('');
  // key 用量/配额来自 /api/status 的 channels[].keys；config 里只有明文 key，没有统计
  const keyRows = chKeys.map((k) => {
    let st = `<span class="badge on">${t('badge.normal')}</span>`;
    if (k.disabled) st = `<span class="badge err">${t('badge.disabled')}</span>`;
    else if (k.cooldown) st = `<span class="badge warn">${t('badge.cooldown')} ${esc(fmtDur(k.cooldown_sec))}</span>`;
    return `<tr>
      <td class="mono">${esc(k.id)}</td>
      <td>${quotaCell(k.day_reqs, k.rpd)}</td>
      <td>${quotaCell(k.day_tokens, k.tpd)}</td>
      <td class="mono small">${minuteCell(k)}</td>
      <td>${st}</td>
    </tr>`;
  }).join('');
  // 内置服务商只能停用/改 key，删除按钮置灰
  const del = ch.builtin
    ? `<button class="small pv-del" disabled title="${esc(t('providers.builtinTip'))}">${t('providers.delete')}</button>`
    : `<button class="small danger pv-del">${t('providers.delete')}</button>`;

  const probeCard = probeCardHtml(ch);
  box.innerHTML = `
    ${probeCard}
    <div class="detail-head">
      <div>
        <h3>${esc(ch.name)} ${ch.builtin ? `<span class="badge on">${t('providers.builtin')}</span>` : `<span class="badge">${t('providers.custom')}</span>`}</h3>
        <div class="sub mono">${esc(ch.base_url || '—')}</div>
      </div>
      <div class="row">
        <label class="check"><input class="pv-en" type="checkbox" ${ch.enabled ? 'checked' : ''}> ${t('providers.enable')}</label>
        ${del}
      </div>
    </div>

    <h4>${t('providers.basic')}</h4>
    <div class="grid-2">
      <label>${t('settings.name')}<input data-k="name" value="${esc(ch.name)}"></label>
      <label>${t('settings.baseUrl')}<input data-k="base_url" value="${esc(ch.base_url || '')}"></label>
      <label>${t('settings.apiKeys')}<input data-k="api_keys" value="${esc((ch.apiKeys || []).join(', '))}"></label>
      <label>${t('settings.rpm')}<input data-k="rpm" type="number" value="${ch.rpm || 0}"></label>
      <label>${t('settings.rpd')}<input data-k="rpd" type="number" value="${ch.rpd || 0}"></label>
      <label>${t('settings.tpm')}<input data-k="tpm" type="number" value="${ch.tpm || 0}"></label>
      <label>${t('settings.tpd')}<input data-k="tpd" type="number" value="${ch.tpd || 0}"></label>
    </div>

    <h4>${t('providers.models')} <button class="small pv-fetch">${t('discover.fetch')}</button></h4>
    <div class="row">
      <input id="pvModelInput" placeholder="${esc(t('providers.modelInputPh'))}">
      <button class="small pv-madd">${t('providers.modelAdd')}</button>
    </div>
    ${models.length
      ? `<table><tr><th>${t('table.model')}</th><th>${t('table.capability')}</th><th>${t('table.tier')}</th><th>${t('table.ttft')}</th><th>${t('table.requests')}</th><th>${t('table.status')}</th><th></th></tr>${rows}</table>`
      : `<div class="channel">${t('providers.noModels')}</div>`}

    ${models.length ? modelQuotaHtml(ch, models) : ''}

    <h4>${t('providers.keys')} <span class="pv-row-meta">${esc(resetTxt)}</span></h4>
    ${chKeys.length
      ? `<table><tr><th>${t('table.key')}</th><th>${t('table.quota')}</th><th>${t('table.dayTokens')}</th><th>${t('table.minute')}</th><th>${t('table.status')}</th></tr>${keyRows}</table>`
      : `<div class="channel">${t('table.keyEmpty')}</div>`}

    <div class="row pv-foot">
      <button class="primary pv-save">${t('providers.save')}</button>
      <span class="pv-msg"></span>
    </div>`;

  // 基础配置就地写回 state，保存时统一 POST
  box.querySelectorAll('input[data-k]').forEach((inp) => {
    inp.addEventListener('input', () => {
      const k = inp.dataset.k;
      if (k === 'api_keys') ch.apiKeys = splitList(inp.value);
      else if (['rpm', 'rpd', 'tpm', 'tpd'].includes(k)) ch[k] = Math.max(0, parseInt(inp.value, 10) || 0);
      else ch[k] = inp.value.trim();
    });
  });
  // 按模型配额就地写回：四项都空就把该模型从 model_quotas 里删掉，
  // 免得存下一个「全是 0」的条目，让人以为那是不限、其实是没覆盖
  box.querySelectorAll('input[data-mq]').forEach((inp) => {
    inp.addEventListener('input', () => {
      const model = inp.dataset.mq;
      if (!ch.model_quotas) ch.model_quotas = {};
      const q = Object.assign({}, ch.model_quotas[model] || {});
      q[inp.dataset.mqk] = Math.max(0, parseInt(inp.value, 10) || 0);
      if (['rpm', 'rpd', 'tpm', 'tpd'].some((k) => q[k] > 0)) ch.model_quotas[model] = q;
      else delete ch.model_quotas[model];
    });
  });
  box.querySelector('.pv-en').addEventListener('change', async (e) => {
    ch.enabled = e.target.checked;
    await persistProviders(box.querySelector('.pv-msg'));
    renderProviders(state.channels);
  });
  const delBtn = box.querySelector('.pv-del');
  if (delBtn && !delBtn.disabled) delBtn.addEventListener('click', () => deleteProvider(ch.name));
  box.querySelector('.pv-madd').addEventListener('click', () => addModelToProvider(ch));
  box.querySelector('.pv-fetch').addEventListener('click', () => fetchModelList(ch));
  $('pvModelInput').addEventListener('keydown', (e) => {
    if (e.key === 'Enter') addModelToProvider(ch);
  });
  box.querySelectorAll('.pv-mdel').forEach((b) => {
    b.addEventListener('click', () => removeModelFromProvider(ch, b.dataset.model));
  });
  const probeBtn = box.querySelector('.pv-probe');
  if (probeBtn) probeBtn.addEventListener('click', () => runProbe(ch.name));
  box.querySelector('.pv-save').addEventListener('click', async () => {
    const msg = box.querySelector('.pv-msg');
    if (await persistProviders(msg)) renderProviders(state.channels);
  });
}

// 按模型配额表：只写想覆盖的字段，其余留空即沿用渠道级
function modelQuotaHtml(ch, models) {
  const mq = ch.model_quotas || {};
  const cell = (m, k) => {
    const v = ((mq[m] || {})[k]) || '';
    return `<td><input class="mq-in" data-mq="${esc(m)}" data-mqk="${k}" type="number" min="0" placeholder="—" value="${v}"></td>`;
  };
  const rows = models.map((m) => `<tr><td class="mono">${esc(m)}</td>${cell(m, 'rpm')}${cell(m, 'rpd')}${cell(m, 'tpm')}${cell(m, 'tpd')}</tr>`).join('');
  return `<h4>${t('providers.modelQuota')} <span class="pv-row-meta">${t('providers.modelQuotaTip')}</span></h4>
    <table class="mq-table"><tr><th>${t('table.model')}</th><th>RPM</th><th>RPD</th><th>TPM</th><th>TPD</th></tr>${rows}</table>`;
}

function detailMsg() {
  return document.querySelector('#providerDetail .pv-msg');
}

// 给服务商加模型，同时补一条默认画像，否则路由排序里没有分数
function addModelToProvider(ch) {
  const input = $('pvModelInput');
  const list = splitList(input.value);
  if (!list.length) return;
  list.forEach((m) => {
    if (!ch.models.includes(m)) ch.models.push(m);
    if (!state.profiles[m]) state.profiles[m] = { capability: 70, speed_tier: 'medium' };
  });
  input.value = '';
  persistProviders(detailMsg()).then(() => renderProviders(state.channels));
}

function removeModelFromProvider(ch, model) {
  ch.models = (ch.models || []).filter((m) => m !== model);
  persistProviders(detailMsg()).then(() => renderProviders(state.channels));
}

// 写回 config.json 后重载配置与状态，保证列表与详情数据一致
async function persistProviders(msgEl) {
  try {
    await api('/api/config', { method: 'POST', body: JSON.stringify(configPayload()) });
    await loadConfig();
    await loadStatus();
    if (msgEl) msgEl.innerHTML = `<span class="badge on">${t('providers.saved')}</span>`;
    return true;
  } catch (e) {
    if (msgEl) msgEl.innerHTML = `<span class="badge err">${esc(e.message)}</span>`;
    return false;
  }
}
/* ---- 从上游拉取模型清单（勾选后整体写回这个服务商的模型列表） ---- */

let mm = { channel: '', all: [], checked: new Set() };

async function fetchModelList(ch) {
  const msg = detailMsg();
  if (!ch.base_url) {
    if (msg) msg.innerHTML = `<span class="badge err">${esc(t('discover.noBase'))}</span>`;
    return;
  }
  if (!(ch.apiKeys || []).length) {
    if (msg) msg.innerHTML = `<span class="badge err">${esc(t('discover.nokey'))}</span>`;
    return;
  }
  if (msg) msg.textContent = t('discover.fetching');
  try {
    const out = await api('/api/models?channel=' + encodeURIComponent(ch.name));
    const ids = out.models || [];
    if (!ids.length) {
      if (msg) msg.innerHTML = `<span class="badge warn">${esc(t('discover.empty'))}</span>`;
      return;
    }
    if (msg) msg.textContent = '';
    openModelPicker(ch, ids);
  } catch (e) {
    // 上游的原话最有诊断价值（401 / 429 / 不支持 /v1/models），原样展示
    if (msg) msg.innerHTML = `<span class="badge err">${esc(t('discover.failed') + (e.message || e))}</span>`;
  }
}

function openModelPicker(ch, ids) {
  mm = {
    channel: ch.name,
    all: ids,
    checked: new Set((ch.models || []).filter((m) => ids.includes(m))),
  };
  $('mmSearch').value = '';
  $('mmMsg').innerHTML = '';
  $('mmHint').textContent = t('discover.hint', { n: ids.length });
  renderModelPicker();
  $('modelsModal').classList.remove('hidden');
  $('mmSearch').focus();
}

function closeModelPicker() {
  $('modelsModal').classList.add('hidden');
}

function renderModelPicker() {
  const q = $('mmSearch').value.trim().toLowerCase();
  const list = mm.all.filter((m) => !q || m.toLowerCase().includes(q));
  $('mmList').innerHTML = list.length
    ? list.map((m) => `<label class="mm-row"><input type="checkbox" data-id="${esc(m)}" ${mm.checked.has(m) ? 'checked' : ''}><span class="mono">${esc(m)}</span></label>`).join('')
    : `<div class="channel">${esc(t('discover.noMatch'))}</div>`;
  $('mmList').querySelectorAll('input[data-id]').forEach((el) => {
    el.addEventListener('change', () => {
      if (el.checked) mm.checked.add(el.dataset.id);
      else mm.checked.delete(el.dataset.id);
      updateModelPickerCount();
    });
  });
  updateModelPickerCount();
}

function updateModelPickerCount() {
  $('mmCount').textContent = t('discover.count', { n: mm.checked.size, total: mm.all.length });
}

async function saveModelPicker() {
  const ch = findChannel(mm.channel);
  if (!ch) { closeModelPicker(); return; }
  const upstream = new Set(mm.all);
  // 上游清单里没有的已配置模型一律保留：可能是别名，删掉就再也想不起来原本写了什么
  const kept = (ch.models || []).filter((m) => !upstream.has(m) || mm.checked.has(m));
  const added = mm.all.filter((m) => mm.checked.has(m) && !kept.includes(m));
  ch.models = kept.concat(added);
  added.forEach((m) => {
    if (!state.profiles[m]) state.profiles[m] = { capability: 70, speed_tier: 'medium' };
  });
  if (await persistProviders($('mmMsg'))) {
    closeModelPicker();
    renderProviders(state.channels);
  }
}


async function deleteProvider(name) {
  await ensureConfig();
  const ch = findChannel(name);
  if (!ch || ch.builtin) return; // 内置服务商不给删
  if (!window.confirm(t('providers.confirmDelete', { name }))) return;
  state.channels = state.channels.filter((c) => c.name !== name);
  if (state.selected === name) state.selected = '';
  await persistProviders();
  renderProviders(state.channels);
}

/* ---- 添加自定义服务商（弹窗） ---- */

function openAddProvider() {
  ['pvName', 'pvUrl', 'pvKey'].forEach((id) => { $(id).value = ''; });
  $('pvEnabled').checked = true;
  $('pvMsg').innerHTML = '';
  $('providerModal').classList.remove('hidden');
  $('pvName').focus();
}

function closeAddProvider() {
  $('providerModal').classList.add('hidden');
  $('pvMsg').innerHTML = '';
}

// 弹窗只收基础配置；模型留到右侧详情页里加
async function addProvider() {
  const msg = $('pvMsg');
  const name = $('pvName').value.trim();
  const base = $('pvUrl').value.trim();
  const key = $('pvKey').value.trim();
  if (!name || !base) {
    msg.innerHTML = `<span class="badge err">${t('providers.required')}</span>`;
    return;
  }
  await ensureConfig();
  if (findChannel(name)) {
    msg.innerHTML = `<span class="badge err">${t('providers.dup')}</span>`;
    return;
  }
  state.channels.push({
    name, base_url: base, apiKeys: key ? [key] : [], models: [],
    enabled: $('pvEnabled').checked, builtin: false, rpm: 0, rpd: 0, tpm: 0,
  });
  state.selected = name;
  if (await persistProviders(msg)) {
    closeAddProvider();
    renderProviders(state.channels);
  }
}
/* ---------------- Chat ---------------- */

function elapsed(t0) { return Math.round(performance.now() - t0) + ' ms'; }

async function sendTest() {
  const model = $('testModel').value;
  const content = $('testInput').value.trim();
  const box = $('testResult');
  if (!content) { box.textContent = t('chat.noInput'); return; }

  resultTouched = true;
  const stream = $('testStream').checked;
  const t0 = performance.now();
  box.textContent = t('chat.sending');
  try {
    const resp = await fetch('/v1/chat/completions', {
      method: 'POST',
      headers: authHeaders(),
      body: JSON.stringify({ model, messages: [{ role: 'user', content }], stream }),
    });
    const route = resp.headers.get('X-FreeToken-Route') || '—';
    const meta = (code) => t('chat.http', { code, route, ms: elapsed(t0) });

    if (!resp.ok) {
      const text = await resp.text();
      box.innerHTML = `<div class="meta">${esc(meta(resp.status))}</div>` + esc(text);
      return;
    }

    let body = '';
    if (stream) {
      const reader = resp.body.getReader();
      const dec = new TextDecoder();
      let pending = '';
      let text = '';
      const paint = () => {
        box.innerHTML = `<div class="meta">${esc(meta(200))} · ${esc(t('chat.stream'))}</div>`
          + esc(text || t('chat.sending'));
      };
      while (true) {
        const { done, value } = await reader.read();
        if (done) break;
        pending += dec.decode(value, { stream: true });
        let nl;
        while ((nl = pending.indexOf('\n')) >= 0) {
          const line = pending.slice(0, nl).trim();
          pending = pending.slice(nl + 1);
          if (line.indexOf('data:') !== 0) continue;
          const payload = line.slice(5).trim();
          if (!payload || payload === '[DONE]') continue;
          body += payload + '\n';
          try {
            const chunk = JSON.parse(payload);
            (chunk.choices || []).forEach((c) => {
              const delta = c.delta || c.message || {};
              if (typeof delta.content === 'string') text += delta.content;
              else if (Array.isArray(delta.content)) {
                delta.content.forEach((p) => { if (p && typeof p.text === 'string') text += p.text; });
              }
            });
          } catch (err) { /* 非 JSON 帧忽略，原始内容仍保留在 body 里 */ }
        }
        paint();
      }
      box.innerHTML = `<div class="meta">${esc(meta(200))} · ${esc(t('chat.stream'))}</div>`
        + esc(text || body || t('chat.emptyResponse'));
      return;
    }
    body = await resp.text();
    box.innerHTML = `<div class="meta">${esc(meta(200))}</div>` + esc(body);
  } catch (e) {
    box.textContent = t('chat.requestFailed') + e.message;
  }
}

/* ---------------- Logs ---------------- */

async function loadLogs() {
  try {
    const d = await api('/api/logs?lines=300');
    const lines = d.lines || [];
    $('logBox').textContent = lines.length ? lines.join('\n') : t('logs.empty');
    $('logBox').scrollTop = $('logBox').scrollHeight;
  } catch (e) {
    $('logBox').textContent = t('logs.failed') + e.message;
  }
}

function toggleLogsAuto() {
  if (state.logTimer) { clearInterval(state.logTimer); state.logTimer = null; }
  if ($('logsAuto').checked) state.logTimer = setInterval(loadLogs, 2000);
}

function updateRouteModeDesc() {
  const m = $('cfgRouteMode').value || 'auto-smart';
  const map = {
    'auto-smart': 'route.desc.smart',
    'auto-balance': 'route.desc.balance',
    'auto-fast': 'route.desc.fast',
  };
  $('routeModeDesc').textContent = t(map[m] || 'route.desc.smart');
}

/* ---------------- Settings ---------------- */

async function loadConfig() {
  const cfg = await api('/api/config');
  state.config = cfg;
  $('cfgListen').value = cfg.listen || '127.0.0.1';
  $('cfgPort').value = cfg.port || 34567;
  $('cfgToken').value = cfg.auth_token || '';
  $('cfgUiToken').value = state.token || '';
  $('cfgOpenBrowser').checked = cfg.open_browser !== false;
  $('cfgRouteMode').value = cfg.route_mode || 'auto-smart';
  updateRouteModeDesc();
  state.channels = (cfg.channels || []).map((c) => Object.assign({}, c, {
    apiKeys: (c.api_keys && c.api_keys.length ? c.api_keys : (c.api_key ? [c.api_key] : [])).slice(),
    models: (c.models || []).slice(),
    enabled: !!c.enabled,
    rpm: c.rpm || 0, rpd: c.rpd || 0, tpm: c.tpm || 0, tpd: c.tpd || 0,
    model_quotas: Object.assign({}, c.model_quotas || {}),
  }));
  state.profiles = Object.assign({}, cfg.profiles || {});
  if (cfg.language) applyLanguage(cfg.language);
  if (cfg.theme) applyTheme(cfg.theme);
  renderConfig();
}

function renderConfig() {
  const pb = $('cfgProfiles');
  pb.innerHTML = '';
  Object.keys(state.profiles).sort().forEach((m) => pb.appendChild(profileRow(m, state.profiles[m])));
  if (!Object.keys(state.profiles).length) {
    pb.innerHTML = `<div class="cfg-channel">${t('settings.noProfiles')}</div>`;
  }
}

function profileRow(name, p) {
  const row = document.createElement('div');
  row.className = 'cfg-channel';
  row.style.display = 'flex';
  row.style.gap = '12px';
  row.style.alignItems = 'flex-end';
  row.innerHTML = `
    <label style="flex:2">${t('settings.profileName')}<input class="p-name" value="${esc(name)}"></label>
    <label style="flex:1">${t('settings.profileCap')}<input class="p-cap" type="number" value="${p.capability || 0}"></label>
    <label style="flex:1">${t('settings.profileTier')}
      <select class="p-tier">
        ${['ultra', 'fast', 'medium', 'slow'].map((x) => `<option ${p.speed_tier === x ? 'selected' : ''}>${x}</option>`).join('')}
      </select></label>
    <button class="danger small p-del">${t('settings.delete')}</button>`;

  const inName = row.querySelector('.p-name');
  const inCap = row.querySelector('.p-cap');
  const inTier = row.querySelector('.p-tier');

  const apply = () => {
    if (!inName.value.trim()) return;
    delete state.profiles[name];
    state.profiles[inName.value.trim()] = {
      capability: Math.max(0, Math.min(100, parseInt(inCap.value, 10) || 0)),
      speed_tier: inTier.value,
    };
  };
  inName.addEventListener('input', apply);
  inCap.addEventListener('input', apply);
  inTier.addEventListener('change', apply);
  row.querySelector('.p-del').addEventListener('click', () => {
    delete state.profiles[name];
    renderConfig();
  });
  return row;
}

function splitList(s) {
  return s.split(',').map((x) => x.trim()).filter(Boolean);
}

// 组装提交给 /api/config 的载荷（设置页与模型页共用）
function configPayload() {
  return {
    listen: $('cfgListen').value.trim() || '127.0.0.1',
    port: parseInt($('cfgPort').value, 10) || 34567,
    auth_token: $('cfgToken').value.trim(),
    open_browser: $('cfgOpenBrowser').checked,
    language: lang,
    theme: theme,
    route_mode: $('cfgRouteMode').value || 'auto-smart',
    channels: state.channels.map((c) => ({
      name: c.name.trim(),
      base_url: c.base_url.trim(),
      api_keys: c.apiKeys,
      models: c.models,
      enabled: !!c.enabled,
      builtin: !!c.builtin,
      rpm: c.rpm || 0, rpd: c.rpd || 0, tpm: c.tpm || 0, tpd: c.tpd || 0,
      // 空覆盖项不提交：omitempty 只在为空 map 时省掉，留着「四项全 0」的条目没意义
      model_quotas: Object.assign({}, c.model_quotas || {}),
    })),
    profiles: state.profiles,
    // 探针配置界面不改，但保存时不能丢：丢了等于悄悄把用户关掉的探针又打开
    probe: (state.config && state.config.probe) || undefined,
  };
}

async function saveConfig() {
  const cfg = configPayload();
  try {
    await api('/api/config', { method: 'POST', body: JSON.stringify(cfg) });
    state.token = cfg.auth_token || localStorage.getItem('ftr_token') || '';
    $('cfgMsg').innerHTML = `<span class="badge on">${t('settings.saved')}</span>`;
    await loadStatus();
  } catch (e) {
    $('cfgMsg').innerHTML = `<span class="badge err">${t('settings.saveFailed')}${esc(e.message)}</span>`;
  }
}

/* ---------------- 初始化 ---------------- */

document.querySelectorAll('.nav').forEach((btn) => {
  btn.addEventListener('click', () => showPage(btn.dataset.page));
});


$('testSend').addEventListener('click', sendTest);
$('testClear').addEventListener('click', () => {
  resultTouched = false;
  $('testResult').textContent = t('chat.waiting');
  $('testInput').focus();
});

$('logsRefresh').addEventListener('click', loadLogs);
$('logsAuto').addEventListener('change', toggleLogsAuto);

$('cfgLanguage').addEventListener('change', () => applyLanguage($('cfgLanguage').value));
$('cfgTheme').addEventListener('change', () => applyTheme($('cfgTheme').value));
$('cfgRouteMode').addEventListener('change', updateRouteModeDesc);

$('cfgUiToken').addEventListener('input', () => {
  // 界面令牌只存在本浏览器，不写回 config.json
  const v = $('cfgUiToken').value.trim();
  state.token = v;
  if (v) localStorage.setItem('ftr_token', v);
  else localStorage.removeItem('ftr_token');
  if (v) loadStatus();
});

$('cfgAddProfile').addEventListener('click', () => {
  let n = Object.keys(state.profiles).length + 1;
  let name = `new-model-${n}`;
  while (state.profiles[name]) name = `new-model-${++n}`;
  state.profiles[name] = { capability: 70, speed_tier: 'medium' };
  renderConfig();
});

$('providerAdd').addEventListener('click', openAddProvider);
$('probeAll').addEventListener('click', () => runProbe(''));
$('pvSave').addEventListener('click', addProvider);
$('pvCancel').addEventListener('click', closeAddProvider);
$('pvClose').addEventListener('click', closeAddProvider);
$('mmSave').addEventListener('click', saveModelPicker);
$('mmCancel').addEventListener('click', closeModelPicker);
$('mmClose').addEventListener('click', closeModelPicker);
$('mmSearch').addEventListener('input', renderModelPicker);
$('mmAll').addEventListener('click', () => { mm.all.forEach((m) => mm.checked.add(m)); renderModelPicker(); });
$('mmNone').addEventListener('click', () => { mm.checked.clear(); renderModelPicker(); });
$('modelsModal').addEventListener('click', (e) => {
  if (e.target.id === 'modelsModal') closeModelPicker();
});
$('providerModal').addEventListener('click', (e) => {
  if (e.target.id === 'providerModal') closeAddProvider();
});
$('cfgSave').addEventListener('click', saveConfig);

// 远程访问时界面令牌只存在本浏览器；本机则由 bootstrap 从 config.json 读
if (localStorage.getItem('ftr_token')) state.token = localStorage.getItem('ftr_token');
applyLanguage(localStorage.getItem('ftr_lang') || 'zh');
applyTheme(localStorage.getItem('ftr_theme') || 'dark');

// 启动时从 config.json 恢复语言/主题（localStorage 只负责首屏不闪）
async function bootstrap() {
  try {
  await loadProbe();
    const cfg = await api('/api/config');
    // 本机可直接读到 auth_token；远程访问时读不到，用设置页填的界面令牌
    if (!state.token && cfg.auth_token) state.token = cfg.auth_token;
    if (cfg.language) applyLanguage(cfg.language);
    if (cfg.theme) applyTheme(cfg.theme);
  } catch (e) { /* 鉴权或首次启动时忽略 */ }
  await loadStatus();
}

bootstrap();

// 概览页可见时每 5 秒刷新状态，保证「当日请求成功数」等指标准实时
setInterval(() => {
  if (!$('page-console').classList.contains('hidden')) loadStatus();
}, 5000);
