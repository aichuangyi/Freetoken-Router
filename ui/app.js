/* FreeToken Router 桌面界面逻辑：Console / Models / Chat / Logs / Settings */

const $ = (id) => document.getElementById(id);

const state = {
  status: null,
  config: null,
  token: (typeof localStorage !== 'undefined' && localStorage.getItem('ftr_token')) || '',
  channels: [],
  selected: '',
  logTimer: null,
  // v1.5.0 L1 模型族优先级：priority=编辑副本，priorityResolved=服务端解析的实存族快照（提交前裁剪用）
  priority: [],
  priorityResolved: [],
  priorityDirty: false,
  familyTiers: {},
};

let lang = 'zh';
let theme = 'dark';
let resultTouched = false;

/* ---------------- 文案字典 ---------------- */

const I18N = {
  zh: {
    'nav.console': '概览', 'nav.models': '模型', 'nav.chat': '对话', 'nav.logs': '日志', 'nav.settings': '设置',
    'page.console': '概览', 'page.models': '模型', 'page.chat': '对话', 'page.logs': '日志', 'page.settings': '设置',
    'pill.api': 'API', 'pill.live': '在线', 'pill.authOn': '鉴权开启', 'pill.authOff': '本机', 'pill.needToken': '需要管理口令',
    'token.placeholder': '访问令牌（设了 auth_token 时必填）',
    'foot.endpoint': '调用地址',
    'foot.copy': '复制', 'foot.copied': '已复制', 'foot.copyFail': '复制失败',
    'console.sub': '{enabled}/{total} 个服务商在线 · {models} 个模型 · 端点 {addr}',
    'console.historyTitle': '近 7 天调用情况',
    'console.historyHint': '按模型族着色，悬停看请求数与 token；日期按 UTC 天切',
    'console.historyEmpty': '最近 7 天还没有成功调用',
    'console.otherFamily': '其他',
  'console.channels': '服务商',
    'settings.clientEntry': '客户端这样填',
    'settings.clientLocal': '本机访问', 'settings.clientOther': '其他设备访问',
    'settings.clientApiKey': 'API Key', 'settings.clientKeyEmpty': '（点保存后生成）',
    'settings.clientLanMissing': '没探测到本机局域网地址，其他电脑请先用 ipconfig 查本机 IPv4 再拼 http://IP:端口/v1',
    'settings.clientLanPending': '还没保存：点「保存」后，这里会显示其他设备要填的地址',
    'settings.clientModel': '模型', 'settings.clientKeyHint': 'API Key 可随意填写',
    'settings.clientRegister': '注册获取',
    'stat.requests': '总请求', 'stat.requestsHint': '累计（含失败）',
    'stat.daySuccess': '当日请求', 'stat.daySuccessHint': '今日累计（含失败）',
    'stat.okFail': '成功 {ok} · 失败 {fail}',
  'stat.channels': '服务商', 'stat.channelsHint': '启用 / 总数',
    'models.keys': 'Key',
    'table.model': '模型',
    'table.requests': '请求', 'table.status': '状态',
    'table.modelEmpty': '还没有模型',
    'badge.on': '启用', 'badge.off': '停用', 'badge.normal': '正常',
  'badge.cooling': '冷却中', 'badge.unused': '未使用', 'badge.disabled': '禁用', 'badge.cooldown': '冷却',
  'badge.errs': '{n} 次失败',
    'badge.cold': '数据积累中',
    'badge.keyDisabled': '{n} key 禁用', 'badge.keyCooling': '{n} key 冷却',
    'channel.models': '{n} 个模型 · {k} 把 key', 'channel.dayReqs': '当日 {n} 次请求',
    'channel.empty': '还没有配置服务商，去「模型」页添加',
    'channel.noEnabled': '没有已启用的服务商（去「模型」页启用）',
    'channel.modelsOnly': '{n} 个模型', 'channel.shareShort': '{p}% 份额',
    'channel.total': '次上游尝试',
    'channel.success': '上游成功率 {p}',
    'channel.ttft': '首token {ms}',
    'channel.tokens': '共 {n} tokens',
  'chat.sub': '直接发一条消息，看它实际路由到哪个服务商。',
    'chat.placeholder': '输入内容，例如：帮我把这段文案翻译成英文',
    'chat.stream': '流式', 'chat.send': '发送', 'chat.clear': '清空',
    'chat.waiting': '等待发送…', 'chat.sending': '发送中…', 'chat.noInput': '请输入内容', 'chat.emptyResponse': '（上游返回空响应）',
    'chat.requestFailed': '请求失败：', 'chat.http': 'HTTP {code} · 路由 {route} · {ms}',
    'chat.gateway': '网关自动选服务商',
    'logs.refresh': '刷新', 'logs.auto': '自动刷新（2s）', 'logs.recent': '显示最近 300 行',
    'logs.loading': '加载中…', 'logs.empty': '(日志为空)', 'logs.failed': '读取失败：',
    'settings.appearance': '外观', 'settings.language': '界面语言', 'settings.theme': '主题',
    'theme.dark': '暗色', 'theme.light': '亮色',
    'settings.service': '服务', 'settings.listen': '访问范围', 'settings.port': '端口',
    'settings.listenLocal': '仅本机', 'settings.listenLan': '局域网其他设备也能访问',
    'settings.listenCustom': '配置里设的：{v}',
    'settings.token': '访问令牌（必填）', 'settings.openWindow': '启动时打开桌面窗口',
    'settings.uiToken': '管理口令（可选）', 'settings.uiTokenPh': '只保存在本浏览器',
    'settings.uiTokenHint': '只有从局域网其他设备打开本界面时才需要填：填访问令牌（或另设的 admin_token）才能改配置。本机打开不需要。',
    'settings.update': '更新', 'settings.autoUpdate': '启动时自动更新', 'settings.ghStarTitle': '如果这个项目对你有帮助，欢迎在 GitHub 上给我点个 Star', 'settings.ghStarBtn': 'Star on GitHub',
    'settings.autoStart': '随系统开机启动', 'settings.autoStartFailed': '开机启动设置失败，请检查系统权限',
    'update.current': '当前版本', 'update.latest': '最新 {v}', 'update.check': '检查更新',
    'update.checking': '正在检查…', 'update.upToDate': '已是最新',
    'update.now': '立即更新', 'update.applying': '正在下载并替换，完成后窗口会自动重启',
    'update.failed': '更新失败：',
    'update.lockTitle': '正在升级，请稍候…',
    'update.lockHint': '正在下载并替换程序文件，完成后窗口会自动用新版本重启。这期间请勿关闭窗口或退出程序。',
    'update.lockFailedTitle': '升级没有完成',
    'update.lockFailedHint': '程序文件没有被替换，当前仍在旧版本上运行，可以继续使用。',
    'update.lockClose': '知道了',
    'settings.tokenGen': '生成', 'settings.tokenPh': '点击生成令牌',
    'settings.channels': '服务商', 'settings.addChannel': '+ 添加服务商',
    'settings.save': '保存', 'settings.saved': '已保存并热重载', 'settings.saveFailed': '保存失败：', 'settings.tokenStale': '本机令牌已过期，正在自动重新加载…',
    'settings.delete': '删除', 'settings.name': '名称', 'settings.baseUrl': 'Base URL',
    'settings.apiKeys': 'API Keys', 'settings.models': '模型（逗号分隔）',
    'settings.rpm': 'RPM（0=不限）', 'settings.rpd': 'RPD（0=不限）', 'settings.tpm': 'TPM（0=不限）', 'settings.tpd': 'TPD（0=不限）',
    'settings.enable': '启用',
    'settings.newChannel': '新服务商',
  'common.refresh': '刷新', 'common.cancel': '取消',
  'providers.title': '模型服务商',
  'providers.sub': '列表顺序就是调用顺序：越靠上的越优先先用，额度用完或故障才降级到下一个；内置服务商不可删除。',
  'providers.add': '+ 添加自定义服务商',
  'providers.addTitle': '添加自定义服务商',
  'providers.addHint': '这里只填基础配置，模型在右侧详情页里增删修改。',
  'providers.addSave': '添加',
  'providers.enableNow': '添加后立即启用',
  'providers.builtin': '内置',
  'providers.custom': '自定义',
  'providers.builtinTip': '内置服务商不可删除',
  'providers.enable': '启用', 'providers.enabled': '已启用',
  'providers.delete': '删除',
  'providers.models': '模型',
  'providers.save': '保存',
  'providers.modelAdd': '+ 添加模型',
  'providers.modelInputPh': '模型名，多个用逗号分隔',
  'providers.removeModel': '移除',
  'providers.pickOne': '左侧选一个服务商',
  'providers.meta': '{models} 个模型',
  'providers.moveUp': '上移（优先使用）',
  'providers.moveDown': '下移',
  'providers.l3Noop': '同一渠道里每个模型族只有一个模型时不显示 ▲▼：这些模型的先后由「模型优先级」里的族顺序决定。',
  'providers.realReq': '实际请求：',
  'providers.noModels': '未配置模型，先在上面添加',
  'providers.enableNoModels': '还没有模型：请先在上方添加或拉取模型',
  'providers.empty': '还没有服务商，点下方「添加自定义服务商」开始。',
  'providers.formName': '名称',
  'providers.formUrl': 'Base URL',
  'providers.formKey': 'API Key（可留空）',
  'providers.required': '名称和 Base URL 必填',
  'providers.dup': '名称已存在，换一个',
  'providers.saved': '已保存并热重载',
  'providers.unsavedLeave': '当前服务商有未保存的修改。确定＝保存并离开，取消＝不保存直接离开',
  'providers.confirmDelete': '确定删除服务商「{name}」？其下的模型与 Key 会一起移除。',
  'discover.fetch': '拉取模型清单', 'discover.fetching': '正在向上游拉取…',
  'discover.title': '选择要启用的模型',
  'discover.hint': '上游返回 {n} 个模型；勾选后保存。上游清单里没有的已配置模型会保留。',
    'discover.all': '全选', 'discover.none': '清空', 'discover.search': '搜索模型名…', 'discover.allFiltered': '全选筛选结果（{n}）',
  'discover.count': '已选 {n} / {total}', 'discover.save': '保存勾选',
  'discover.noMatch': '没有匹配的模型',
  'discover.failed': '拉取失败：', 'discover.empty': '上游没返回任何模型',
  'discover.noBase': '先填 Base URL 再拉取', 'discover.nokey': '先填 API Key 再拉取',
  'discover.needSave': '保存失败，没敢继续拉取',
    'priority.title': '模型优先级',
    'priority.hint': '从上到下即调用顺序；同名模型跨服务商一起排。',
    'priority.reset': '恢复默认',
    'priority.moveUp': '上移（更优先）',
    'priority.moveDown': '下移',
    'priority.pin': '置顶',
    'priority.tier0': '旗舰',
    'priority.tier1': '主力',
    'priority.tier2': '轻量',
    'priority.tier3': '非对话',
    'priority.tier9': '其他',
    'priority.unknown': '未收录：可置顶，默认排最后',
    'priority.noAuto': '{n} 个渠道 · 不参与自动路由',
    'priority.providers': '{n} 个渠道',
    'priority.stickyNote': '当前会话优先沿用上次的模型；已置顶前三的模型不受此影响。',
    'priority.rawName': '原始名',
    'priority.resetConfirm': '恢复默认会清空当前自定义顺序，确定？',
  },
  en: {
    'nav.console': 'Console', 'nav.models': 'Models', 'nav.chat': 'Chat', 'nav.logs': 'Logs', 'nav.settings': 'Settings',
    'page.console': 'Console', 'page.models': 'Models', 'page.chat': 'Chat', 'page.logs': 'Logs', 'page.settings': 'Settings',
    'pill.api': 'API', 'pill.live': 'Live', 'pill.authOn': 'auth on', 'pill.authOff': 'local', 'pill.needToken': 'admin password required',
    'token.placeholder': 'Access token (required if auth_token is set)',
    'foot.endpoint': 'Endpoint',
    'foot.copy': 'Copy', 'foot.copied': 'Copied', 'foot.copyFail': 'Failed',
    'console.sub': '{enabled}/{total} providers online · {models} models · endpoint {addr}',
    'console.historyTitle': 'Last 7 days usage',
    'console.historyHint': 'colored by model family; hover for requests and tokens; days are UTC',
    'console.historyEmpty': 'No successful requests in the last 7 days',
    'console.otherFamily': 'Other',
    'console.channels': 'Providers',
    'settings.clientEntry': 'Fill in your client:',
    'settings.clientLocal': 'This machine', 'settings.clientOther': 'Other devices',
    'settings.clientApiKey': 'API Key', 'settings.clientKeyEmpty': '(generated on save)',
    'settings.clientLanMissing': 'No LAN address detected — run ipconfig on this machine and use http://IP:port/v1',
    'settings.clientLanPending': 'Not saved yet: click “Save” and the address for other devices will appear here',
    'settings.clientModel': 'Model', 'settings.clientKeyHint': 'API Key can be any value',
    'settings.clientRegister': 'Register',
    'stat.requests': 'Total requests', 'stat.requestsHint': 'all time, incl. failures',
    'stat.daySuccess': 'Requests today', 'stat.daySuccessHint': 'today, incl. failures',
    'stat.okFail': '{ok} ok · {fail} failed',
  'stat.channels': 'Providers', 'stat.channelsHint': 'Enabled / total',
    'models.keys': 'Key',
    'table.model': 'Model',
    'table.requests': 'Requests', 'table.status': 'Status',
    'table.modelEmpty': 'No models yet',
    'badge.on': 'Enabled', 'badge.off': 'Disabled', 'badge.normal': 'OK',
  'badge.cooling': 'Cooling down', 'badge.unused': 'Unused', 'badge.disabled': 'Disabled', 'badge.cooldown': 'Cooling',
  'badge.errs': '{n} failed',
    'badge.cold': 'Accumulating',
    'badge.keyDisabled': '{n} keys disabled', 'badge.keyCooling': '{n} keys cooling',
    'channel.models': '{n} models · {k} key', 'channel.dayReqs': '{n} requests today',
    'channel.modelsOnly': '{n} models',
    'channel.empty': 'No providers yet — add one in Models',
    'channel.noEnabled': 'No enabled providers (enable one in Models)',
    'channel.total': 'upstream tries',
    'channel.success': '{p} upstream ok',
    'channel.ttft': 'TTFT {ms}',
    'channel.tokens': '{n} tokens',
    'channel.shareShort': '{p}% share',
    'chat.sub': 'Send a message to see which channel it routes to.',
    'chat.placeholder': 'Type something, e.g. translate this into English',
    'chat.stream': 'Stream', 'chat.send': 'Send', 'chat.clear': 'Clear',
    'chat.waiting': 'Ready.', 'chat.sending': 'Sending…', 'chat.noInput': 'Enter some text first', 'chat.emptyResponse': '(upstream returned an empty response)',
    'chat.requestFailed': 'Request failed: ', 'chat.http': 'HTTP {code} · route {route} · {ms}',
    'chat.gateway': 'gateway picks provider',
    'logs.refresh': 'Refresh', 'logs.auto': 'Auto refresh (2s)', 'logs.recent': 'Last 300 lines',
    'logs.loading': 'Loading…', 'logs.empty': '(log is empty)', 'logs.failed': 'Failed to read: ',
    'settings.appearance': 'Appearance', 'settings.language': 'Language', 'settings.theme': 'Theme',
    'theme.dark': 'Dark', 'theme.light': 'Light',
    'settings.service': 'Service', 'settings.listen': 'Access scope', 'settings.port': 'Port',
    'settings.listenLocal': 'This machine only', 'settings.listenLan': 'Other LAN devices too',
    'settings.listenCustom': 'from config: {v}',
    'settings.token': 'Access token (required)', 'settings.openWindow': 'Open desktop window on start',
    'settings.uiToken': 'Admin password (optional)', 'settings.uiTokenPh': 'stored in this browser only',
    'settings.uiTokenHint': 'Only needed when you open this UI from another device on the LAN: enter the access token (or a separate admin_token) to edit settings. Not needed on this machine.',
    'settings.tokenGen': 'Generate', 'settings.tokenPh': 'Click to generate',
    'settings.channels': 'Channels', 'settings.addChannel': '+ Add channel',
    'settings.update': 'Update', 'settings.autoUpdate': 'Update automatically on start', 'settings.ghStarTitle': 'If this project helps you, a GitHub star would mean a lot', 'settings.ghStarBtn': 'Star on GitHub',
    'settings.autoStart': 'Start with Windows', 'settings.autoStartFailed': 'Failed to set auto-start; check system permissions',
    'update.current': 'Current', 'update.latest': 'latest {v}', 'update.check': 'Check',
    'update.checking': 'Checking…', 'update.upToDate': 'Up to date',
    'update.now': 'Update now', 'update.applying': 'Downloading and replacing — the window restarts by itself',
    'update.failed': 'Update failed: ',
    'update.lockTitle': 'Updating — please wait…',
    'update.lockHint': 'Downloading and replacing the program files. The window restarts by itself when it is done — please do not close it or quit the app meanwhile.',
    'update.lockFailedTitle': 'The update did not finish',
    'update.lockFailedHint': 'The program files were not replaced, so you are still running the previous version and can keep using it.',
    'update.lockClose': 'OK',
    'settings.save': 'Save', 'settings.saved': 'Saved and reloaded', 'settings.saveFailed': 'Save failed: ', 'settings.tokenStale': 'Local token expired; reloading…',
    'settings.delete': 'Delete', 'settings.name': 'Name', 'settings.baseUrl': 'Base URL',
    'settings.apiKeys': 'API Keys', 'settings.models': 'Models (comma separated)',
    'settings.rpm': 'RPM (0 = unlimited)', 'settings.rpd': 'RPD (0 = unlimited)', 'settings.tpm': 'TPM (0 = unlimited)', 'settings.tpd': 'TPD (0 = unlimited)',
    'settings.enable': 'Enabled',
    'settings.newChannel': 'New channel',
  'common.refresh': 'Refresh', 'common.cancel': 'Cancel',
  'providers.title': 'Model providers',
  'providers.sub': 'The left list order is the call order: higher entries are tried first, and only fall back to the next one when quota runs out or it fails. Built-in providers cannot be deleted.',
  'providers.add': '+ Add custom provider',
  'providers.addTitle': 'Add custom provider',
  'providers.addHint': 'Basics only — add or remove models in the detail pane on the right.',
  'providers.addSave': 'Add',
  'providers.enableNow': 'Enable right away',
  'providers.builtin': 'built-in',
  'providers.custom': 'custom',
  'providers.builtinTip': 'Built-in providers cannot be deleted',
  'providers.enable': 'Enable', 'providers.enabled': 'Enabled',
  'providers.delete': 'Delete',
  'providers.models': 'Models',
  'providers.save': 'Save',
  'providers.modelAdd': '+ Add model',
  'providers.modelInputPh': 'Model name, comma separated',
  'providers.removeModel': 'Remove',
  'providers.pickOne': 'Pick a provider on the left',
  'providers.meta': '{models} models',
  'providers.moveUp': 'Move up (try first)',
  'providers.moveDown': 'Move down',
  'providers.l3Noop': '▲▼ appear only when a family has two or more models in this channel — otherwise the model-family priority panel decides the order.',
  'providers.realReq': 'Actual request:',
  'providers.noModels': 'No models yet — add one above',
  'providers.enableNoModels': 'No models yet — add or fetch models above',
  'providers.empty': 'No providers yet. Use “Add custom provider” under the list on the left.',
  'providers.formName': 'Name',
  'providers.formUrl': 'Base URL',
  'providers.formKey': 'API key (optional)',
  'providers.required': 'Name and Base URL are required',
  'providers.dup': 'That name already exists',
  'providers.saved': 'Saved and hot-reloaded',
  'providers.confirmDelete': 'Delete provider “{name}”? Its models and keys will be removed too.',
  'providers.unsavedLeave': 'Unsaved changes on this provider. OK = save and leave, Cancel = leave without saving',
  'discover.fetch': 'Fetch models', 'discover.fetching': 'Fetching from upstream…',
  'discover.title': 'Pick models to enable',
  'discover.hint': '{n} models returned. Models already configured but missing upstream are kept.',
    'discover.all': 'All', 'discover.none': 'None', 'discover.search': 'Search model name…', 'discover.allFiltered': 'Select filtered ({n})',
  'discover.count': '{n} / {total} selected', 'discover.save': 'Save selection',
  'discover.noMatch': 'No matching model',
  'discover.failed': 'Fetch failed: ', 'discover.empty': 'Upstream returned no models',
  'discover.noBase': 'Fill in the Base URL first', 'discover.nokey': 'Fill in an API key first',
  'discover.needSave': 'Save failed, so the fetch was aborted',
    'priority.title': 'Model priority',
    'priority.hint': 'Top to bottom is the call order; the same model across providers is ranked together.',
    'priority.reset': 'Reset to default',
    'priority.moveUp': 'Move up (higher priority)',
    'priority.moveDown': 'Move down',
    'priority.pin': 'Pin to top',
    'priority.tier0': 'Flagship',
    'priority.tier1': 'Main',
    'priority.tier2': 'Light',
    'priority.tier3': 'Non-chat',
    'priority.tier9': 'Other',
    'priority.unknown': 'Not in the built-in list — pin it if you want it earlier.',
    'priority.noAuto': '{n} providers · not auto-routed',
    'priority.providers': '{n} providers',
    'priority.stickyNote': 'This session reuses the previous model; models pinned in the top 3 are exempt.',
    'priority.rawName': 'upstream name',
    'priority.resetConfirm': 'Reset clears your custom order. Continue?',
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

// 本页面是否由本机打开（桌面窗口/本机浏览器）：本机时配置令牌以 config.json 为准
function pageIsLoopback() {
  const h = (location.hostname || '').toLowerCase();
  return !h || h === '127.0.0.1' || h === 'localhost' || h === '::1';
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
  document.querySelectorAll('[data-i18n-title]').forEach((el) => {
    const text = t(el.dataset.i18nTitle);
    el.title = text;
    el.setAttribute('aria-label', text);
  });

  const active = document.querySelector('.nav.active');
  if (active) $('pageTitle').textContent = t('page.' + active.dataset.page);
  if (!resultTouched) $('testResult').textContent = t('chat.waiting');
  if (state.status) renderStatus(state.status);
  if (state.history) renderUsageChart(state.history); // 切语言后图表里的「其他」等文案要重刷
  if (state.config) renderClientEntry();
  // 遮罩文案是脚本写的（失败态换标题/正文），切换语言后要重刷一次
  if (document.getElementById('updLock')) applyUpdateLockText();
  $('cfgLanguage').value = lang;
  // 快捷切语言按钮的选中态与当前语言保持一致
  document.querySelectorAll('[data-lang-set]').forEach((b) => {
    const on = b.dataset.langSet === lang;
    b.classList.toggle('active', on);
    b.setAttribute('aria-pressed', on ? 'true' : 'false');
  });
}

function applyTheme(next) {
  theme = next === 'light' ? 'light' : 'dark';
  document.documentElement.dataset.theme = theme;
  localStorage.setItem('ftr_theme', theme);
  $('cfgTheme').value = theme;
  // 快捷切主题按钮的选中态与当前主题保持一致
  document.querySelectorAll('[data-theme-set]').forEach((b) => {
    const on = b.dataset.themeSet === theme;
    b.classList.toggle('active', on);
    b.setAttribute('aria-pressed', on ? 'true' : 'false');
  });
}

/* ---------------- 页面切换 ---------------- */

function showPage(name) {
  document.querySelectorAll('.nav').forEach((b) => b.classList.toggle('active', b.dataset.page === name));
  document.querySelectorAll('.page').forEach((p) => p.classList.toggle('hidden', p.id !== 'page-' + name));
  $('pageTitle').textContent = t('page.' + name);
  if (name === 'console') loadStatus();
  if (name === 'logs') loadLogs();
  if (name === 'settings') { if (!state.config) loadConfig(); loadUpdate(); }
  if (name === 'models') { if (!state.config) loadConfig(); loadStatus(); renderPriorityList(); }
}

/* ---------------- 更新 ---------------- */

// 渲染更新区：当前版本、最新版本；「立即更新」只在确实有新版且没在更新时出现
function renderUpdate(st) {
  $('upCurrent').textContent = st.current || '—';
  $('upLatest').textContent = st.has_update ? t('update.latest', { v: st.latest }) : t('update.upToDate');
  $('upNow').classList.toggle('hidden', !st.has_update || st.applying);
  $('upNow').disabled = st.applying;
  $('upCheck').disabled = st.checking || st.applying;
  if (st.applying) {
    $('upMsg').innerHTML = `<span class="badge warn">${esc(t('update.applying'))}</span>`;
  } else if (st.error) {
    $('upMsg').innerHTML = `<span class="badge err">${esc(t('update.failed') + st.error)}</span>`;
  } else {
    $('upMsg').textContent = '';
  }
}

/* ---- 升级遮罩（v1.5.5）：升级应用期间整窗不可操作 ---- */

// updApplySeen 用来区分两种 error：只是「检查更新」失败（网络问题，不该盖遮罩），
// 和「升级本身」失败（用户点过确定，必须让他看见为什么没升上去）。
let updApplySeen = false;
let updLockSt = { applying: false, error: '' };

function applyUpdateLockText() {
  const failed = !!updLockSt.error;
  $('updLockTitle').textContent = t(failed ? 'update.lockFailedTitle' : 'update.lockTitle');
  $('updLockText').textContent = t(failed ? 'update.lockFailedHint' : 'update.lockHint');
  const errBox = $('updLockErr');
  errBox.textContent = failed ? updLockSt.error : '';
  errBox.classList.toggle('hidden', !failed);
  $('updLockClose').classList.toggle('hidden', !failed);
}

// 遮罩跟着 applying 走：升级中盖住整窗（点不到任何按钮），结束后收起；
// 失败则停在遮罩上说明原因，而不是「点了确定，界面什么变化都没有」。
function renderUpdateLock(st) {
  const el = $('updLock');
  if (!el) return;
  if (st.applying) updApplySeen = true;
  const failed = updApplySeen && !st.applying && !!st.error;
  if (!st.applying && !failed) {
    el.classList.add('hidden');
    el.classList.remove('is-err');
    updApplySeen = false;
    updLockSt = { applying: false, error: '' };
    return;
  }
  updLockSt = { applying: !!st.applying, error: failed ? String(st.error || '') : '' };
  el.classList.remove('hidden');
  el.classList.toggle('is-err', failed);
  applyUpdateLockText();
}

// 「知道了」：收起失败遮罩（失败时程序仍在旧版本上正常跑，用户随时可以继续用）
document.addEventListener('DOMContentLoaded', () => {
  const btn = document.getElementById('updLockClose');
  if (!btn) return;
  btn.addEventListener('click', () => {
    updApplySeen = false;
    updLockSt = { applying: false, error: '' };
    const el = $('updLock');
    if (el) {
      el.classList.add('hidden');
      el.classList.remove('is-err');
    }
  });
});

// GET /api/update：本机免口令；force=1 才真的去 GitHub 问（服务端 1 分钟内复用结果）
async function loadUpdate(force) {
  try {
    const st = await api('/api/update' + (force ? '?force=1' : ''));
    renderUpdate(st);
    renderUpdateLock(st);
  } catch (e) {
    $('upMsg').innerHTML = `<span class="badge err">${esc(t('update.failed') + e.message)}</span>`;
  }
}

/* 调用地址统一补 http:// 与 /v1：界面上看到的和复制到剪贴板的是同一个字符串，粘到客户端就能用。
   服务端只注册了 /v1/* 路由，base_url 少写 /v1 会打到 /chat/completions 直接 404。 */
function endpointUrl(addr) {
  const a = String(addr || '').trim();
  if (!a) return '—';
  const base = (/^https?:\/\//i.test(a) ? a : 'http://' + a).replace(/\/+$/, '');
  return /\/v1$/i.test(base) ? base : base + '/v1';
}

let copyTimer = null;
async function copyText(text, btn) {
  if (!text || text === '—') return;
  let ok = false;
  try {
    if (navigator.clipboard && navigator.clipboard.writeText) {
      await navigator.clipboard.writeText(text);
      ok = true;
    }
  } catch (e) { ok = false; }
  if (!ok) {
    // 拿不到 clipboard API（非安全上下文）时的回退：临时 textarea + execCommand
    const ta = document.createElement('textarea');
    ta.value = text;
    ta.setAttribute('readonly', '');
    ta.style.position = 'fixed';
    ta.style.top = '-1000px';
    document.body.appendChild(ta);
    ta.select();
    try { ok = document.execCommand('copy'); } catch (e) { ok = false; }
    ta.remove();
  }
  btn.classList.toggle('ok', ok);
  btn.textContent = t(ok ? 'foot.copied' : 'foot.copyFail');
  clearTimeout(copyTimer);
  copyTimer = setTimeout(() => {
    btn.classList.remove('ok');
    btn.textContent = t('foot.copy');
  }, 1400);
}

/* ---------------- 概览 / 模型 ---------------- */

async function loadStatus() {
  try {
    const s = await api('/api/status');
    state.status = s;
    renderStatus(s);
    // v1.5.0：模型页展开行的原始模型名依赖 status.models 解析族；status 到达后补渲
    if (!$('page-models').classList.contains('hidden')) renderPriorityList();
    loadUsageHistory(); // 节流在函数内部：图表按天变化，25 秒一次足够
  } catch (e) {
    // 远程访问且没填界面令牌时会 401：给出提示，引导去设置页填写
    if (String(e.message || '').indexOf('invalid api key') >= 0 && $('uiErr')) {
      $('uiErr').textContent = t('pill.needToken');
    }
  }
}

function renderStatus(s) {
  const models = s.models || [];
  const channels = s.channels || [];
  const enabled = channels.filter((c) => c.enabled).length;

  $('verText').textContent = 'v' + (s.version || '');

  $('statCards').innerHTML = [
    [t('stat.requests'), String(s.total_reqs || 0), t('stat.okFail', { ok: s.total_ok || 0, fail: s.total_fail || 0 })],
    [t('stat.daySuccess'), String((s.day_success || 0) + (s.day_fail || 0)), t('stat.okFail', { ok: s.day_success || 0, fail: s.day_fail || 0 })],
    [t('stat.channels'), `${enabled}/${channels.length}`, t('stat.channelsHint')],
  ].map(([k, v, hint], i) => `
    <div class="card">
      <div class="k">${esc(k)}</div>
      <div class="v ${i === 0 ? 'green' : ''}">${esc(v)}</div>
      <div class="hint">${esc(hint)}</div>
    </div>`).join('');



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
  const options = ['freetoken-auto', ...Array.from(names).sort()];
  select.innerHTML = options.map((m) => {
    const label = m === 'freetoken-auto' ? `freetoken-auto · ${t('chat.gateway')}` : m;
    return `<option value="${esc(m)}">${esc(label)}</option>`;
  }).join('');
  if (options.includes(current)) select.value = current;
}

/* ---------------- 近 7 天调用情况（v1.6.0） ---------------- */

// uhColors 调色板（暗色底上够分得开的前 6 色 + 「其他」一色）：
// 族按 7 天请求总量降序取前 6 个，其余并进「其他」，避免图例爆炸。
const uhColors = ['#5b8def', '#e0a458', '#7bc47f', '#c678dd', '#e06c75', '#56b6c2', '#8a93a6'];

function uhTokens(n) {
  n = Number(n) || 0;
  if (n >= 1e6) return (n / 1e6).toFixed(1) + 'M';
  if (n >= 1e3) return (n / 1e3).toFixed(1) + 'k';
  return String(n);
}

// loadUsageHistory 拉 /api/stats 的按族历史。概览页 5 秒轮询会顺带触发，
// 内部按 25 秒节流：图表按天变化，别拿全量快照跟着状态轮询一起刷。
let usageLastFetch = 0;
async function loadUsageHistory() {
  const now = Date.now();
  if (now - usageLastFetch < 25000) return;
  usageLastFetch = now;
  try {
    const s = await api('/api/stats');
    state.history = s.history || [];
    renderUsageChart(state.history);
  } catch (e) {
    // 静默：远程访问没填管理口令时 loadStatus 已有提示，别刷屏
  }
}

// renderUsageChart 纯 CSS 竖条图：每天一根柱，柱内按族分段着色。
// 日期口径与服务端 dayKey 一致（UTC 天），前端按日期对齐、缺的天补 0——
// 服务端只追加不补位，重启或清空历史后不会错位。
function renderUsageChart(history) {
  const box = $('usageChart');
  if (!box) return;
  const days = [];
  for (let i = 6; i >= 0; i--) {
    days.push(new Date(Date.now() - i * 86400000).toISOString().slice(0, 10));
  }
  const byDate = {};
  (history || []).forEach((d) => { byDate[d.date] = d.by_family || {}; });
  const daysData = days.map((d) => byDate[d] || {});

  const famTotals = {};
  daysData.forEach((fams) => Object.keys(fams).forEach((f) => {
    famTotals[f] = (famTotals[f] || 0) + (fams[f] ? fams[f].reqs || 0 : 0);
  }));
  const fams = Object.keys(famTotals).sort((a, b) => famTotals[b] - famTotals[a]);
  const shown = fams.slice(0, 6);
  const otherFams = fams.slice(6);
  const hasOther = otherFams.length > 0;
  const otherReqs = otherFams.reduce((a, f) => a + famTotals[f], 0);
  const colorOf = (fam) => uhColors[shown.indexOf(fam)] ?? uhColors[6];

  const totals = daysData.map((fams) =>
    Object.keys(fams).reduce((a, f) => a + (fams[f] ? fams[f].reqs || 0 : 0), 0));
  if (!totals.some((n) => n > 0)) {
    box.innerHTML = `<div class="uh-empty">${esc(t('console.historyEmpty'))}</div>`;
    return;
  }
  const maxTotal = Math.max.apply(null, totals);

  const segsOf = (fams) => {
    const segs = [];
    shown.forEach((f) => {
      const e = fams[f];
      if (e && (e.reqs || 0) > 0) segs.push({ fam: f, reqs: e.reqs, tokens: e.tokens || 0 });
    });
    if (hasOther) {
      const or = otherFams.map((f) => fams[f]).filter((e) => e && (e.reqs || 0) > 0);
      if (or.length) {
        segs.push({
          fam: t('console.otherFamily'),
          reqs: or.reduce((a, e) => a + e.reqs, 0),
          tokens: or.reduce((a, e) => a + e.tokens || 0, 0),
        });
      }
    }
    return segs;
  };

  const bars = days.map((d, di) => {
    const segs = segsOf(daysData[di]);
    const pct = (totals[di] / maxTotal) * 100;
    const segHtml = segs.map((s) =>
      `<span class="uh-seg" style="height:${((s.reqs / totals[di]) * 100).toFixed(2)}%;background:${colorOf(s.fam)}" title="${esc(s.fam)}: ${s.reqs.toLocaleString()} ${t('table.requests')} · ${uhTokens(s.tokens)} tokens"></span>`
    ).join('');
    return `<div class="uh-day${d === days[6] ? ' today' : ''}">
      <div class="uh-track"><div class="uh-bar" style="height:${pct.toFixed(2)}%">${segHtml}</div></div>
      <span class="uh-label">${d.slice(5)}</span>
      <span class="uh-num">${totals[di].toLocaleString()}</span>
    </div>`;
  }).join('');

  const legend = shown.map((f) =>
    `<span class="uh-lg-item"><span class="uh-lg-dot" style="background:${uhColors[shown.indexOf(f)]}"></span>${esc(f)} · ${famTotals[f].toLocaleString()}</span>`
  ).join('') + (hasOther
    ? `<span class="uh-lg-item"><span class="uh-lg-dot" style="background:${uhColors[6]}"></span>${esc(t('console.otherFamily'))} · ${otherReqs.toLocaleString()}</span>`
    : '');
  box.innerHTML = `<div class="uh-chart">${bars}</div><div class="uh-legend">${legend}</div>`;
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

// 左栏一行：状态点 + 名称 + 模型数 + ▲▼调序（全部水平排列，紧凑单行）
function providerRow(c, active) {
  const models = (c.models || []).length;
  // 窄栏放不下「名字 + 内置标记 + 模型数」：内置标记只在详情头部显示，这里不渲染，
  // 把整行宽度让给名字，避免「tokenr..」这类截断（title 里仍能查到完整信息）
  // v1.5.11：不可用原因（渠道禁用 / 未配置 key / key 全不可用）来自 /api/status，直接进 title
  const why = c.disabled_reason ? ` · ${esc(c.disabled_reason)}` : '';
  return `<div class="pv-row${active ? ' active' : ''}${c.enabled ? '' : ' off'}" role="button" tabindex="0" data-name="${esc(c.name)}" title="${esc(c.name)} · ${c.builtin ? t('providers.builtin') + ' · ' : ''}${esc(t('providers.meta', { models }))}${why}">
      <span class="dot ${c.enabled ? 'on' : 'off'}"></span>
      <span class="pv-row-body">
        <span class="pv-row-top"><span class="pv-row-name">${esc(c.name)}</span><span class="pv-row-meta">${esc(t('providers.meta', { models }))}</span></span>
      </span>
      <span class="pv-move">
        <button type="button" class="pv-up" title="${t('providers.moveUp')}" aria-label="${t('providers.moveUp')}">▲</button>
        <button type="button" class="pv-down" title="${t('providers.moveDown')}" aria-label="${t('providers.moveDown')}">▼</button>
      </span>
    </div>`;
}
// 上移/下移服务商：config.json 里 channels 数组的顺序就是调用顺序（越靠上越优先先用）
function moveProvider(name, dir) {
  const i = state.channels.findIndex((c) => c.name === name);
  const j = i + dir;
  if (i < 0 || j < 0 || j >= state.channels.length) return;
  const moved = state.channels.splice(i, 1)[0];
  state.channels.splice(j, 0, moved);
  persistProviders(null).then(() => renderProviders(state.channels));
}

/* ---------------- v1.5.0 模型族优先级（L1/L2，§8） ---------------- */

// 首次编辑时把服务端解析结果全量复制为编辑副本；未编辑前 state.priority 就是
// priority_resolved，直接改会丢掉「未保存」语义（§8.3）
function ensurePriorityCopy() {
  if (!state.priorityDirty) {
    state.priority = (state.priority || []).slice();
    state.priorityDirty = true;
  }
}

// knownFamilies：服务端按启用渠道解析出的实存族集合快照（§7.3 提交前裁剪用）。
// 取自加载时的 priority_resolved（state.priorityResolved），不是编辑副本 state.priority——
// 后者会被用户增删改，拿它当「真实集合」等于自己过滤自己，裁剪形同虚设（Codex 复审）。
// 快照为空（服务端探测不到该字段）时退化为不过滤：宁可多交不可丢。
function knownFamilies() {
  return new Set(state.priorityResolved || []);
}

// 族 → 模型名：先查 GET /api/config 的 family_index（后端归一化结果，含未启用渠道），
// 再退化为 /api/status 的 models[].family；两边都没有就返回 ''——
// 未知模型不拿模型名冒充族，否则每支模型各自成族，L3 箭头和族内计数全会算错。
function familyOf(model) {
  const idx = state.config && state.config.family_index;
  if (idx && Object.prototype.hasOwnProperty.call(idx, model)) return idx[model] || '';
  const s = (state.status && state.status.models) || [];
  const hit = s.find((x) => x.name === model);
  return (hit && hit.family) || '';
}

// 档位徽标：family_tiers 由 GET /api/config 附加（§7.3），探测不到就不显示
function tierBadge(fam) {
  const tier = state.familyTiers ? state.familyTiers[fam] : undefined;
  if (tier === undefined) return '';
  const map = { 0: 'priority.tier0', 1: 'priority.tier1', 2: 'priority.tier2', 3: 'priority.tier3', 9: 'priority.tier9' };
  const label = map[tier] ? t(map[tier]) : t('priority.tier9');
  const extra = tier === 3 ? ` · ${t('priority.noAuto', { n: familyProviderCount(fam) })}` : '';
  return `<span class="badge tier tier-${tier}">${esc(label)}${extra}</span>`;
}

// 该族在各启用渠道中的原始模型（按渠道顺序）；括号里显示与族 ID 不同的原始名（§8.2）
function familyRawModels(fam) {
  const out = [];
  state.channels.forEach((c) => {
    if (!c.enabled) return;
    (c.models || []).forEach((m) => {
      if (familyOf(m) === fam) out.push({ provider: c.name, model: m });
    });
  });
  return out;
}

function familyProviderCount(fam) {
  const seen = new Set();
  familyRawModels(fam).forEach((x) => seen.add(x.provider));
  return seen.size;
}

let prioExpanded = ''; // 当前展开行的族；'' = 全收起

function renderPriorityList() {
  const box = $('priorityList');
  if (!box) return;
  const list = state.priority || [];
  if (!list.length) {
    box.innerHTML = `<div class="channel">${t('providers.empty')}</div>`;
    return;
  }
  box.innerHTML = list.map((fam, i) => {
    const expanded = prioExpanded === fam;
    const items = familyRawModels(fam);
    const detail = expanded ? `<div class="pp-detail">${items.length
      ? items.map((x) => `<div class="pp-item">${esc(x.provider)} <span class="pp-raw" title="${t('priority.rawName')}">${x.model === fam ? '' : esc('(' + x.model + ')')}</span></div>`).join('<div class="pp-sep">→</div>')
      : `<div class="pp-item">${esc(t('priority.unknown'))}</div>`}</div>` : '';
    return `<div class="pp-row${expanded ? ' open' : ''}" data-family="${esc(fam)}">
      <span class="pp-rank">${i + 1}</span>
      <span class="pp-name mono">${esc(fam)}</span>
      ${tierBadge(fam)}
      <span class="pp-count">${t('priority.providers', { n: familyProviderCount(fam) })}</span>
      <span class="pp-move">
        <button type="button" class="pp-up${i === 0 ? ' dis' : ''}" title="${t('priority.moveUp')}" aria-label="${t('priority.moveUp')}">▲</button>
        <button type="button" class="pp-down${i === list.length - 1 ? ' dis' : ''}" title="${t('priority.moveDown')}" aria-label="${t('priority.moveDown')}">▼</button>
        <button type="button" class="pp-pin" title="${t('priority.pin')}" aria-label="${t('priority.pin')}">⤒</button>
      </span>
    </div>${detail}`;
  }).join('');
  box.querySelectorAll('.pp-row').forEach((el) => {
    el.addEventListener('click', () => {
      prioExpanded = prioExpanded === el.dataset.family ? '' : el.dataset.family;
      renderPriorityList();
    });
    el.querySelectorAll('.pp-up,.pp-down,.pp-pin').forEach((btn) => {
      btn.addEventListener('click', (e) => {
        e.stopPropagation();
        const i = state.priority.indexOf(el.dataset.family);
        if (i < 0) return;
        if (btn.classList.contains('pp-up')) moveFamily(i, -1);
        else if (btn.classList.contains('pp-pin')) moveFamily(i, 'pin');
        else moveFamily(i, 1);
      });
    });
  });
}

// 优先级面板的落盘串行队列：▲▼ / ⤒ 调序与「恢复默认」共用。
// 连点时后一次一定在「前一次保存并 reload」之后再改 state.priority，
// 否则前一次 loadConfig() 会把后一次刚改好的内存顺序整条覆盖掉。
let prioQueue = Promise.resolve();
function queuePrioritySave(task) {
  const run = prioQueue.then(task);
  prioQueue = run.then(() => {}, () => {}); // 保存失败不阻塞后续操作
  return run;
}

// L1 族顺序：dir = -1 上移 / +1 下移 / 'pin' 置顶（§8.3）
// v1.5.12：每次调序立即落盘。面板没有保存按钮，此前 moveFamily 只改内存
// state.priority、从不提交，重启后顺序回到服务端默认——用户排的顺序等于白排。
// 与渠道列表调序（moveProvider）同语义：点击即保存，失败在面板内如实报错。
function moveFamily(i, dir) {
  queuePrioritySave(async () => {
    ensurePriorityCopy();
    const arr = state.priority;
    if (dir === 'pin') {
      const f = arr.splice(i, 1)[0];
      arr.unshift(f);
    } else {
      const j = i + dir;
      if (j < 0 || j >= arr.length) return;
      const f = arr.splice(i, 1)[0];
      arr.splice(j, 0, f);
    }
    renderPriorityList(); // 先按内存顺序刷新，给用户即时反馈
    const ok = await persistProviders(document.querySelector('#priorityPanel .pp-msg'));
    // 保存失败（校验不过等）：把面板顺序拉回服务端实际状态。否则界面显示的是
    // 没落盘的顺序，与 config.json 不一致，要等到下次加载才回弹。
    if (!ok) {
      await loadConfig().catch(() => {});
    }
    return ok;
  });
}

// L3 渠道内模型顺序（§8.5）：只改该渠道的 models 数组，不影响 L1 族顺序；
// 保存沿用 configPayload 的 models，服务端不排序、不去重。
// 只和「最近的同族模型」交换：跨族的相对位置不影响调度（族顺序说了算），
// 跳过它们能让一次点击就看到实际效果，也不会打乱其它族的书写顺序。
// 族未知（familyOf 返回 ''）就没有「同族」可言，箭头也不该能点。
function moveModel(ch, idx, dir) {
  const arr = ch.models;
  if (idx < 0 || idx >= arr.length) return;
  const fam = familyOf(arr[idx]);
  if (!fam) return;
  let j = idx + dir;
  while (j >= 0 && j < arr.length && familyOf(arr[j]) !== fam) j += dir;
  if (j < 0 || j >= arr.length) return;
  [arr[idx], arr[j]] = [arr[j], arr[idx]];
  pvDirty = true; // 复用详情页脏标记
  renderProviderDetail();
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
     el.addEventListener('click', async () => {
       if (state.selected === el.dataset.name) return;
       if (pvDirty) {
         if (window.confirm(t('providers.unsavedLeave'))) {
           pvDirty = false;
           await persistProviders(null); // 确定＝保存并离开
         } else {
           state.channels = JSON.parse(JSON.stringify(lastSavedChannels || state.channels));
           pvDirty = false;             // 取消＝不保存直接离开（回滚内存）
         }
       }
       state.selected = el.dataset.name;
       renderProviders(state.channels);
     });
    el.addEventListener('keydown', (e) => {
      if (e.key === 'Enter' || e.key === ' ') {
        e.preventDefault();
        el.click();
      }
    });
    el.querySelectorAll('.pv-up,.pv-down').forEach((btn) => {
      btn.addEventListener('click', (e) => {
        e.stopPropagation();
        moveProvider(el.dataset.name, btn.classList.contains('pv-up') ? -1 : 1);
      });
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

// 上游真实请求地址：proxy.go 里就是「base_url 去掉尾部斜杠 + /chat/completions」，
// 界面照抄这个拼法，避免用户把 base_url 填成能看不能用的样子。
function upstreamReqUrl(base) {
  const b = String(base || '').trim().replace(/\/+$/, '');
  return b ? b + '/chat/completions' : '';
}

 // 服务商详情页的「未保存」跟踪：input[data-k] 的修改只写内存，persistProviders 成功后清脏；
 // lastSavedChannels 是最近一次落盘的快照，「不保存离开」时用它回滚内存，避免静默丢修改。
let pvDirty = false;
let lastSavedChannels = null;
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
  // L3 只在「同一渠道里同族有多个模型」时才影响调用顺序：按这个条件决定要不要渲染 ▲▼。
  // 每个族只有一支的渠道，这些模型的先后完全由「模型优先级」的族顺序决定，摆箭头只会误导。
  // 未知族（familyOf 返回 ''）不参与计数：两支持模型的族 ID 都未知，不代表它们同族。
  const fams = models.map((m) => familyOf(m));
  const famCount = {};
  fams.forEach((f) => {
    if (f) famCount[f] = (famCount[f] || 0) + 1;
  });
  const famNeighbor = (from, dir) => {
    const fam = fams[from];
    if (!fam) return false;
    for (let k = from + dir; k >= 0 && k < fams.length; k += dir) {
      if (fams[k] === fam) return true;
    }
    return false;
  };
  const anyMultiFam = fams.some((f) => f && famCount[f] > 1);
  const stats = (state.status && state.status.models) || [];
  const rows = models.map((m, si) => {
    const s = stats.find((x) => x.name === m) || {};
    const errs = s.errs || 0;
    let st = `<span class="badge on">${t('badge.normal')}</span>`;
    if (s.cooldown) st = `<span class="badge warn">${t('badge.cooling')}</span>`;
    else if (!s.reqs) st = `<span class="badge off">${t('badge.unused')}</span>`;
    else if (s.cold) st = `<span class="badge cold">${t('badge.cold')}</span>`;
    else if (errs > 0) st = `<span class="badge err">${esc(t('badge.errs', { n: errs }))}</span>`;
    return `<tr>
      <td class="mono">${esc(m)}</td>
      <td>${s.reqs || 0}</td>
      <td>${st}</td>
      <td class="pv-moves">${fams[si] && famCount[fams[si]] > 1 ? `
        <button type="button" class="small pv-mup${famNeighbor(si, -1) ? '' : ' dis'}" data-idx="${si}" title="${t('providers.moveUp')}" aria-label="${t('providers.moveUp')}">▲</button>
        <button type="button" class="small pv-mdown${famNeighbor(si, 1) ? '' : ' dis'}" data-idx="${si}" title="${t('providers.moveDown')}" aria-label="${t('providers.moveDown')}">▼</button>` : ''}</td>
      <td><button class="small danger pv-mdel" data-model="${esc(m)}">${t('providers.removeModel')}</button></td>
    </tr>`;
  }).join('');
  // 内置服务商不可删除：干脆不渲染按钮，省得摆一个永远点不动的灰按钮
  const del = ch.builtin ? '' : `<button class="small danger pv-del">${t('providers.delete')}</button>`;

  box.innerHTML = `
    <div class="detail-head">
      <input class="pv-name-in" data-k="name" value="${esc(ch.name)}" spellcheck="false">
      ${ch.builtin ? `<span class="badge on">${t('providers.builtin')}</span>` : `<span class="badge">${t('providers.custom')}</span>`}
      <input class="pv-url-in mono" data-k="base_url" value="${esc(ch.base_url || '')}" spellcheck="false">
      <div class="row pv-head-actions">
        <button class="small pv-en-tog ${ch.enabled ? 'on' : 'off'}">${ch.enabled ? t('providers.enabled') : t('providers.enable')}</button>
        ${ch.disabled_reason ? `<span class="badge warn" title="${esc(ch.disabled_reason)}">${esc(ch.disabled_reason)}</span>` : ''}
        ${del}
      </div>
    </div>
    ${upstreamReqUrl(ch.base_url) ? `<div class="hint pv-hint" id="pvRealReq">${esc(t('providers.realReq'))} ${esc(upstreamReqUrl(ch.base_url))}</div>` : ''}

    <div class="pv-form">
      <div class="pv-key-row">
        <label>${t('settings.apiKeys')}<input data-k="api_key" value="${esc(ch.apiKey || '')}" spellcheck="false"></label>
        ${PROVIDER_SITES[ch.name] ? `<button class="small pv-register" data-site="${esc(PROVIDER_SITES[ch.name])}">${esc(t('settings.clientRegister'))}</button>` : ''}
      </div>
    </div>

    <div class="row pv-models-row">
      <span class="pv-models-label">${t('providers.models')}</span>
      <input id="pvModelInput" placeholder="${esc(t('providers.modelInputPh'))}">
      <button class="small pv-madd">${t('providers.modelAdd')}</button>
      <button class="small pv-fetch">${t('discover.fetch')}</button>
    </div>
    ${models.length
      ? `<table><tr><th>${t('table.model')}</th><th>${t('table.requests')}</th><th>${t('table.status')}</th><th></th><th></th></tr>${rows}</table>${anyMultiFam ? '' : `<div class="hint pv-l3hint">${esc(t('providers.l3Noop'))}</div>`}`
      : `<div class="channel">${t('providers.noModels')}</div>`}

    <div class="row pv-foot">
      <button class="primary pv-save">${t('providers.save')}</button>
      <span class="pv-msg"></span>
    </div>`;

  // 基础配置就地写回 state，保存时统一 POST
  box.querySelectorAll('input[data-k]').forEach((inp) => {
     inp.addEventListener('input', () => {
       pvDirty = true; // 名称/地址/Key 等只写内存，未点「保存」前都算未落盘
       const k = inp.dataset.k;
       if (k === 'base_url') {
         const el = document.getElementById('pvRealReq');
         const u = upstreamReqUrl(inp.value.trim());
         if (el) el.textContent = u ? `${t('providers.realReq')} ${u}` : '';
       }
       if (k === 'api_key') ch.apiKey = (splitList(inp.value)[0] || '');
       else if (['rpm', 'rpd', 'tpm', 'tpd'].includes(k)) ch[k] = Math.max(0, parseInt(inp.value, 10) || 0);
       else ch[k] = inp.value.trim();
     });
   });
   box.querySelector('.pv-en-tog').addEventListener('click', async () => {
     if (!(ch.models || []).length) {
       // 没拉取/添加模型就点「启用」：模型区红框提示，不弹窗、不改状态
       const row = box.querySelector('.pv-models-row');
       if (row) row.classList.add('pv-models-warn');
       const msg = box.querySelector('.pv-msg');
       if (msg) msg.innerHTML = `<span class="badge err">${esc(t('providers.enableNoModels'))}</span>`;
       return;
     }
     ch.enabled = !ch.enabled;
     await persistProviders(box.querySelector('.pv-msg'));
     renderProviders(state.channels);
   });
  const delBtn = box.querySelector('.pv-del');
  if (delBtn && !delBtn.disabled) delBtn.addEventListener('click', () => deleteProvider(ch.name));
  const regBtn = box.querySelector('.pv-register');
  if (regBtn) regBtn.addEventListener('click', () => {
    const site = regBtn.dataset.site;
    if (site) fetch('/api/open-url?url=' + encodeURIComponent(site), { method: 'POST', headers: authHeaders() }).catch(() => {});
  });
  box.querySelector('.pv-madd').addEventListener('click', () => addModelToProvider(ch));
  box.querySelector('.pv-fetch').addEventListener('click', () => fetchModelList(ch));
  $('pvModelInput').addEventListener('keydown', (e) => {
    if (e.key === 'Enter') addModelToProvider(ch);
  });
  box.querySelectorAll('.pv-mdel').forEach((b) => {
    b.addEventListener('click', () => removeModelFromProvider(ch, b.dataset.model));
  });
  // L3 渠道内模型 ▲▼（§8.5）：只改该渠道 models 数组，不影响 L1 族顺序
  box.querySelectorAll('.pv-mup,.pv-mdown').forEach((b) => {
    b.addEventListener('click', () => moveModel(ch, parseInt(b.dataset.idx, 10), b.classList.contains('pv-mup') ? -1 : 1));
  });
  box.querySelector('.pv-save').addEventListener('click', async () => {
    const msg = box.querySelector('.pv-msg');
    if (await persistProviders(msg)) renderProviders(state.channels);
  });
}

function detailMsg() {
  return document.querySelector('#providerDetail .pv-msg');
}

// 给服务商加模型（能力分与速度档按模型名自动推断，不用在这里补默认画像）
function addModelToProvider(ch) {
  const input = $('pvModelInput');
  const list = splitList(input.value);
  if (!list.length) return;
  list.forEach((m) => {
    if (!ch.models.includes(m)) ch.models.push(m);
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
     await loadConfig(); // loadConfig 内部会清 pvDirty 并刷新 lastSavedChannels 快照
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
  let msg = detailMsg();
  if (!ch.base_url) {
    if (msg) msg.innerHTML = `<span class="badge err">${esc(t('discover.noBase'))}</span>`;
    return;
  }
  if (!ch.apiKey) {
    if (msg) msg.innerHTML = `<span class="badge err">${esc(t('discover.nokey'))}</span>`;
    return;
  }
  // 后端读的是「已保存」的配置：刚填的 key 不先存下去，拉清单还会回「没有 API Key」。
  // 这里顺手保存，用户点一次就够了，不用先点「保存并热重载」再回来拉。
  if (!(await persistProviders(null))) {
    if (msg) msg.innerHTML = `<span class="badge err">${esc(t('discover.needSave'))}</span>`;
    return;
  }
  // persistProviders 会整体重载 state.channels：旧对象、旧 DOM 都失效了，按名字重新取
  ch = findChannel(ch.name);
  msg = detailMsg();
  if (!ch) return;
  if (msg) msg.textContent = t('discover.fetching');
  try {
    const out = await api('/api/models?channel=' + encodeURIComponent(ch.name));
    const ids = out.models || [];
    if (!ids.length) {
      if (msg) msg.innerHTML = `<span class="badge warn">${esc(t('discover.empty'))}</span>`;
      return;
    }
    if (msg) msg.textContent = '';
    openModelPicker(ch, ids, out.limits || {});
  } catch (e) {
    // 上游的原话最有诊断价值（401 / 429 / 不支持 /v1/models），原样展示
    if (msg) msg.innerHTML = `<span class="badge err">${esc(t('discover.failed') + (e.message || e))}</span>`;
  }
}

function openModelPicker(ch, ids, limits) {
  mm = {
    channel: ch.name,
    all: ids,
    limits: limits || {},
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

// 搜索框过滤出来的模型：勾选和全选都以「看得见的这些」为准，
// 否则输入 free 过滤后点全选，会把上游几百个模型一股脑塞进去。
function visibleModelIds() {
  const q = $('mmSearch').value.trim().toLowerCase();
  return mm.all.filter((m) => !q || m.toLowerCase().includes(q));
}

function renderModelPicker() {
  const list = visibleModelIds();
  // 过滤中就把按钮改写成「全选筛选结果（n）」，免得误以为选的是全部
  $('mmAll').textContent = $('mmSearch').value.trim() ? t('discover.allFiltered', { n: list.length }) : t('discover.all');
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
  // 上游自己报了窗口（context_length / max_completion_tokens）就顺手记下来：
  // 路由按候选过滤，「128k 的额度用完换 64k」时大请求会自动跳过装不下的那家。
  if (Object.keys(mm.limits || {}).length) {
    const lim = ch.model_limits || {};
    mm.all.forEach((m) => {
      const v = mm.limits[m];
      if (mm.checked.has(m) && v && (v.context || v.max_out)) lim[m] = v;
      else if (!mm.checked.has(m)) delete lim[m];
    });
    ch.model_limits = lim;
  }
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
    name, base_url: base, apiKey: key || '', models: [],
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


// 客户端只认一个模型名，实际走哪个上游由网关按服务商顺序选择（对应 Go 侧 GatewayModelID）
const GATEWAY_MODEL = 'freetoken-auto';

// 服务商名称 → 注册入口地址（点击「注册获取」按钮时跳转）
const PROVIDER_SITES = {
  'tokenrouter': 'https://tokenrouter.com',
  '天翼AI': 'https://www.teleai.com.cn',
  'sensenova': 'https://www.sensetime.com',
  'qiniu': 'https://s.qiniu.com/NveiEv',
  'agnes': 'https://www.agnes-ai.cn',
  'openrouter': 'https://openrouter.ai',
};

function clientBaseURL() {
  let host = (($('cfgListen') && $('cfgListen').value) || '127.0.0.1').trim();
  if (!host || host === '0.0.0.0' || host === '::') host = '127.0.0.1';
  const port = (($('cfgPort') && $('cfgPort').value) || '34567').trim();
  return `http://${host}:${port}/v1`;
}

// 与 Go 侧 isWildcardListen 同口径：通配监听时局域网其他终端才可能访问到本机
function isWildcardListen(listen) {
  const h = String(listen || '').trim().replace(/^\[|\]$/g, '').toLowerCase();
  return !h || h === '0.0.0.0' || h === '::';
}

// 回环监听才不需要令牌：仅本机（127.0.0.1/localhost/::1/空）不对外暴露；
// 通配或指定了网卡 IP 就是对外暴露，后端强制要求设令牌。
function isLoopbackListen(listen) {
  const h = String(listen || '').trim().replace(/^\[|\]$/g, '').toLowerCase();
  return !h || h === '127.0.0.1' || h === 'localhost' || h === '::1';
}

// 20 位大小写字母 + 数字（62 字符集约 119 位熵；12 位只有约 71 位）。
// 不用 Math.random 兜底：这里生成的是 auth_token，可预测的令牌不可接受；
// WebView2 一定支持 crypto.getRandomValues，真不支持就提示手填。
function randomToken() {
  const chars = 'ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789';
  const buf = new Uint32Array(20);
  if (window.crypto && crypto.getRandomValues) {
    crypto.getRandomValues(buf);
    let out = '';
    for (let i = 0; i < 20; i++) out += chars[buf[i] % chars.length];
    return out;
  }
  alert('当前环境不支持 crypto.getRandomValues，无法自动生成令牌，请手动填写 auth_token');
  const t = $('cfgToken');
  if (t) t.focus();
  return '';
}

// 设置页里直接写清客户端怎么填：本机地址、其他设备地址、API Key、模型各一行，
// 每行挂复制按钮，复制的就是界面显示的那串（看到的 = 复制的）。
function renderClientEntry() {
  const el = $('clientEntry');
  if (!el) return;
  const lan = isWildcardListen($('cfgListen') ? $('cfgListen').value : '');
  const port = (($('cfgPort') && $('cfgPort').value) || '34567').trim();
  const key = (($('cfgToken') && $('cfgToken').value) || '').trim();
  const item = (label, body, copyable) => `<span class="ce-item"><span>${esc(label)}</span>${body}`
    + (copyable ? `<button class="cp" type="button">${esc(t('foot.copy'))}</button>` : '')
    + `</span>`;
  let html = `<span class="ce-title">${esc(t('settings.clientEntry'))}</span>`
    + item(t('settings.clientLocal'), `<code>${esc(clientBaseURL())}</code>`, true);
  if (lan) {
    // lan_ip 由后端在「已生效的通配监听」下探测返回：没保存过就是空，
    // 这时不能喊「没探测到」，得说清是还没生效，别让用户去查 ipconfig。
    const saved = !!(state.config && isWildcardListen(state.config.listen));
    const ip = saved ? ((state.config && state.config.lan_ip) || '') : '';
    if (ip) {
      html += item(t('settings.clientOther'), `<code>${esc(`http://${ip}:${port}/v1`)}</code>`, true)
        + item(t('settings.clientApiKey'), `<code>${esc(key || t('settings.clientKeyEmpty'))}</code>`, !!key);
    } else {
      html += `<span class="ce-item"><span>${esc(t(saved ? 'settings.clientLanMissing' : 'settings.clientLanPending'))}</span></span>`;
    }
  }
  html += item(t('settings.clientModel'), `<code>${esc(GATEWAY_MODEL)}</code>`, true);
  // 仅本机模式 API Key 可随意填；局域网模式必须填真实令牌，不显示此提示
  if (!lan) html += `<span class="ce-item"><span class="ce-hint">${esc(t('settings.clientKeyHint'))}</span></span>`;
  el.innerHTML = html;
}

// 客户端入口的复制按钮：复制按钮旁 code 里的文本，与界面所见完全一致
$('clientEntry').addEventListener('click', (e) => {
  const b = e.target.closest('.cp');
  if (!b) return;
  const code = b.parentElement.querySelector('code');
  if (code) copyText(code.textContent.trim(), b);
})

/* ---------------- Settings ---------------- */

async function loadConfig() {
  const cfg = await api('/api/config');
  state.config = cfg;
  setListenValue(cfg.listen);
  $('cfgPort').value = cfg.port || 34567;
  $('cfgToken').value = cfg.auth_token || '';
  $('cfgUiToken').value = state.token || '';
  $('cfgOpenBrowser').checked = cfg.open_browser !== false;
  $('cfgAutoUpdate').checked = cfg.auto_update !== false;
  // 开机启动以注册表真实状态为准：用户在任务管理器禁用过也不说谎
  try {
    const st = await api('/api/autostart');
    if (typeof st.enabled === 'boolean') $('cfgAutoStart').checked = st.enabled;
  } catch (e) { /* 读不到注册表（非 Windows）：保持配置默认值 */ }
  renderClientEntry();
  state.channels = (cfg.channels || []).map((c) => Object.assign({}, c, {
    apiKey: (c.api_key || '').trim(),
    models: (c.models || []).slice(),
    enabled: !!c.enabled,
    rpm: c.rpm || 0, rpd: c.rpd || 0, tpm: c.tpm || 0, tpd: c.tpd || 0,
    model_quotas: Object.assign({}, c.model_quotas || {}),
  }));
  // 这份配置就是「最近一次落盘」的快照：未保存离开时用它回滚；初始加载也视为已保存
   lastSavedChannels = JSON.parse(JSON.stringify(state.channels));
   pvDirty = false;
  // v1.5.0：优先级面板数据（§7.3）。每次刷新都重置编辑态——优先级编辑必须先保存，
  // 与 pvDirty 同类取舍：loadConfig 在保存成功后被调用，行为可预期。
  const resolved = Array.isArray(cfg.priority_resolved) ? cfg.priority_resolved.slice() : [];
  state.priority = resolved;
  state.priorityResolved = resolved;
  state.familyTiers = (cfg.family_tiers && typeof cfg.family_tiers === 'object') ? cfg.family_tiers : {};
  state.priorityDirty = false;
  renderPriorityList();
  if (cfg.language) applyLanguage(cfg.language);
  if (cfg.theme) applyTheme(cfg.theme);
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
    auto_update: $('cfgAutoUpdate').checked,
    auto_start: $('cfgAutoStart').checked,
    language: lang,
    theme: theme,
    channels: state.channels.map((c) => ({
      name: c.name.trim(),
      base_url: c.base_url.trim(),
      api_key: c.apiKey || '',
      models: c.models,
      enabled: !!c.enabled,
      builtin: !!c.builtin,
      rpm: c.rpm || 0, rpd: c.rpd || 0, tpm: c.tpm || 0, tpd: c.tpd || 0,
      // 空覆盖项不提交：omitempty 只在为空 map 时省掉，留着「四项全 0」的条目没意义
      model_quotas: Object.assign({}, c.model_quotas || {}),
      model_limits: Object.assign({}, c.model_limits || {}),
    })),
    // v1.5.0 L1：只有编辑过才提交；undefined = 不覆盖（保留服务端默认顺序）
    // v1.5.3 修复：model_priority 必须在顶层（服务端在顶层 raw map 找键），
    // 之前误写在 channels.map() 内部，服务端永远看不到——面板编辑静默不落盘（Codex 审核 P1）。
    // v1.5.14：提交前按 knownFamilies()（加载时的 priority_resolved 快照）裁剪——
    // 配置里已不存在的族不落盘；快照缺失时退化为原样提交。
    model_priority: state.priorityDirty ? (state.priority || []).filter((f) => knownFamilies().has(f)) : undefined,
    // 探针配置界面不改，但保存时不能丢：丢了等于悄悄把用户关掉的探针又打开
    probe: (state.config && state.config.probe) || undefined,
  };
}

async function saveConfig() {
  // 对外暴露却没令牌：后端会拒绝，当场补一个再提交（「保存」按钮的语义）
  if (!isLoopbackListen($('cfgListen').value) && !$('cfgToken').value.trim()) {
    $('cfgToken').value = randomToken();
  }
  // crypto 不可用时 randomToken 提示手填并返回空：别再带空令牌提交，后端 checkExposure 会拒绝
  if (!isLoopbackListen($('cfgListen').value) && !$('cfgToken').value.trim()) {
    return;
  }
  const cfg = configPayload();
  try {
    await api('/api/config', { method: 'POST', body: JSON.stringify(cfg) });
    state.token = cfg.auth_token || localStorage.getItem('ftr_token') || '';
    // 存一份到本浏览器：否则下次启动本机读 /api/config 会被自己的令牌挡在门外
    if (cfg.auth_token) localStorage.setItem('ftr_token', cfg.auth_token);
    else localStorage.removeItem('ftr_token');
    $('cfgMsg').innerHTML = `<span class="badge on">${t('settings.saved')}</span>`;
    // 开机启动开关同步到系统注册表：失败如实提示，不假装保存成功
    try {
      await api('/api/autostart', { method: 'POST', body: JSON.stringify({ enabled: $('cfgAutoStart').checked }) });
    } catch (e) {
      $('cfgMsg').innerHTML = `<span class="badge warn">${t('settings.autoStartFailed')}</span>`;
    }
    await loadStatus();
    await loadConfig(); // 重新拉配置：listen 改成通配后，客户端入口要跟着出局域网地址
  } catch (e) {
    // 本机却令牌无效：浏览器里存的令牌过期了（config.json 改过令牌）——清掉重载，别让用户卡死
    if (pageIsLoopback() && String(e.message || '').indexOf('invalid api key') >= 0) {
      localStorage.removeItem('ftr_token');
      $('cfgMsg').innerHTML = `<span class="badge warn">${t('settings.tokenStale')}</span>`;
      setTimeout(() => location.reload(), 900);
      return;
    }
    $('cfgMsg').innerHTML = `<span class="badge err">${t('settings.saveFailed')}${esc(e.message)}</span>`;
  }
}

/* ---------------- 初始化 ---------------- */

 document.querySelectorAll('.nav').forEach((btn) => {
   btn.addEventListener('click', async () => {
     if (pvDirty) {
       if (window.confirm(t('providers.unsavedLeave'))) {
         pvDirty = false;
         await persistProviders(null); // 确定＝保存并离开
       } else {
         state.channels = JSON.parse(JSON.stringify(lastSavedChannels || state.channels));
         pvDirty = false;             // 取消＝不保存直接离开（回滚内存）
       }
     }
     showPage(btn.dataset.page);
   });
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
document.querySelectorAll('[data-theme-set]').forEach((b) => {
  b.addEventListener('click', () => applyTheme(b.dataset.themeSet));
});
document.querySelectorAll('[data-lang-set]').forEach((b) => {
  b.addEventListener('click', () => applyLanguage(b.dataset.langSet));
});

// 令牌一栏的「生成」：每次点击随机生成一个 8 位码，下方客户端入口的 API Key 同步更新
$('tokenGen').addEventListener('click', () => {
  $('cfgToken').value = randomToken();
  renderClientEntry();
});

// 管理口令只在「从局域网其他设备打开本界面」时有意义：本机访问管理接口免口令，
// 且后端 admin_token 为空时自动回落用访问令牌——普通用户根本不用碰这一栏。
function refreshUiTokenRow() {
  const host = String(location.hostname || '').toLowerCase();
  const local = !host || host === '127.0.0.1' || host === 'localhost' || host === '::1';
  $('uiTokenRow').hidden = local;
}
refreshUiTokenRow();

// 访问令牌一栏只在对外暴露时出现：仅本机根本不需要令牌，
// 摆在那里只会让人以为不填就出大事。
function refreshTokenRow() {
  $('tokenRow').hidden = isLoopbackListen($('cfgListen') ? $('cfgListen').value : '');
}
refreshTokenRow();

// 下拉只有「仅本机 / 局域网」两项，但配置里可能是手改的别的地址（比如指定网卡 IP）：
// 这种情况补一个选项原样显示，绝不擅自把用户的配置改写成本机。
function setListenValue(v) {
  const sel = $('cfgListen');
  const val = String(v || '').trim() || '127.0.0.1';
  if (![...sel.options].some((o) => o.value === val)) {
    const o = document.createElement('option');
    o.value = val;
    o.textContent = t('settings.listenCustom', { v: val });
    sel.appendChild(o);
  }
  sel.value = val;
  refreshTokenRow();
}

// 切访问范围：令牌不在这里当场生成——输入框留着空并提示「点保存生成」，
// 点令牌一栏的「保存」（或页面底部的保存按钮）时空值会自动补一个再提交
$('cfgListen').addEventListener('change', () => {
  refreshTokenRow();
  renderClientEntry();
});
$('cfgPort').addEventListener('input', renderClientEntry);
$('cfgToken').addEventListener('input', renderClientEntry);

$('cfgUiToken').addEventListener('input', () => {
  // 界面令牌只存在本浏览器，不写回 config.json
  const v = $('cfgUiToken').value.trim();
  state.token = v;
  if (v) localStorage.setItem('ftr_token', v);
  else localStorage.removeItem('ftr_token');
  if (v) loadStatus();
});

$('providerAdd').addEventListener('click', openAddProvider);
$('pvSave').addEventListener('click', addProvider);
$('pvCancel').addEventListener('click', closeAddProvider);
$('pvClose').addEventListener('click', closeAddProvider);
$('mmSave').addEventListener('click', saveModelPicker);
$('mmCancel').addEventListener('click', closeModelPicker);
$('mmClose').addEventListener('click', closeModelPicker);
$('mmSearch').addEventListener('input', renderModelPicker);
$('mmAll').addEventListener('click', () => { visibleModelIds().forEach((m) => mm.checked.add(m)); renderModelPicker(); });
$('mmNone').addEventListener('click', () => { mm.checked.clear(); renderModelPicker(); });
$('modelsModal').addEventListener('click', (e) => {
  if (e.target.id === 'modelsModal') closeModelPicker();
});
$('providerModal').addEventListener('click', (e) => {
  if (e.target.id === 'providerModal') closeAddProvider();
});
$('cfgSave').addEventListener('click', saveConfig);
// Star 按钮：本机（桌面窗口 / 本机浏览器）交给系统默认浏览器打开，不在 webview 里另开窗口；
// 远程访问时保留链接默认行为，由观看者自己的浏览器打开。
// 接口失败就退回默认行为——不能点了没反应却看着像成功。
const ghStarBtn = document.querySelector('.gh-star-btn');
if (ghStarBtn && pageIsLoopback()) ghStarBtn.addEventListener('click', (e) => {
  e.preventDefault();
  const starUrl = ghStarBtn.getAttribute('href') || '';
  if (!starUrl) return;
  fetch('/api/open-url?url=' + encodeURIComponent(starUrl), { method: 'POST', headers: authHeaders() })
    .then((resp) => { if (!resp.ok) window.open(starUrl, '_blank', 'noopener'); })
    .catch(() => { window.open(starUrl, '_blank', 'noopener'); });
});

// 恢复默认（§8.3）：二次确认后提交空数组；失败在面板内如实显示，不假装成功
$('ppReset').addEventListener('click', async () => {
  if (!window.confirm(t('priority.resetConfirm'))) return;
  const msgEl = document.querySelector('#priorityPanel .pp-msg');
  if (msgEl) msgEl.innerHTML = '';
  await queuePrioritySave(async () => {
    state.priority = [];
    state.priorityDirty = true;
    try {
      await api('/api/config', { method: 'POST', body: JSON.stringify(configPayload()) });
      await loadConfig();
      await loadStatus();
    } catch (e) {
      if (msgEl) msgEl.innerHTML = `<span class="badge err">${esc(t('settings.saveFailed') + String(e.message || ''))}</span>`;
    }
  });
});

$('upCheck').addEventListener('click', () => loadUpdate(true));
$('upNow').addEventListener('click', async () => {
  try {
    await api('/api/update', { method: 'POST' });
    // 立刻盖遮罩：不等后台轮询的下一拍（用户刚点完「立即更新」就该看到反馈）
    updApplySeen = true;
    renderUpdateLock({ applying: true });
    loadUpdate(false); // 服务端已进入 applying，界面随即显示「更新中」
  } catch (e) {
    $('upMsg').innerHTML = `<span class="badge err">${esc(t('update.failed') + e.message)}</span>`;
  }
});

// 远程访问时界面令牌只存在本浏览器；本机则由 bootstrap 从 config.json 读
if (localStorage.getItem('ftr_token')) state.token = localStorage.getItem('ftr_token');
applyLanguage(localStorage.getItem('ftr_lang') || 'zh');
applyTheme(localStorage.getItem('ftr_theme') || 'dark');

// 启动时从 config.json 恢复语言/主题（localStorage 只负责首屏不闪）
async function bootstrap() {
  try {
    const cfg = await api('/api/config');
    // 本机令牌真值在 config.json；远程访问读不到，用设置页填的界面令牌
    // 本机：config.json 是令牌的真值，浏览器里存的可能是改令牌前的旧值——以服务端为准
    if (pageIsLoopback() && cfg.auth_token) {
      state.token = cfg.auth_token;
      localStorage.setItem('ftr_token', cfg.auth_token);
    } else if (!state.token && cfg.auth_token) state.token = cfg.auth_token;
    if (cfg.language) applyLanguage(cfg.language);
    if (cfg.theme) applyTheme(cfg.theme);
  } catch (e) {
    // 读不到配置多半是令牌不对（设了访问令牌但本浏览器还没填）：
    // 这时必须把管理口令那一栏放出来，否则用户没法自救。
    $('uiTokenRow').hidden = false;
  }
  await loadStatus();
}

bootstrap();

// 概览页可见时每 5 秒刷新状态，保证「当日请求成功数」等指标准实时
setInterval(() => {
  if (!$('page-console').classList.contains('hidden')) loadStatus();
}, 5000);

/* ---------------- 后台更新轮询（v1.5.5） ---------------- */

// 自动更新走的是「启动时弹原生确认框 → 用户点确定」这条路：那时用户可能停在任意页面。
// 只有后台轮询才能把「正在升级」遮罩盖上去。
// 用 /api/update?state=1：只读本地状态，不触发 GitHub 检查（匿名额度 60 次/小时）。
let updWatchTimer = null;

async function watchUpdate() {
  updWatchTimer = null;
  let delay = 4000;
  try {
    const st = await api('/api/update?state=1');
    renderUpdate(st);
    renderUpdateLock(st);
    // 升级中加快到 1 秒：遮罩要跟得上，失败也能马上看到
    if (st.applying) delay = 1000;
  } catch (e) {
    // 进程正在重启：连不上是正常的，慢速再来（新版本起来后自然会连上）
    delay = 2000;
  }
  updWatchTimer = setTimeout(watchUpdate, delay);
}

// 脚本在遮罩标记之前：等 DOM 解析完（2000ms 足够）再起轮询
setTimeout(watchUpdate, 2000);
