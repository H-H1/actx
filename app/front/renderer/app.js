// ACTX Electron renderer — UI state machine driving the app-server bridge.
// 协议要点: initialize -> initialized -> newConversation -> sendUserTurn,
// 通知序列 turn/start -> item/started|completed -> turn/completed,
// 审批请求 execCommandApproval / applyPatchApproval 需回 {id, result:{decision}}.
'use strict';

const $ = (id) => document.getElementById(id);

function esc(value) {
  return String(value == null ? '' : value)
    .replace(/&/g, '&amp;').replace(/</g, '&lt;').replace(/>/g, '&gt;')
    .replace(/"/g, '&quot;').replace(/'/g, '&#39;');
}

/* ---------------- minimal markdown renderer ----------------
   Dependency-free, escape-first (XSS safe): input is fully escaped
   before inline/block transforms run. Supports: fenced code blocks,
   headings, bold/italic/strikethrough, inline code, links, images,
   unordered/ordered/task lists, blockquotes, tables, hr.
   无依赖 Markdown 渲染：先整体转义再做结构变换，天然防注入。
   支持围栏代码块、标题、粗斜体删除线、行内代码、链接图片、
   有序/无序/任务列表、引用块、表格、分隔线。 */
function mdInline(s) {
  return s
    .replace(/`([^`]+)`/g, (_, c) => '<code>' + c + '</code>')
    .replace(/!\[([^\]]*)\]\(([^)\s]+)\)/g, '<img alt="$1" src="$2">')
    .replace(/\[([^\]]+)\]\(([^)\s]+)\)/g, '<a href="$2" title="$2">$1</a>')
    .replace(/\*\*\*([^*]+)\*\*\*/g, '<strong><em>$1</em></strong>')
    .replace(/\*\*([^*]+)\*\*/g, '<strong>$1</strong>')
    .replace(/(^|[^*])\*([^*\n]+)\*/g, '$1<em>$2</em>')
    .replace(/~~([^~]+)~~/g, '<del>$1</del>');
}

function mdToHtml(src) {
  const lines = String(src == null ? '' : src).replace(/\r\n/g, '\n').split('\n');
  const out = [];
  let i = 0;
  let listStack = []; // 'ul' | 'ol' | 'blockquote'

  const closeLists = () => { while (listStack.length) out.push('</' + listStack.pop() + '>'); };
  const openList = (tag) => {
    if (listStack[listStack.length - 1] !== tag) {
      if (listStack.length && listStack[listStack.length - 1] !== 'blockquote') closeLists();
      if (!listStack.length || listStack[listStack.length - 1] === 'blockquote') { out.push('<' + tag + '>'); listStack.push(tag); }
      else { out.push('<' + tag + '>'); listStack.push(tag); }
    }
  };

  while (i < lines.length) {
    const line = lines[i];

    // fenced code block
    const fence = line.match(/^```(\w*)\s*$/);
    if (fence) {
      closeLists();
      const buf = [];
      i++;
      while (i < lines.length && !/^```\s*$/.test(lines[i])) { buf.push(lines[i]); i++; }
      i++; // skip closing fence
      out.push('<pre class="md-code"><code>' + esc(buf.join('\n')) + '</code></pre>');
      continue;
    }

    // heading
    const h = line.match(/^(#{1,6})\s+(.*)$/);
    if (h) {
      closeLists();
      const level = h[1].length;
      out.push('<h' + level + '>' + mdInline(esc(h[2])) + '</h' + level + '>');
      i++; continue;
    }

    // hr
    if (/^\s*([-*_])\s*\1\s*\1[\s\-*_]*$/.test(line)) {
      closeLists(); out.push('<hr>'); i++; continue;
    }

    // table: |a|b| then |---|---|
    if (/^\s*\|.*\|\s*$/.test(line) && i + 1 < lines.length && /^\s*\|[\s:|-]+\|\s*$/.test(lines[i + 1])) {
      closeLists();
      const cells = (l) => l.trim().replace(/^\||\|$/g, '').split('|').map((c) => mdInline(esc(c.trim())));
      const head = cells(line);
      i += 2;
      const rows = [];
      while (i < lines.length && /^\s*\|.*\|\s*$/.test(lines[i])) { rows.push(cells(lines[i])); i++; }
      out.push('<table><thead><tr>' + head.map((c) => '<th>' + c + '</th>').join('') + '</tr></thead><tbody>' +
        rows.map((r) => '<tr>' + r.map((c) => '<td>' + c + '</td>').join('') + '</tr>').join('') + '</tbody></table>');
      continue;
    }

    // blockquote
    const bq = line.match(/^\s*>\s?(.*)$/);
    if (bq) {
      if (listStack[listStack.length - 1] !== 'blockquote') { closeLists(); out.push('<blockquote>'); listStack.push('blockquote'); }
      out.push('<p>' + mdInline(esc(bq[1])) + '</p>');
      i++; continue;
    }

    // list item (- / * / 1. / - [ ])
    const ul = line.match(/^\s*[-*+]\s+(.*)$/);
    const ol = line.match(/^\s*\d+[.)]\s+(.*)$/);
    if (ul || ol) {
      const tag = ul ? 'ul' : 'ol';
      let content = (ul || ol)[1];
      let check = '';
      const task = content.match(/^\[([ xX])\]\s+(.*)$/);
      if (task && tag === 'ul') {
        check = '<input type="checkbox" disabled' + (task[1] !== ' ' ? ' checked' : '') + '>';
        content = task[2];
      }
      openList(tag);
      out.push('<li>' + check + mdInline(esc(content)) + '</li>');
      i++; continue;
    }

    // blank line
    if (!line.trim()) { closeLists(); i++; continue; }

    // paragraph: consume consecutive plain lines
    closeLists();
    const buf = [line];
    i++;
    while (
      i < lines.length && lines[i].trim() &&
      !/^```/.test(lines[i]) && !/^(#{1,6})\s/.test(lines[i]) &&
      !/^\s*[-*+]\s/.test(lines[i]) && !/^\s*\d+[.)]\s/.test(lines[i]) &&
      !/^\s*>/.test(lines[i]) && !/^\s*\|/.test(lines[i])
    ) { buf.push(lines[i]); i++; }
    out.push('<p>' + mdInline(esc(buf.join('\n'))).replace(/\n/g, '<br>') + '</p>');
  }
  closeLists();
  return out.join('\n');
}

function renderMarkdown(container, text) {
  container.classList.add('md');
  container.innerHTML = mdToHtml(text);
  // Only allow http(s) links to open externally via the main process.
  // 仅放行 http(s) 链接，经主进程用系统浏览器打开。
  container.querySelectorAll('a').forEach((a) => {
    a.addEventListener('click', (e) => {
      e.preventDefault();
      const href = a.getAttribute('href') || '';
      if (/^https?:\/\//.test(href) && actx.window && actx.window.openExternal) actx.window.openExternal(href);
    });
  });
  // Block non-protocol images (CSP already limits to self/data:, belt & braces).
  container.querySelectorAll('img').forEach((img) => {
    const src = img.getAttribute('src') || '';
    if (!/^(https?:|data:)/.test(src)) img.remove();
  });
}

const state = {
  ready: false,          // initialize handshake done
  staleThreads: false,   // app-server restarted: saved threads are gone
  repoRoot: null,       // actx.exe working dir; fallback cwd for workspaces without a path
  workspace: null,      // active cwd passed to newConversation
  workspaceName: null,  // active workspace name ('' = default repo root)
  conversationId: null, // active conversation
  busy: false,          // a turn is in progress
  compacting: false,    // context compaction in flight (manual or auto)
  autoApprove: 'ask',   // UI-only approval mode state
  // Global conversation settings fed into newConversation; the workspace
  // entry's fields take precedence when set.
  // 传入 newConversation 的全局会话设置；工作区条目里的同名字段优先。
  settings: { model: '', approval: 'on-request', sandbox: '' },
  modelList: [],        // model/list 结果（当前供应商的模型）
  itemEls: new Map(),   // itemId -> card element (started -> completed updates)
  tokens: { input: 0, output: 0 }, // 当前会话上下文用量（input 取最近一轮，output 累计）
  // 生效的上下文窗口上限（来自服务端 initialize / 保存供应商响应）；
  // 未拿到前回退 1M，避免圆环比例失真。
  contextWindow: 1000000,
  platform: '',          // process.platform（决定引用文件的路径分隔符）
  attachments: [],       // 待发送附件：{id,path,name,ext,size,kind,dataUrl}
  references: [],        // 待发送上下文引用：{id,rel,path,name}
};

/* ---------------- token 用量圆环 ----------------
   满圈 = 生效的上下文窗口上限（initialize 返回，随模型管理保存更新）；
   每轮 turn/tokenCount 通知带来的 inputTokens 即当前上下文规模
   （Responses API 每轮 input 都含全部历史），output 累计。 */
const TOKEN_RING_C = 2 * Math.PI * 30;

function tokenRingMax() {
  return state.contextWindow > 0 ? state.contextWindow : 1000000;
}

function formatTokenCount(n) {
  if (n >= 1000000) return (n / 1000000).toFixed(1).replace(/\.0$/, '') + 'M';
  if (n >= 1000) return (n / 1000).toFixed(n >= 100000 ? 0 : 1) + 'K';
  return String(n);
}

function updateTokenRing() {
  const ring = $('token-ring');
  const { input } = state.tokens;
  if (!input) { ring.classList.add('hidden'); hideUiTooltip(); return; }
  ring.classList.remove('hidden');
  const ratio = Math.min(input / tokenRingMax(), 1);
  const fg = $('token-ring-fg');
  fg.style.strokeDasharray = TOKEN_RING_C;
  fg.style.strokeDashoffset = TOKEN_RING_C * (1 - ratio);
  ring.classList.toggle('warn', ratio >= 0.85);
  $('token-ring-text').textContent = formatTokenCount(input);
}

// 浮窗文案（自绘 tooltip 用；每次悬停时取最新值）。
function formatUsageK(n) {
  if (n >= 1000000) return (n / 1000000).toFixed(1) + 'M';
  if (n >= 1000) return (n / 1000).toFixed(1) + 'K';
  return String(n);
}

function formatUsageShort(n) {
  return formatTokenCount(n).replace(/\.0([KM])$/, '$1');
}

function tokenRingTooltipText() {
  const input = state.tokens.input;
  const output = state.tokens.output;
  const max = tokenRingMax();
  const pct = max > 0 ? ((input / max) * 100).toFixed(1) : '0.0';
  return pct + '% · ' + formatUsageK(input) + '/' + formatUsageK(max)
    + ' 上下文已使用，输入：' + formatUsageShort(input)
    + '，输出：' + formatUsageShort(output);
}

/* ---------------- 自绘 UI 浮窗 ----------------
   原生 title 气泡在悬停期间更新不刷新、小元素上需静止约 1s 才触发，
   体验不稳定；改用 fixed 定位 + pointer-events:none 的浮层即时跟随。 */
let uiTooltipEl = null;

function showUiTooltip(anchor, text) {
  if (!uiTooltipEl) {
    uiTooltipEl = document.createElement('div');
    uiTooltipEl.className = 'ui-tooltip hidden';
    document.body.appendChild(uiTooltipEl);
  }
  uiTooltipEl.textContent = text;
  uiTooltipEl.classList.remove('hidden');
  // gBCR / innerWidth 是缩放后的视觉坐标，style.top/left 是布局坐标；
  // 字体大小 zoom ≠ 100% 时须除以 zoom 换算，否则浮窗会落出窗口底部被裁掉。
  const z = parseFloat(getComputedStyle(document.documentElement).zoom) || 1;
  const r = anchor.getBoundingClientRect();
  const w = uiTooltipEl.offsetWidth * z;
  const h = uiTooltipEl.offsetHeight * z;
  const gap = 8;
  // 圆环贴近窗口底部，下方放不下时翻到上方显示。
  let top = r.bottom + gap;
  if (top + h > window.innerHeight - gap) top = Math.max(gap, r.top - gap - h);
  // 水平居中对齐锚点、防溢出窗口；过窄时回退贴左缘。
  const left = Math.max(gap, Math.min(r.left + r.width / 2 - w / 2, window.innerWidth - w - gap));
  uiTooltipEl.style.top = (top / z) + 'px';
  uiTooltipEl.style.left = (left / z) + 'px';
}

function hideUiTooltip() {
  if (uiTooltipEl) uiTooltipEl.classList.add('hidden');
}

// 全站悬停浮窗：把原生 title 气泡统一替换为自绘圆角 .ui-tooltip。
// 事件委托，动态生成的元素同样生效；首次悬停时把 title 搬到 data-tip，
// 避免系统方角气泡同时出现。
function bindGlobalTooltips() {
  document.addEventListener('mouseover', (e) => {
    const el = e.target && e.target.closest && e.target.closest('[title], [data-tip]');
    if (!el) return;
    if (el.hasAttribute('title')) {
      el.dataset.tip = el.getAttribute('title');
      el.removeAttribute('title');
    }
    if (el.dataset.tip) showUiTooltip(el, el.dataset.tip);
  });
  document.addEventListener('mouseout', (e) => {
    const el = e.target && e.target.closest && e.target.closest('[data-tip]');
    if (!el) return;
    if (e.relatedTarget && el.contains(e.relatedTarget)) return;
    hideUiTooltip();
  });
}

// 圆环数据持久化：按会话 id 存 localStorage；重启或切回会话后仍能显示。
const TOKENS_KEY = 'actx.tokens';

function loadTokenStore() {
  try { return JSON.parse(localStorage.getItem(TOKENS_KEY)) || {}; } catch (e) { return {}; }
}

function persistTokens(convId) {
  if (!convId) return;
  const store = loadTokenStore();
  store[convId] = { input: state.tokens.input, output: state.tokens.output, ts: Date.now() };
  localStorage.setItem(TOKENS_KEY, JSON.stringify(store));
}

function restoreTokens(convId) {
  const rec = convId ? loadTokenStore()[convId] : null;
  state.tokens = rec ? { input: rec.input || 0, output: rec.output || 0 } : { input: 0, output: 0 };
  updateTokenRing();
}

function forgetTokens(convId) {
  if (!convId) return;
  const store = loadTokenStore();
  if (store[convId]) {
    delete store[convId];
    localStorage.setItem(TOKENS_KEY, JSON.stringify(store));
  }
}

/* ---------------- theme (follow system / dark / light) ----------------
   Default is "system"; the view menu cycles system -> dark -> light and
   persists the choice in localStorage via <html data-theme>.
   主题默认跟随系统；视图菜单按 跟随系统 -> 高压黑 -> 高雅白 循环，
   选择记忆在 localStorage，并通过 <html data-theme> 生效。 */
const THEME_KEY = 'actx-theme';
const THEME_CYCLE = ['system', 'dark', 'light'];
const THEME_LABEL = { system: '跟随系统', dark: '高压黑', light: '高雅白' };

function currentTheme() {
  return localStorage.getItem(THEME_KEY) || 'system';
}

function applyTheme(mode) {
  if (mode === 'system') delete document.documentElement.dataset.theme;
  else document.documentElement.dataset.theme = mode;
  localStorage.setItem(THEME_KEY, mode);
  applyAccent(currentAccent()); // 主题色的明/暗两套值随明暗模式联动
  $('menu-theme').textContent = '切换明暗模式（' + THEME_LABEL[mode] + '）';
}

function cycleTheme() {
  const next = THEME_CYCLE[(THEME_CYCLE.indexOf(currentTheme()) + 1) % THEME_CYCLE.length];
  applyTheme(next);
  toast('主题：' + THEME_LABEL[next]);
}

/* ---------------- generic UI helpers ---------------- */

function toast(msg) {
  const el = $('toast');
  el.textContent = msg;
  el.classList.add('show');
  clearTimeout(toast._t);
  toast._t = setTimeout(() => el.classList.remove('show'), 2200);
}

function showErrorBar(msg) {
  const el = $('error-bar');
  el.textContent = msg;
  el.classList.add('show');
}

function hideErrorBar() {
  $('error-bar').classList.remove('show');
}

function scrollBottom() {
  const el = $('chat-scroll');
  el.scrollTop = el.scrollHeight;
}

function addSystemNote(text) {
  const div = document.createElement('div');
  div.className = 'msg sys';
  const span = document.createElement('span');
  span.textContent = text;
  div.appendChild(span);
  $('messages').appendChild(div);
  scrollBottom();
}

function clearMessages() {
  $('messages').innerHTML = '';
  state.itemEls.clear();
  state.tokens = { input: 0, output: 0 };
  updateTokenRing();
}

// 压缩状态：圆环本身是压缩按钮；压缩中禁用圆环，并在圈内显示"压缩中"。
function setCompactingUI(compacting) {
  const ring = $('token-ring');
  if (!ring) return;
  ring.disabled = compacting;
  ring.classList.toggle('compacting', compacting);
  const action = $('token-ring-action');
  if (action) action.textContent = compacting ? '压缩中' : '压缩';
}

// 上下文压缩完成：同步切换会话 id 与各处映射，再异步写入 JSONL 指针与
// 快照。id 必须在首个 await 之前切好，保证紧随其后的 turn/completed
// 通知（已携带新 conversationId）仍能匹配并复位忙碌状态。
function applyCompactedConversation(oldId, newId) {
  if (!oldId || !newId || oldId === newId) return;
  const oldHtml = $('messages').innerHTML;
  const oldTokens = { input: state.tokens.input, output: state.tokens.output };
  const newTokens = { input: 0, output: 0 };

  state.conversationId = newId;
  const wsList = loadWorkspaces();
  let wsChanged = false;
  wsList.forEach((w) => {
    if (w.conversationId === oldId) { w.conversationId = newId; wsChanged = true; }
  });
  if (wsChanged) saveWorkspaces(wsList);
  updateRecentId(oldId, newId);
  if (!loadRecents().some((r) => r.id === newId)) {
    touchRecent(newId, state.workspaceName || null);
  }
  state.tokens = newTokens;
  updateTokenRing();
  persistTokens(newId);

  addSystemNote('上下文已压缩');
  const newHtml = $('messages').innerHTML;
  if (actx.messages && actx.messages.fork) {
    // 旧存档追加最后快照 + superseded 指针；新存档首行 compact 指针 + 完整快照。
    actx.messages.fork(oldId, newId, oldHtml, newHtml, oldTokens, newTokens).catch(() => {});
  }
  renderRecentList();
  if (uiTooltipEl) uiTooltipEl.textContent = tokenRingTooltipText();
}

async function handleCompactClick() {
  if (!state.ready) { toast('正在连接 app-server…'); return; }
  if (state.compacting) return;
  if (!state.conversationId) { toast('当前没有可压缩的上下文'); return; }
  state.compacting = true;
  setCompactingUI(true);
  toast(state.busy ? '将在当前任务结束后压缩上下文…' : '正在压缩上下文…');
  try {
    await actx.rpc.request('context/compact', { conversationId: state.conversationId, legacy: true });
  } catch (err) {
    state.compacting = false;
    setCompactingUI(false);
    toast('压缩失败：' + err.message);
  }
}

function setBusyUI(busy) {
  state.busy = busy;
  $('btn-send').classList.toggle('stop', busy);
  $('btn-send').title = busy ? '停止当前任务' : '发送（Enter）';
  $('icon-send').classList.toggle('hidden', busy);
  $('icon-stop').classList.toggle('hidden', !busy);
  $('typing').classList.toggle('show', busy);
}

/* ---------------- message rendering ---------------- */

function appendUserMessage(text, attachments, references) {
  const atts = attachments || [];
  const refs = references || [];
  const div = document.createElement('div');
  div.className = 'msg user';
  const bubble = document.createElement('div');
  bubble.className = 'bubble';
  // 附件/引用标签只展示名称与大小，不写入图片 dataUrl，避免消息存档膨胀。
  if (refs.length || atts.length) {
    const ctx = document.createElement('div');
    ctx.className = 'bubble-context';
    refs.forEach((ref) => {
      ctx.appendChild(ctxChipElement({ type: 'ref', label: ref.rel, title: ref.path || ref.rel }));
    });
    atts.forEach((att) => {
      ctx.appendChild(ctxChipElement({ type: 'att', label: att.name, title: att.path, meta: formatBytes(att.size) }));
    });
    bubble.appendChild(ctx);
  }
  if (text) {
    const body = document.createElement('div');
    body.className = 'bubble-text';
    body.textContent = text;
    bubble.appendChild(body);
  }
  div.appendChild(bubble);
  $('messages').appendChild(div);
  scrollBottom();
  persistMessages();
}

function appendAgentMessage(text) {
  const div = document.createElement('div');
  div.className = 'msg agent';
  const bubble = document.createElement('div');
  bubble.className = 'bubble';
  renderMarkdown(bubble, text);
  div.appendChild(bubble);
  $('messages').appendChild(div);
  scrollBottom();
}

function appendReasoning(text) {
  const details = document.createElement('details');
  details.className = 'msg reasoning';
  const summary = document.createElement('summary');
  summary.textContent = '思考过程（点击展开）';
  const body = document.createElement('div');
  body.className = 'r-body';
  renderMarkdown(body, text);
  details.appendChild(summary);
  details.appendChild(body);
  $('messages').appendChild(details);
  scrollBottom();
}

function startCard(item, title) {
  const el = document.createElement('div');
  el.className = 'msg card';
  el.innerHTML =
    '<div class="card-head"><span class="card-title"></span><span class="chip in-progress">运行中</span></div>' +
    '<pre class="card-cmd"></pre><pre class="card-output"></pre><div class="card-meta"></div>';
  el.querySelector('.card-title').textContent = title;
  $('messages').appendChild(el);
  state.itemEls.set(item.id, el);
  scrollBottom();
  return el;
}

function setChip(el, type, label) {
  const chip = el.querySelector('.chip');
  if (!chip) return;
  chip.className = 'chip ' + type;
  chip.textContent = label;
}

function startCommandItem(item) {
  const el = startCard(item, '命令执行');
  el.querySelector('.card-cmd').textContent = (item.command || []).join(' ');
}

function completeCommandItem(item) {
  let el = state.itemEls.get(item.id);
  if (!el) { startCommandItem(item); el = state.itemEls.get(item.id); }
  el.querySelector('.card-output').textContent = item.aggregatedOutput || '';
  const statusType = (item.status && item.status.type) || (item.exitCode === 0 ? 'completed' : 'failed');
  if (statusType === 'failed') setChip(el, 'failed', '失败');
  else setChip(el, 'completed', '已完成');
  el.querySelector('.card-meta').textContent = '退出码 ' + (item.exitCode == null ? '-' : item.exitCode);
}

function startFileItem(item) {
  const el = startCard(item, '文件变更');
  el.querySelector('.card-cmd').textContent = '补丁准备中…';
}

function completeFileItem(item) {
  let el = state.itemEls.get(item.id);
  if (!el) { startFileItem(item); el = state.itemEls.get(item.id); }
  const changes = item.changes || [];
  el.querySelector('.card-cmd').textContent = changes.length
    ? changes.map((c) => (c.kind === 'remove' ? '删除 ' : '新增 ') + c.path).join('\n')
    : '文件已更新';
  el.querySelector('.card-output').textContent = item.aggregatedOutput || '';
  const statusType = (item.status && item.status.type) || 'completed';
  setChip(el, statusType === 'failed' ? 'failed' : 'completed', statusType === 'failed' ? '失败' : '已完成');
}

/* ---------------- tool call cards (web_search / web_fetch 等) ----------------
   纵向折叠卡片：折叠时仅一行（图标 + function_call + 工具名 + 状态），
   点击头部展开；参数与结果各自分区，超长内容默认收起（渐隐截断），
   可单独展开/收起。 */

// Pretty-print the raw JSON arguments; fall back to the raw string.
// 美化原始 JSON 参数；解析失败时回退为原始字符串。
function formatToolArgs(raw) {
  try { return JSON.stringify(JSON.parse(raw), null, 2); } catch (e) { return raw || ''; }
}

// Clamp height (px) beyond which a section offers an expand toggle.
// 超过该高度（px）的分区才提供展开按钮。
const TOOL_CLAMP = 140;

function startToolCallItem(item) {
  const el = document.createElement('div');
  el.className = 'msg tool-call folded';
  el.innerHTML =
    '<div class="tc-head" title="点击展开/收起">' +
      '<span class="tc-glyph">ƒ</span>' +
      '<span class="tc-label">function_call</span>' +
      '<span class="tc-tool"></span>' +
      '<span class="chip in-progress">运行中</span>' +
      '<span class="tc-arrow">▾</span>' +
    '</div>' +
    '<div class="tc-body">' +
      '<div class="tc-sec" data-sec="args">' +
        '<div class="tc-sec-head"><span class="tc-sec-title"></span>' +
        '<button class="tc-toggle" type="button"></button></div>' +
        '<pre class="tc-pre"></pre>' +
      '</div>' +
      '<div class="tc-sec tc-empty" data-sec="output">' +
        '<div class="tc-sec-head"><span class="tc-sec-title"></span>' +
        '<button class="tc-toggle" type="button"></button></div>' +
        '<pre class="tc-pre"></pre>' +
      '</div>' +
    '</div>';
  el.querySelector('.tc-tool').textContent = item.tool || '';
  el.querySelector('[data-sec="args"] .tc-pre').textContent = formatToolArgs(item.arguments);
  $('messages').appendChild(el);
  state.itemEls.set(item.id, el);
  scrollBottom();
  return el;
}

function completeToolCallItem(item) {
  let el = state.itemEls.get(item.id);
  if (!el) el = startToolCallItem(item);
  const sec = el.querySelector('[data-sec="output"]');
  sec.querySelector('.tc-pre').textContent = item.output || '';
  sec.classList.toggle('tc-empty', !item.output);
  const statusType = (item.status && item.status.type) || item.status || 'completed';
  setChip(el, statusType === 'failed' ? 'failed' : 'completed', statusType === 'failed' ? '失败' : '已完成');
  if (!el.classList.contains('folded')) refreshToolClamps(el);
  scrollBottom();
}

// Show per-section expand/collapse only when the content actually overflows.
// 仅当内容真实溢出时才显示分区的展开/收起按钮。
function refreshToolClamps(el) {
  el.querySelectorAll('.tc-sec').forEach((sec) => {
    const pre = sec.querySelector('.tc-pre');
    const btn = sec.querySelector('.tc-toggle');
    if (sec.classList.contains('open')) {
      pre.classList.remove('tc-clamped');
      btn.textContent = '收起';
      btn.classList.remove('hidden');
      return;
    }
    const overflow = pre.scrollHeight > TOOL_CLAMP + 12;
    pre.classList.toggle('tc-clamped', overflow);
    btn.textContent = overflow ? '展开' : '';
    btn.classList.toggle('hidden', !overflow);
  });
}

// Tool-call card interactions use EVENT DELEGATION on #messages (bound once
// in init): per-card listeners die when the message HTML is replaced by
// restoreMessages(), which is exactly why the fold/expand buttons "stopped
// working" after a workspace/conversation switch.
// 工具调用卡片的交互通过 #messages 上的事件委托实现（init 时绑定一次）：
// restoreMessages() 用 innerHTML 整体替换消息后，按卡片绑定的监听器会全部
// 丢失——这正是切换工作区/会话后展开按钮失灵的原因。
function bindMessagesDelegation() {
  $('messages').addEventListener('click', (e) => {
    const card = e.target.closest('.tool-call');
    if (!card || !$('messages').contains(card)) return;
    // Per-section 展开/收起.
    const toggle = e.target.closest('.tc-toggle');
    if (toggle) {
      toggle.closest('.tc-sec').classList.toggle('open');
      refreshToolClamps(card);
      return;
    }
    // Header click folds/unfolds the whole card.
    // 点击头部折叠/展开整张卡片。
    if (e.target.closest('.tc-head')) {
      card.classList.toggle('folded');
      if (!card.classList.contains('folded')) refreshToolClamps(card);
    }
  });
}

/* ---------------- approval cards ---------------- */

// 审批卡片的分层区块：label 为小标签，text 为该层内容；
// 超长内容（如 diff）限高滚动，不与其它层挤在一起。
function apSec(name, label, text, clamp) {
  return '<div class="ap-sec" data-sec="' + name + '">' +
    '<span class="ap-label">' + esc(label) + '</span>' +
    '<pre class="ap-pre' + (clamp ? ' ap-clamp' : '') + '">' + esc(text) + '</pre>' +
    '</div>';
}

function showApprovalCard(msg) {
  const p = msg.params || {};
  const isPatch = msg.method === 'applyPatchApproval';
  const el = document.createElement('div');
  el.className = 'msg card approval-card';
  let sections = '';
  if (isPatch) {
    const entries = Object.entries(p.fileChanges || {});
    const listing = entries.map(([fp, c]) => (c && c.changeKind === 'remove' ? '删除 ' : '新增 ') + fp).join('\n');
    const diffs = entries.map(([, c]) => (c && c.diff) || '').join('\n');
    sections = apSec('files', '变更文件', listing || '(无文件)', false) +
      (diffs ? apSec('diff', '差异内容', diffs, true) : '');
  } else {
    sections = apSec('cmd', '命令', (p.command || []).join(' '), false) +
      (p.cwd ? apSec('cwd', '工作目录', p.cwd, false) : '');
  }
  el.innerHTML = '<div class="card-head"><span class="card-title"></span><span class="chip pending">待审批</span></div>' +
    sections + '<div class="approval-actions"><button class="btn-accept">允许</button><button class="btn-decline">拒绝</button></div>';
  el.querySelector('.card-title').textContent = isPatch ? '补丁应用审批' : '命令执行审批';
  $('messages').appendChild(el);
  scrollBottom();
  el.querySelector('.btn-accept').addEventListener('click', () => resolveApproval(el, msg.id, 'accept'));
  el.querySelector('.btn-decline').addEventListener('click', () => resolveApproval(el, msg.id, 'decline'));
}

function resolveApproval(el, id, decision) {
  actx.rpc.respond(id, { decision });
  const actions = el.querySelector('.approval-actions');
  if (actions) actions.remove();
  setChip(el, decision === 'accept' ? 'completed' : 'failed', decision === 'accept' ? '已允许' : '已拒绝');
}

/* ---------------- server notification dispatch ---------------- */

function handleNotification(msg) {
  const params = msg.params || {};
  switch (msg.method) {
    case 'turn/start':
      if (params.conversationId === state.conversationId) {
        setBusyUI(true);
      }
      break;
    case 'item/started':
      handleItem(params, false);
      break;
    case 'item/completed':
      handleItem(params, true);
      break;
    case 'turn/completed':
      if (params.conversationId === state.conversationId) {
        setBusyUI(false);
        persistMessages();
      }
      break;
    case 'turn/failed':
      showErrorBar('任务失败：' + ((params.error && params.error.message) || '未知错误'));
      if (params.conversationId === state.conversationId) {
        setBusyUI(false);
        persistMessages();
      }
      break;
    case 'turn/aborted':
      addSystemNote('任务已中断' + (params.reason ? '（' + params.reason + '）' : ''));
      if (params.conversationId === state.conversationId) {
        setBusyUI(false);
        persistMessages();
      }
      break;
    case 'turn/tokenCount':
      // 每轮结束时后端回报 token 用量；input 即当前上下文规模。
      if (params.conversationId === state.conversationId) {
        state.tokens.input = params.inputTokens || 0;
        state.tokens.output += params.outputTokens || 0;
        updateTokenRing();
        persistTokens(state.conversationId); // 重启/切回后圆环仍可见
      }
      break;
    case 'context/compacted': {
      // 上下文压缩完成：成功时切换到新会话 id 并迁移前端状态/存档；
      // 失败时仅提示错误并恢复按键。
      const oldId = params.conversationId;
      if (oldId && state.conversationId && oldId !== state.conversationId) break;
      state.compacting = false;
      setCompactingUI(false);
      if (params.error) {
        toast('上下文压缩失败：' + params.error);
        break;
      }
      if (oldId && params.newConversationId && oldId !== params.newConversationId) {
        applyCompactedConversation(oldId, params.newConversationId);
      }
      break;
    }
    case 'error':
      showErrorBar(params.message || '服务端错误');
      break;
    case 'execCommandApproval':
    case 'applyPatchApproval':
      showApprovalCard(msg);
      break;
    default:
      break; // unknown notifications are ignored
  }
}

function handleItem(params, completed) {
  if (params.conversationId !== state.conversationId) return;
  const item = params.item || {};
  if (item.type === 'agentMessage') {
    if (completed) appendAgentMessage(item.text || '');
  } else if (item.type === 'agentReasoning') {
    if (completed) appendReasoning(item.text || '');
  } else if (item.type === 'commandExecution') {
    if (completed) completeCommandItem(item);
    else startCommandItem(item);
  } else if (item.type === 'fileChange') {
    if (completed) completeFileItem(item);
    else startFileItem(item);
  } else if (item.type === 'toolCall') {
    if (completed) completeToolCallItem(item);
    else startToolCallItem(item);
  }
}

/* ---------------- conversation & turn control ---------------- */

async function createConversation() {
  // Assemble newConversation params: the workspace entry's per-workspace
  // settings win over the global dropdown selections.
  // 组装 newConversation 参数：工作区级设置优先于全局下拉选择。
  const ws = loadWorkspaces().find((w) => w.name === state.workspaceName) || null;
  const params = { cwd: state.workspace };
  const model = (ws && ws.model) || state.settings.model;
  if (model) params.model = model;
  if (ws && ws.instructions) params.instructions = ws.instructions;
  // 审批策略与沙箱不再由会话请求传入：它们是「模型管理」里按供应商
  // 配置、存 providers.json，随激活供应商在服务端生效。
  const res = await actx.rpc.request('newConversation', params);
  state.conversationId = res.conversationId;
  // Bind the backend conversationId back onto the workspace; it keys the
  // workspace's persisted messages.
  // 后端返回的 conversationId 回写到工作区，作为其消息存档的唯一 key。
  if (ws) {
    const list = loadWorkspaces();
    const entry = list.find((w) => w.name === state.workspaceName);
    if (entry) { entry.conversationId = res.conversationId; saveWorkspaces(list); }
  }
  touchRecent(res.conversationId, state.workspaceName, ws ? null : '新的任务');
  renderRecentList();
  return res;
}

async function startNewTask() {
  if (state.compacting) { toast('正在压缩上下文，请稍候'); return; }
  if (state.busy) { toast('请先停止当前任务'); return; }
  if (!state.ready) { toast('正在连接 app-server…'); return; }
  hideErrorBar();
  persistMessages(); // 换新会话前，把当前消息存回它的 conversationId
  clearMessages();
  clearComposerContext();
  state.conversationId = null;
  try {
    await createConversation();
    toast('已创建新任务');
  } catch (err) {
    state.conversationId = null;
    showErrorBar('创建会话失败：' + err.message + '（如未配置 API Key，请先运行 actx login）');
  }
}

async function handleSend() {
  if (!state.ready) { toast('正在连接 app-server…'); return; }
  if (state.compacting) { toast('正在压缩上下文，请稍候'); return; }
  if (state.busy) { toast('当前任务进行中，可点击停止按钮中断'); return; }
  const input = $('prompt-input');
  const text = input.value.trim();
  const attachments = state.attachments.slice();
  const references = state.references.slice();
  if (!text && !attachments.length && !references.length) return;
  if (!state.conversationId) {
    try {
      await createConversation();
    } catch (err) {
      showErrorBar('创建会话失败：' + err.message + '（如未配置 API Key，请先运行 actx login）');
      return;
    }
  }
  appendUserMessage(text, attachments, references);
  input.value = '';
  state.attachments = [];
  state.references = [];
  renderComposerChips();
  closeContextPanel();
  autoResize();
  hideErrorBar();
  // 最近列表：默认任务用首条消息命名，并把当前会话置顶；仅附件/引用时用其名称兜底。
  const rec = loadRecents().find((r) => r.id === state.conversationId);
  if (rec && !rec.wsName && !rec.name) {
    const titleSource = text || (attachments[0] ? attachments[0].name : references[0] ? references[0].rel : '');
    touchRecent(state.conversationId, null, titleSource.length > 24 ? titleSource.slice(0, 24) + '…' : titleSource);
  } else {
    touchRecent(state.conversationId);
  }
  renderRecentList();
  try {
    const payloadText = await buildTurnText(text, attachments, references);
    await sendTurn(payloadText);
  } catch (err) {
    showErrorBar('发送失败：' + err.message);
  }
}

// Send one user turn; if the thread died with the previous app-server
// process (thread not found), first try to resume it from the on-disk
// rollout under the SAME id — the per-thread log (~/.ACTX/logs/<id>.log)
// keeps appending, so the whole conversation stays in one traceable file.
// Only when no rollout exists (thread never got a turn, or was deleted)
// fall back to opening a fresh conversation and migrating the archive.
// 发送一条用户消息；若线程已随上次 app-server 进程消失（thread not
// found），先尝试用相同 id 从磁盘 rollout 恢复——按线程的日志
// （~/.ACTX/logs/<id>.log）继续追加，整段对话保持在同一个可追溯文件里。
// 仅当没有 rollout（该会话从未跑过轮次，或已被删除）时才回退到重开
// 会话并迁移消息存档。
async function sendTurn(text) {
  const payload = { items: [{ type: 'text', text }] };
  try {
    await actx.rpc.request('sendUserTurn', { conversationId: state.conversationId, ...payload });
    return;
  } catch (err) {
    if (!/thread not found/i.test(err.message)) throw err;
  }
  // 线程失效：先按保存的 id 从磁盘恢复（同 id 续写日志）。
  const oldId = state.conversationId;
  try {
    await actx.rpc.request('thread/resume', { threadId: oldId, legacy: true });
    await actx.rpc.request('sendUserTurn', { conversationId: oldId, ...payload });
    if (!state.staleThreads) addSystemNote('已从本地存档恢复会话');
    return;
  } catch (e) {
    // 没有可恢复的存档：走静默重建回退。
  }
  // 静默重建。把旧会话的消息存档迁移到新 id 下，历史不丢。
  // 启动时已检测到重启（staleThreads）则完全不打扰；会话中途崩溃才提示。
  state.conversationId = null;
  await createConversation();
  if (oldId && oldId !== state.conversationId) {
    // 旧会话的消息仍在 DOM 里：直接写入新 id 的 JSONL 存档并删掉旧文件。
    persistMessages();
    actx.messages.delete(oldId).catch(() => {});
    // 最近条目同步迁移到新 id。
    updateRecentId(oldId, state.conversationId);
    renderRecentList();
  }
  if (!state.staleThreads) {
    addSystemNote('原会话已失效（app-server 已重启），已自动开启新会话');
  }
  await actx.rpc.request('sendUserTurn', { conversationId: state.conversationId, ...payload });
}

async function handleStop() {
  if (!state.busy || !state.conversationId) return;
  try {
    await actx.rpc.request('interruptConversation', { conversationId: state.conversationId });
    addSystemNote('正在停止当前任务…');
  } catch (err) {
    toast('停止失败：' + err.message);
  }
}

async function loadModels() {
  try {
    const res = await actx.rpc.request('model/list', {});
    state.modelList = (res.data || []).map((m) => m.id);
    const cur = state.modelList.includes(state.settings.model)
      ? state.settings.model
      : state.modelList[0];
    state.settings.model = cur || '';
    updateModelBtn();
  } catch (err) {
    state.modelList = [];
    updateModelBtn('（加载失败）');
  }
}

function updateModelBtn(fallback) {
  $('model-btn-label').textContent = state.settings.model || fallback || '选择模型';
}

/* ---------------- 模型选择面板 + 模型管理 ----------------
   面板列出当前启用供应商的模型；「模型管理」弹窗可添加/切换
   国内外主流 OpenAI 兼容供应商并填 API Key（存本机 providers.json）。 */

let mpSelected = null; // 模型管理弹窗中当前选中的供应商
let mpProviders = [];  // 当前弹窗加载的供应商列表

function toggleModelPanel(force) {
  const panel = $('model-panel');
  const show = force !== undefined ? force : panel.classList.contains('hidden');
  if (!show) { panel.classList.add('hidden'); return; }
  renderModelItems();
  panel.classList.remove('hidden');
  const btn = $('model-btn').getBoundingClientRect();
  panel.style.visibility = 'hidden';
  panel.style.top = '0';
  panel.style.left = '0';
  requestAnimationFrame(() => {
    const pw = panel.offsetWidth, ph = panel.offsetHeight;
    // gBCR 返回视觉（缩放后）坐标，style.left/top 是布局坐标；
    // 字体大小 zoom ≠ 100% 时需除以 zoom 换算，否则弹层会跑出窗口右缘。
    const z = parseFloat(document.documentElement.style.zoom) || 1;
    panel.style.top = Math.max(8, btn.top / z - ph - 8) + 'px';
    panel.style.left = Math.max(8, Math.min(btn.right / z - pw, window.innerWidth - pw - 8)) + 'px';
    panel.style.visibility = 'visible';
  });
}

function renderModelItems() {
  const box = $('model-items');
  box.innerHTML = '';
  state.modelList.forEach((id) => {
    const item = document.createElement('div');
    item.className = 'model-item';
    const name = document.createElement('span');
    name.textContent = id;
    item.appendChild(name);
    if (id === state.settings.model) {
      const cur = document.createElement('span');
      cur.className = 'mi-current';
      cur.textContent = '当前';
      item.appendChild(cur);
    }
    item.addEventListener('click', () => {
      state.settings.model = id;
      updateModelBtn();
      toggleModelPanel(false);
      toast('新会话使用模型 ' + id);
    });
    box.appendChild(item);
  });
}

async function openModelMgr() {
  toggleModelPanel(false);
  mpSelected = null;
  let providers;
  try {
    const res = await actx.rpc.request('modelProvider/list', {});
    providers = res.providers || [];
  } catch (err) {
    toast('加载供应商失败：' + err.message);
    return;
  }
  renderProviderSelect(providers);
  $('mp-modal').classList.remove('hidden');
}

// 厂商用下拉框选择，选项文字带配置状态；选中即把该厂商的配置填进表单。
function renderProviderSelect(providers) {
  mpProviders = providers;
  const sel = $('mp-provider');
  sel.innerHTML = '';
  providers.forEach((p) => {
    const opt = document.createElement('option');
    opt.value = p.name;
    const status = p.active ? '（使用中）' : (p.hasKey ? '（已配置）' : '');
    opt.textContent = p.label + status;
    sel.appendChild(opt);
  });
  // 默认选中「使用中」的厂商，否则第一个。
  const active = providers.find((p) => p.active);
  const initial = active || providers[0];
  if (initial) selectProvider(initial);
}

function selectProvider(p) {
  mpSelected = p.name;
  $('mp-provider').value = p.name;
  // 本地配置读取提示：表单里的值来自 ~/.ACTX/providers.json 时明示给用户。
  const note = $('mp-local-note');
  const hasLocal = p.hasKey || p.baseUrl || (p.models && p.models.length);
  if (hasLocal) {
    const bits = [];
    bits.push(p.hasKey ? 'API Key 已保存（不回显）' : 'API Key 未配置');
    if (p.models && p.models.length) bits.push('模型 ' + p.models.join('、'));
    if (p.baseUrl) bits.push('地址 ' + p.baseUrl);
    note.textContent = '已读取本地配置：' + bits.join('，');
    note.classList.remove('hidden');
  } else {
    note.textContent = '';
    note.classList.add('hidden');
  }
  $('mp-key').value = '';
  $('mp-baseurl').value = p.baseUrl || '';
  $('mp-model').value = (p.models && p.models[0]) || '';
  $('mp-approval').value = p.approvalPolicy || 'on-request';
  $('mp-sandbox').value = p.sandboxPolicy || 'workspace-write';
  $('mp-extra').value = p.extraParams ? JSON.stringify(p.extraParams) : '';
  $('mp-effort').value = p.reasoningEffort || '';
  $('mp-summary').value = p.reasoningSummary || '';
  $('mp-instructions').value = p.baseInstructions || '';
  $('mp-websearch').checked = !!p.toolsWebSearch;
  // 上下文窗口滑块：200K–1M、步进 100K，默认停在 300K 档。已存值在
  // 范围内则勾选自定义并定位到最近档位；否则保持"使用模型默认"。
  const ctxCustom = $('mp-ctxwin-custom');
  const ctxRange = $('mp-ctxwin');
  const saved = parseInt(p.modelContextWindow, 10);
  if (saved > 0) {
    ctxCustom.checked = true;
    ctxRange.disabled = false;
    ctxRange.value = Math.min(Math.max(saved, 200000), 1000000);
    updateCtxWinLabel();
  } else {
    ctxCustom.checked = false;
    ctxRange.disabled = true;
    ctxRange.value = 300000;
    $('mp-ctxwin-label').textContent = '使用模型默认';
  }
  if (p.console) $('mp-key').placeholder = '粘贴 API Key（' + p.console + ' 获取）';
  // 表单值已按该厂商刷新，同步高级下拉框触发按钮上的文案。
  refreshFancySelects();
  // 官网入口：跳转该厂商的控制台去申请 Key / 开通付费。
  const consoleBox = $('mp-console');
  if (p.console) {
    consoleBox.classList.remove('hidden');
    const link = $('mp-console-link');
    link.textContent = p.console;
    link.dataset.href = p.console;
  } else {
    consoleBox.classList.add('hidden');
  }
}

// 保存失败的中文提示：后端校验信息是英文技术文案，按关键词映射成可操作的提示，
// 未识别的统一给通用文案，不透传原始错误。
function friendlySaveError(message) {
  const msg = String(message || '');
  if (/invalid approvalPolicy/.test(msg)) return '审批策略无效，请重新选择';
  if (/invalid sandboxPolicy/.test(msg)) return '沙箱策略无效，请重新选择';
  if (/unknown provider/.test(msg)) return '未知的模型厂商，请重新选择';
  if (/extraParams/.test(msg)) return '推理参数格式错误，需要 JSON 对象，例如 {"reasoning": {"enabled": true}}';
  if (/reasoningEffort/.test(msg)) return '推理强度取值无效';
  if (/reasoningSummary/.test(msg)) return '推理摘要取值无效';
  if (/invalid modelProvider\/save params/.test(msg)) return '表单参数不完整，请检查后重试';
  return '保存失败，请检查配置后重试';
}

async function saveModelProvider() {
  if (!mpSelected) { toast('请先选择供应商'); return; }
  // 推理参数：必须为 JSON 对象；留空则不修改已保存的值。
  let extra;
  const extraText = $('mp-extra').value.trim();
  if (extraText) {
    try {
      extra = JSON.parse(extraText);
      if (typeof extra !== 'object' || Array.isArray(extra) || extra === null) throw new Error('not an object');
    } catch (err) {
      toast('推理参数必须是 JSON 对象，例如 {"reasoning": {"enabled": true}}');
      return;
    }
  }
  const params = {
    provider: mpSelected,
    baseUrl: $('mp-baseurl').value.trim(),
    model: $('mp-model').value.trim(),
    apiKey: $('mp-key').value.trim(),
    approvalPolicy: $('mp-approval').value,
    sandboxPolicy: $('mp-sandbox').value,
    reasoningEffort: $('mp-effort').value,
    reasoningSummary: $('mp-summary').value,
    toolsWebSearch: $('mp-websearch').checked,
    activate: true,
    // 热替换当前活跃会话：下一轮立即使用新供应商/模型（旧会话无需重建）。
    conversationId: state.conversationId || '',
  };
  if (extra) params.extraParams = extra;
  const instructions = $('mp-instructions').value.trim();
  if (instructions) params.baseInstructions = instructions;
  // 只在勾选"自定义上下文窗口"时保存；否则沿用模型默认。
  if ($('mp-ctxwin-custom').checked) {
    params.modelContextWindow = parseInt($('mp-ctxwin').value, 10);
  }
  try {
    const res = await actx.rpc.request('modelProvider/save', params);
    $('mp-modal').classList.add('hidden');
    state.settings.model = res.model || state.settings.model;
    updateModelBtn();
    if (res.contextWindow > 0) {
      state.contextWindow = res.contextWindow;
      updateTokenRing();
      if (uiTooltipEl && !uiTooltipEl.classList.contains('hidden')) {
        uiTooltipEl.textContent = tokenRingTooltipText();
      }
    }
    await loadModels();
    toast(state.conversationId
      ? '已启用 ' + mpSelected + '（' + state.settings.model + '），当前会话下轮生效'
      : '已启用 ' + mpSelected + '（' + state.settings.model + '）');
  } catch (err) {
    toast(friendlySaveError(err && err.message));
  }
}

/* ---------------- 高级下拉框（fancy select） ----------------
   把原生 <select> 包装成自定义下拉：触发按钮 + 弹出列表 + 选中勾标，
   视觉与整体主题一致。原生 select 仍留在 DOM 中作为唯一数据源
   （视觉隐藏），既有读写 value / 监听 change 的代码完全不受影响。 */
const fancySelects = new Map(); // select element -> { root, label }

function fancyRefresh(select) {
  const ui = fancySelects.get(select);
  if (!ui) return;
  const opt = select.selectedOptions[0];
  ui.label.textContent = opt ? opt.textContent : '';
}

function fancyCloseAll() {
  for (const ui of fancySelects.values()) ui.root.classList.remove('open');
}

function enhanceSelect(select) {
  if (fancySelects.has(select)) return;
  const root = document.createElement('div');
  root.className = 'fancy-select';
  select.parentNode.insertBefore(root, select);
  root.appendChild(select); // 原生 select 被 CSS 视觉隐藏，仅作数据源

  const trigger = document.createElement('button');
  trigger.type = 'button';
  trigger.className = 'fancy-trigger';
  const label = document.createElement('span');
  label.className = 'fancy-label';
  const caret = document.createElement('span');
  caret.className = 'fancy-caret';
  trigger.append(label, caret);

  const popup = document.createElement('div');
  popup.className = 'fancy-popup';

  root.append(trigger, popup);

  // 每次展开都按 select 当前 options 重建列表（厂商选项是动态生成的）。
  const rebuild = () => {
    popup.innerHTML = '';
    Array.from(select.options).forEach((opt) => {
      const item = document.createElement('div');
      item.className = 'fancy-item' + (opt.selected ? ' selected' : '');
      const check = document.createElement('span');
      check.className = 'fancy-check';
      check.textContent = opt.selected ? '✓' : '';
      const text = document.createElement('span');
      text.className = 'fancy-text';
      text.textContent = opt.textContent;
      item.append(check, text);
      item.addEventListener('click', () => {
        select.value = opt.value;
        select.dispatchEvent(new Event('change'));
        rebuild();
        root.classList.remove('open');
      });
      popup.appendChild(item);
    });
    fancyRefresh(select);
  };

  trigger.addEventListener('click', (e) => {
    e.stopPropagation();
    const willOpen = !root.classList.contains('open');
    fancyCloseAll();
    if (willOpen) { rebuild(); root.classList.add('open'); }
  });
  root.addEventListener('keydown', (e) => { if (e.key === 'Escape') root.classList.remove('open'); });

  fancySelects.set(select, { root, label });
  fancyRefresh(select);
}

// select.value 被代码直接赋值后调用，同步触发按钮上的文案。
function refreshFancySelects() {
  for (const sel of fancySelects.keys()) fancyRefresh(sel);
}

// 点击组件外部时收起所有弹出列表。
document.addEventListener('click', (e) => {
  if (!e.target.closest('.fancy-select')) fancyCloseAll();
});

function bindModelUI() {
  // 官网链接：经主进程用系统浏览器打开（CSP 不放行外链导航）。
  $('mp-console-link').addEventListener('click', (e) => {
    e.preventDefault();
    const href = e.currentTarget.dataset.href || '';
    if (/^https?:\/\//.test(href) && actx.window && actx.window.openExternal) actx.window.openExternal(href);
  });
  $('model-btn').addEventListener('click', (e) => {
    e.stopPropagation();
    toggleModelPanel();
  });
  $('open-model-mgr').addEventListener('click', (e) => {
    e.stopPropagation();
    openModelMgr();
  });
  document.addEventListener('click', (e) => {
    if (!e.target.closest('#model-panel') && !e.target.closest('#model-btn')) toggleModelPanel(false);
  });
  $('mp-close').addEventListener('click', () => $('mp-modal').classList.add('hidden'));
  $('mp-cancel').addEventListener('click', () => $('mp-modal').classList.add('hidden'));
  $('mp-provider').addEventListener('change', (e) => {
    const p = mpProviders.find((x) => x.name === e.target.value);
    if (p) selectProvider(p);
  });
  $('mp-modal').addEventListener('click', (e) => {
    if (e.target === $('mp-modal')) $('mp-modal').classList.add('hidden');
  });
  $('mp-save').addEventListener('click', saveModelProvider);
  // 模型配置弹窗里的 5 个下拉框统一升级为自定义高级样式。
  ['mp-provider', 'mp-approval', 'mp-sandbox', 'mp-effort', 'mp-summary']
    .forEach((id) => enhanceSelect($(id)));
  // 上下文窗口滑块：勾选"自定义"才可拖动；拖动时实时刷新档位文案。
  $('mp-ctxwin-custom').addEventListener('change', (e) => {
    const range = $('mp-ctxwin');
    range.disabled = !e.target.checked;
    if (e.target.checked) updateCtxWinLabel();
    else $('mp-ctxwin-label').textContent = '使用模型默认';
  });
  $('mp-ctxwin').addEventListener('input', updateCtxWinLabel);
}

// 上下文窗口滑块的档位文案，例如 "30K（30,000 tokens）"。
function updateCtxWinLabel() {
  const v = parseInt($('mp-ctxwin').value, 10);
  if (v > 0) $('mp-ctxwin-label').textContent = formatTokenCount(v) + '（' + v.toLocaleString() + ' tokens）';
}

/* ---------------- UI bindings ---------------- */

function bindTitlebar() {
  $('btn-min').addEventListener('click', () => actx.window.minimize());
  $('btn-max').addEventListener('click', () => actx.window.maximize());
  $('btn-close').addEventListener('click', () => actx.window.close());
  actx.window.onMaximized((maxed) => {
    $('icon-max').classList.toggle('hidden', maxed);
    $('icon-restore').classList.toggle('hidden', !maxed);
  });

  document.querySelectorAll('.tb-menu').forEach((menu) => {
    menu.querySelector('.tb-menu-label').addEventListener('click', (e) => {
      e.stopPropagation();
      const wasOpen = menu.classList.contains('open');
      closeMenus();
      if (!wasOpen) menu.classList.add('open');
    });
  });
  document.addEventListener('click', closeMenus);
  document.querySelectorAll('.tb-item').forEach((item) => {
    item.addEventListener('click', () => {
      closeMenus();
      const act = item.dataset.act;
      if (act === 'new-task') startNewTask();
      else if (act === 'quit') actx.window.close();
      else if (act === 'reload') location.reload();
      else if (act === 'theme') cycleTheme();
      else if (act === 'clear-chat') { clearMessages(); addSystemNote('已清空当前视图'); }
      else if (act === 'help') toggleHelp(true);
      else if (item.dataset.toast) toast(item.dataset.toast);
    });
  });
}

function closeMenus() {
  document.querySelectorAll('.tb-menu.open').forEach((m) => m.classList.remove('open'));
}

function switchTab(tab) {
  $('tab-code').classList.toggle('active', tab === 'code');
  $('tab-plugin').classList.toggle('active', tab === 'plugin');
  $('plugin-placeholder').classList.toggle('hidden', tab !== 'plugin');
}

function bindSidebar() {
  $('tab-code').addEventListener('click', () => switchTab('code'));
  $('tab-plugin').addEventListener('click', () => switchTab('plugin'));
  $('qa-new').addEventListener('click', startNewTask);
  $('qa-ask').addEventListener('click', () => toast('「需要我」功能即将上线'));
  $('qa-search').addEventListener('click', () => toast('搜索功能即将上线'));
  $('workspace-list').addEventListener('click', (e) => {
    // 三点按钮 → 操作菜单；其余区域 → 切换工作区
    const dots = e.target.closest('.ws-dots');
    if (dots) {
      openItemMenu(dots.closest('li'));
      return;
    }
    const item = e.target.closest('li');
    if (!item) return;
    switchWorkspace(item.dataset.name || '');
  });
  $('recent-list').addEventListener('click', (e) => {
    const dots = e.target.closest('.ws-dots');
    if (dots) {
      openRecentMenu(dots.closest('li'));
      return;
    }
    const item = e.target.closest('li');
    if (item) switchToRecent(item.dataset.id);
  });
  // 最近栏的 +：新建任务，不指定文件夹（使用仓库根目录）。
  $('recent-add').addEventListener('click', () => {
    if (state.busy) { toast('请先停止当前任务'); return; }
    state.workspace = state.repoRoot;
    state.workspaceName = null;
    renderWorkspaceList('');
    startNewTask();
  });
  // 底部状态栏的工作区标签：点击复用新建工作区弹窗。
  $('workspace-label').addEventListener('click', openWsModal);
  bindWsMenu();
  $('ws-add').addEventListener('click', openWsModal);
  $('ws-close').addEventListener('click', closeWsModal);
  $('ws-cancel').addEventListener('click', closeWsModal);
  $('ws-modal').addEventListener('click', (e) => {
    if (e.target === $('ws-modal')) closeWsModal();
  });
  $('ws-pick').addEventListener('click', async () => {
    const dir = await actx.pickDirectory();
    if (dir) {
      $('ws-dir-text').textContent = dir;
      $('ws-dir-text').title = dir;
      if (!$('ws-name').value.trim()) {
        $('ws-name').value = dir.split(/[\\/]/).pop() || '';
      }
    }
  });
  $('ws-create').addEventListener('click', createWorkspaceFromModal);
  $('ws-name').addEventListener('keydown', (e) => { if (e.key === 'Enter') createWorkspaceFromModal(); });
  $('feature-grid').addEventListener('click', (e) => {
    const item = e.target.closest('.feat');
    if (item) toast((item.dataset.name || '该功能') + ' 即将上线');
  });
}

/* ---------------- 工作区（localStorage 持久化，独立上下文） ----------------
   每个工作区 {name, path, instructions, conversationId}：path 为会话 cwd，
   instructions 为工作区级指令（追加在系统指令之后），conversationId 是后端
   会话 id，同时也是该工作区消息在 localStorage 里的唯一 key。
   切换工作区不清空上下文——各自的消息按 conversationId 独立存档还原。 */

const WS_KEY = 'actx.workspaces';

function loadWorkspaces() {
  try { return JSON.parse(localStorage.getItem(WS_KEY)) || []; } catch (e) { return []; }
}

function saveWorkspaces(list) {
  localStorage.setItem(WS_KEY, JSON.stringify(list));
}

// 消息存档改存 JSONL：每个会话一个文件 ~/.ACTX/front/messages/<id>.jsonl，
// 每行一次完整快照，追加写、恢复取最后一条有效快照（由主进程 IPC 落盘）。
// 快照同时携带 token 用量，避免 localStorage 未及时刷盘导致圆环数据丢失。
function persistMessages() {
  if (!state.conversationId) return;
  const html = $('messages').innerHTML;
  const tokens = { input: state.tokens.input, output: state.tokens.output };
  actx.messages.append(state.conversationId, html, tokens).catch(() => {});
}

async function restoreMessages(convId) {
  clearMessages();
  if (!convId) return;
  const rec = await actx.messages.read(convId).catch(() => null);
  if (rec && rec.html) $('messages').innerHTML = rec.html;
  // localStorage 里没有该会话用量时，用消息存档快照里的用量兜底。
  if (rec && rec.tokens && !loadTokenStore()[convId]) {
    state.tokens = { input: rec.tokens.input || 0, output: rec.tokens.output || 0 };
    updateTokenRing();
  } else {
    restoreTokens(convId); // 恢复该会话的圆环用量
  }
  scrollBottom();
}

// 一次性把旧版 localStorage 的整包消息存档迁移为按会话的 JSONL 文件；
// 全部写成功后再清掉旧 key，失败则保留以便下次启动重试。
async function migrateLegacyMessages() {
  let store;
  try {
    store = JSON.parse(localStorage.getItem('actx.messages')) || {};
  } catch (e) {
    store = {};
  }
  const ids = Object.keys(store);
  if (!ids.length) return;
  let ok = true;
  for (const id of ids) {
    if (typeof store[id] !== 'string') continue;
    try {
      await actx.messages.append(id, store[id]);
    } catch (e) {
      ok = false;
    }
  }
  if (ok) localStorage.removeItem('actx.messages');
}

/* ---------------- 最近会话（工作区项目 + 默认新建任务） ----------------
   localStorage 'actx.recents'：[{id, wsName, name, ts}]，按最近使用排序。
   wsName 非空表示该会话属于某工作区（点按回到该工作区）；为空表示
   未选工作区的新建任务（点按直接恢复该会话上下文）。 */

const RECENT_KEY = 'actx.recents';
const RECENT_MAX = 30;

function loadRecents() {
  try { return JSON.parse(localStorage.getItem(RECENT_KEY)) || []; } catch (e) { return []; }
}

function saveRecents(list) {
  localStorage.setItem(RECENT_KEY, JSON.stringify(list));
}

// 记录/刷新一个最近会话：按 id 去重置顶；wsName/name/pinned 未传时保留
// 旧值。排序规则：置顶条目永远在前，其余按最近使用时间倒序。
function touchRecent(convId, wsName, name, pinned) {
  if (!convId) return;
  const list = loadRecents();
  const prev = list.find((r) => r.id === convId);
  const rest = list.filter((r) => r.id !== convId);
  rest.unshift({
    id: convId,
    wsName: wsName !== undefined ? (wsName || null) : (prev ? prev.wsName : null),
    name: name || (prev ? prev.name : ''),
    pinned: pinned !== undefined ? !!pinned : !!(prev && prev.pinned),
    ts: Date.now(),
  });
  rest.sort((a, b) => (b.pinned ? 1 : 0) - (a.pinned ? 1 : 0) || b.ts - a.ts);
  saveRecents(rest.slice(0, RECENT_MAX));
}

// 会话失效重建后，把最近条目迁移到新 id。
function updateRecentId(oldId, newId) {
  if (!oldId || !newId || oldId === newId) return;
  const entry = loadRecents().find((r) => r.id === oldId);
  if (!entry) return;
  saveRecents(loadRecents().filter((r) => r.id !== oldId && r.id !== newId));
  touchRecent(newId, entry.wsName, entry.name, entry.pinned);
}

// 置顶/取消置顶一个最近条目。
function pinRecent(id) {
  const list = loadRecents();
  const entry = list.find((r) => r.id === id);
  if (!entry) { closeWsMenu(); return; }
  entry.pinned = !entry.pinned;
  list.sort((a, b) => (b.pinned ? 1 : 0) - (a.pinned ? 1 : 0) || b.ts - a.ts);
  saveRecents(list);
  renderRecentList();
  closeWsMenu();
}

function renderRecentList() {
  const ul = $('recent-list');
  ul.innerHTML = '';
  loadRecents().forEach((r) => {
    const li = document.createElement('li');
    li.dataset.id = r.id;
    if (r.id === state.conversationId) li.classList.add('active');
    li.title = (r.wsName ? '工作区：' + r.wsName + '\n' : '') + r.id;
    const span = document.createElement('span');
    span.className = 'ws-item-name';
    span.textContent = r.name || r.wsName || '新的任务';
    li.appendChild(span);
    if (r.pinned) {
      const pin = document.createElement('span');
      pin.className = 'recent-pin';
      pin.textContent = '置顶';
      li.appendChild(pin);
    }
    if (r.wsName) {
      const tag = document.createElement('span');
      tag.className = 'recent-ws';
      tag.textContent = '工作区';
      li.appendChild(tag);
    }
    const dots = document.createElement('button');
    dots.className = 'ws-dots';
    dots.title = '更多操作';
    dots.textContent = '⋯';
    li.appendChild(dots);
    ul.appendChild(li);
  });
}

// 点按最近条目：工作区会话回到对应工作区；默认任务直接恢复其上下文。
async function switchToRecent(id) {
  if (state.compacting) { toast('正在压缩上下文，请稍候'); return; }
  if (state.busy) { toast('请先停止当前任务'); return; }
  const entry = loadRecents().find((r) => r.id === id);
  if (!entry || id === state.conversationId) return;
  if (entry.wsName && loadWorkspaces().some((w) => w.name === entry.wsName)) {
    switchWorkspace(entry.wsName);
    return;
  }
  persistMessages();
  clearComposerContext();
  state.workspace = state.repoRoot;
  state.workspaceName = null;
  renderWorkspaceList('');
  state.conversationId = id;
  await restoreMessages(id);
  touchRecent(id);
  renderRecentList();
  toast('已切换到最近会话');
}

function renderWorkspaceList(selected) {
  const ul = $('workspace-list');
  ul.innerHTML = '';
  const addItem = (name, title) => {
    const li = document.createElement('li');
    li.dataset.name = name;
    if (name === selected) li.classList.add('active');
    li.title = title || name;
    const label = document.createElement('span');
    label.className = 'ws-item-name';
    // 空名是内置的“默认工作区”（仓库根目录），显示占位文字而不是空白。
    // Empty name is the built-in default workspace (repo root).
    label.textContent = name || '默认';
    li.appendChild(label);
    if (name) {
      // 右侧三点按钮：悬停显示，点开置顶/删除菜单
      const dots = document.createElement('button');
      dots.className = 'ws-dots';
      dots.title = '更多操作';
      dots.textContent = '⋯';
      li.appendChild(dots);
    }
    ul.appendChild(li);
  };
  loadWorkspaces().forEach((w) => addItem(w.name, w.path));
  $('workspace-label').textContent = selected ? '工作区：' + selected : '工作区：未选择';
}

async function switchWorkspace(name) {
  if (state.compacting) { renderWorkspaceList(state.workspaceName || ''); toast('正在压缩上下文，请稍候'); return; }
  if (state.busy) { renderWorkspaceList(state.workspaceName || ''); toast('请先停止当前任务'); return; }
  persistMessages();
  clearComposerContext();
  const ws = loadWorkspaces().find((w) => w.name === name) || null;
  state.workspace = (ws && ws.path) || state.repoRoot;
  state.workspaceName = name || null;
  renderWorkspaceList(name);
  state.conversationId = (ws && ws.conversationId) || null;
  await restoreMessages(state.conversationId);
  if (state.conversationId) {
    touchRecent(state.conversationId, name || null);
    renderRecentList();
  }
  if (name) toast('已切换到 ' + name);
}

function openWsModal() {
  $('ws-name').value = '';
  $('ws-instructions').value = '';
  $('ws-dir-text').textContent = '添加本地文件夹';
  $('ws-dir-text').title = '';
  $('ws-modal').classList.remove('hidden');
  $('ws-name').focus();
}

function closeWsModal() {
  $('ws-modal').classList.add('hidden');
}

/* ---------------- 列表条目菜单（置顶 / 删除，工作区条目） ---------------- */

// Open the action menu anchored to the item's ⋯ button.
// 在条目的三点按钮下方打开操作菜单。
// openItemMenu 用于工作区条目（dataset.name = 工作区名）；
// openRecentMenu 用于最近列表条目（dataset.recentId = 会话 id，隐藏「置顶」）。
function openMenuAt(li) {
  const menu = $('ws-menu');
  menu.classList.remove('hidden');
  const r = li.getBoundingClientRect();
  menu.style.visibility = 'hidden';
  menu.style.top = '0';
  menu.style.left = '0';
  requestAnimationFrame(() => {
    const mw = menu.offsetWidth, mh = menu.offsetHeight;
    menu.style.top = Math.min(r.bottom + 4, window.innerHeight - mh - 8) + 'px';
    menu.style.left = Math.min(r.right - mw, window.innerWidth - mw - 8) + 'px';
    menu.style.visibility = 'visible';
  });
}

function openItemMenu(li) {
  const menu = $('ws-menu');
  menu.dataset.name = li.dataset.name || '';
  delete menu.dataset.recentId;
  const pinBtn = menu.querySelector('button[data-act="pin"]');
  pinBtn.classList.remove('hidden');
  pinBtn.textContent = '置顶';
  openMenuAt(li);
}

function openRecentMenu(li) {
  const menu = $('ws-menu');
  menu.dataset.name = '';
  menu.dataset.recentId = li.dataset.id || '';
  const entry = loadRecents().find((r) => r.id === li.dataset.id);
  menu.querySelector('button[data-act="pin"]').textContent = entry && entry.pinned ? '取消置顶' : '置顶';
  openMenuAt(li);
}

function closeWsMenu() {
  $('ws-menu').classList.add('hidden');
}

function bindWsMenu() {
  $('ws-menu').addEventListener('click', (e) => {
    const btn = e.target.closest('button[data-act]');
    if (!btn) return;
    const recentId = $('ws-menu').dataset.recentId;
    if (recentId) {
      if (btn.dataset.act === 'pin') pinRecent(recentId);
      else if (btn.dataset.act === 'copyid') copyConversationId(recentId);
      else deleteRecent(recentId);
      return;
    }
    const name = $('ws-menu').dataset.name;
    if (btn.dataset.act === 'delete') deleteWorkspace(name);
    else if (btn.dataset.act === 'copyid') copyWorkspaceId(name);
    else pinWorkspace(name);
  });
  // 点击菜单外或按 Esc 关闭
  document.addEventListener('click', (e) => {
    if (!e.target.closest('#ws-menu') && !e.target.closest('.ws-dots')) closeWsMenu();
  });
  document.addEventListener('keydown', (e) => { if (e.key === 'Escape') closeWsMenu(); });
}

// 置顶：把该工作区移到列表最前面。
function pinWorkspace(name) {
  const list = loadWorkspaces();
  const i = list.findIndex((w) => w.name === name);
  if (i > 0) {
    const [ws] = list.splice(i, 1);
    list.unshift(ws);
    saveWorkspaces(list);
    renderWorkspaceList(state.workspaceName || '');
  }
  closeWsMenu();
}

// 复制会话 ID（即 ~/.ACTX/rollouts/<id>.json 与日志的 id）。
function copyConversationId(id) {
  closeWsMenu();
  if (!id) { toast('该会话还没有 ID'); return; }
  navigator.clipboard.writeText(id).then(
    () => toast('已复制 ID ' + id),
    () => toast('复制失败')
  );
}

// 复制工作区的会话 ID。
function copyWorkspaceId(name) {
  const ws = loadWorkspaces().find((w) => w.name === name);
  if (!ws || !ws.conversationId) { closeWsMenu(); toast('该项目还没有会话 ID'); return; }
  copyConversationId(ws.conversationId);
}

// 删除最近条目：默认任务连同消息存档与后端 rollout/日志一并清理；
// 工作区会话仅从最近列表移除（工作区本身与存档保留）。
function deleteRecent(id) {
  const entry = loadRecents().find((r) => r.id === id);
  if (!entry) { closeWsMenu(); return; }
  if (entry.wsName) {
    saveRecents(loadRecents().filter((r) => r.id !== id));
    renderRecentList();
    closeWsMenu();
    toast('已从最近列表移除');
    return;
  }
  if (!confirm('删除该任务？其消息存档与后端持久化记录也将删除。')) { closeWsMenu(); return; }
  saveRecents(loadRecents().filter((r) => r.id !== id));
  actx.messages.delete(id).catch(() => {});
  forgetTokens(id);
  if (state.conversationId === id) {
    state.conversationId = null;
    clearMessages();
    renderRecentList();
  }
  actx.rpc.request('thread/delete', { threadId: id }).catch(() => {});
  renderRecentList();
  closeWsMenu();
  toast('已删除');
}

// 删除工作区：连带清掉其消息存档；若删除的是当前工作区则切回默认。
function deleteWorkspace(name) {
  const ws = loadWorkspaces().find((w) => w.name === name);
  if (!ws) { closeWsMenu(); return; }
  if (!confirm('删除工作区「' + name + '」？其消息存档也将一并删除。')) { closeWsMenu(); return; }
  saveWorkspaces(loadWorkspaces().filter((w) => w.name !== name));
  if (ws.conversationId) {
    actx.messages.delete(ws.conversationId).catch(() => {});
    forgetTokens(ws.conversationId);
    // 最近列表同步移除该会话条目。
    saveRecents(loadRecents().filter((r) => r.id !== ws.conversationId && r.wsName !== name));
    renderRecentList();
    // 连带清理后端的持久化存档（rollout 与按线程日志），best effort。
    // Also clean up the backend's persisted rollout and per-thread log.
    actx.rpc.request('thread/delete', { threadId: ws.conversationId }).catch(() => {});
  }
  closeWsMenu();
  if (state.workspaceName === name) switchWorkspace('');
  else renderWorkspaceList(state.workspaceName || '');
  toast('已删除 ' + name);
}

function createWorkspaceFromModal() {
  const name = $('ws-name').value.trim();
  const dir = $('ws-dir-text').textContent;
  if (!name) { toast('请输入项目名称'); $('ws-name').focus(); return; }
  if (!dir || dir === '添加本地文件夹') { toast('请选择本地工作目录'); return; }
  const list = loadWorkspaces();
  if (list.some((w) => w.name === name)) { toast('已存在同名项目'); return; }
  list.push({
    name,
    path: dir,
    instructions: $('ws-instructions').value.trim(),
    conversationId: null,
  });
  saveWorkspaces(list);
  closeWsModal();
  switchWorkspace(name);
}

/* ---------------- 附件（+）与上下文引用（@） ----------------
   + 按钮 / 拖入文件 → 附件标签；@ 按钮或输入 "@" → 搜索并引用工作区文件。
   发送时把文件内容以 <context> 代码块附加在用户消息之后（文本内联，图片/二进制给路径），
   气泡里只展示标签与用户文本，避免把大段文件内容刷进聊天记录。 */

const ATTACH_ICON_SVG = '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M21.44 11.05l-9.19 9.19a6 6 0 0 1-8.49-8.49l9.19-9.19a4 4 0 0 1 5.66 5.66l-9.2 9.19a2 2 0 0 1-2.83-2.83l8.49-8.48"/></svg>';
const FILE_ICON_SVG = '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M14 2H6a2 2 0 0 0-2 2v16a2 2 0 0 0 2 2h12a2 2 0 0 0 2-2V8z"/><polyline points="14 2 14 8 20 8"/></svg>';
const LANG_BY_EXT = {
  '.js': 'javascript', '.mjs': 'javascript', '.cjs': 'javascript', '.jsx': 'jsx',
  '.ts': 'typescript', '.tsx': 'tsx', '.json': 'json', '.go': 'go', '.py': 'python',
  '.html': 'html', '.htm': 'html', '.css': 'css', '.scss': 'scss', '.md': 'markdown',
  '.sh': 'bash', '.bash': 'bash', '.ps1': 'powershell', '.bat': 'bat', '.yml': 'yaml',
  '.yaml': 'yaml', '.toml': 'toml', '.sql': 'sql', '.java': 'java', '.c': 'c',
  '.h': 'c', '.cpp': 'cpp', '.hpp': 'cpp', '.rs': 'rust', '.xml': 'xml', '.svg': 'xml',
  '.ini': 'ini',
};

let ctxSeq = 0;
function nextCtxId() { ctxSeq += 1; return 'ctx-' + Date.now().toString(36) + '-' + ctxSeq; }

function formatBytes(n) {
  if (!Number.isFinite(n) || n < 0) return '';
  if (n < 1024) return n + ' B';
  if (n < 1024 * 1024) return (n / 1024).toFixed(n < 10240 ? 1 : 0) + ' KB';
  return (n / 1024 / 1024).toFixed(1) + ' MB';
}

function langFromExt(ext) {
  return LANG_BY_EXT[String(ext || '').toLowerCase()] || '';
}

function joinWorkspacePath(root, rel) {
  const sep = state.platform === 'win32' ? '\\' : '/';
  const base = String(root || '').replace(/[\\/]+$/, '');
  const tail = String(rel || '').split('/').filter(Boolean).join(sep);
  return base && tail ? base + sep + tail : base || tail;
}

// 附件 / 引用通用标签：type 'att' 为附件（带缩略图或回形针），'ref' 为 @ 引用。
function ctxChipElement(opts) {
  const chip = document.createElement('span');
  chip.className = 'ctx-chip ' + opts.type;
  if (opts.title) chip.title = opts.title;
  if (opts.type === 'att' && opts.dataUrl) {
    const img = document.createElement('img');
    img.className = 'ctx-thumb';
    img.src = opts.dataUrl;
    img.alt = '';
    chip.appendChild(img);
  } else if (opts.type === 'ref') {
    const ico = document.createElement('span');
    ico.className = 'ctx-ico ctx-ico-ref';
    ico.textContent = '@';
    chip.appendChild(ico);
  } else {
    const ico = document.createElement('span');
    ico.className = 'ctx-ico';
    ico.innerHTML = ATTACH_ICON_SVG;
    chip.appendChild(ico);
  }
  const label = document.createElement('span');
  label.className = 'ctx-label';
  label.textContent = opts.label || '';
  chip.appendChild(label);
  if (opts.meta) {
    const meta = document.createElement('span');
    meta.className = 'ctx-meta';
    meta.textContent = opts.meta;
    chip.appendChild(meta);
  }
  if (opts.removable) {
    const btn = document.createElement('button');
    btn.type = 'button';
    btn.className = 'ctx-remove';
    btn.title = '移除';
    btn.innerHTML = '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round"><path d="M6 6l12 12M18 6L6 18"/></svg>';
    btn.addEventListener('click', (e) => {
      e.stopPropagation();
      if (opts.onRemove) opts.onRemove();
    });
    chip.appendChild(btn);
  }
  return chip;
}

function renderComposerChips() {
  const wrap = $('composer-chips');
  if (!wrap) return;
  wrap.innerHTML = '';
  const total = state.references.length + state.attachments.length;
  wrap.classList.toggle('hidden', total === 0);
  state.references.forEach((ref) => {
    wrap.appendChild(ctxChipElement({
      type: 'ref', label: ref.rel, title: ref.path || ref.rel, removable: true,
      onRemove: () => {
        state.references = state.references.filter((r) => r.id !== ref.id);
        renderComposerChips();
      },
    }));
  });
  state.attachments.forEach((att) => {
    wrap.appendChild(ctxChipElement({
      type: 'att', label: att.name, title: att.path, meta: formatBytes(att.size),
      dataUrl: att.dataUrl, removable: true,
      onRemove: () => {
        state.attachments = state.attachments.filter((a) => a.id !== att.id);
        renderComposerChips();
      },
    }));
  });
}

function clearComposerContext() {
  state.attachments = [];
  state.references = [];
  renderComposerChips();
  closeContextPanel();
}

// 组装发送给后端的文本：用户原文在前（后端用首行做会话预览），文件内容附在其后。
async function buildTurnText(text, attachments, references) {
  const entries = [];
  (references || []).forEach((r) => entries.push({ label: r.rel, path: r.path }));
  (attachments || []).forEach((a) => entries.push({ label: a.path, path: a.path }));
  if (!entries.length) return text;
  const seen = new Set();
  const blocks = [];
  for (const entry of entries) {
    if (!entry.path || seen.has(entry.path)) continue;
    seen.add(entry.path);
    let res;
    try {
      res = await actx.readContextFile(entry.path);
    } catch (err) {
      res = { ok: false, error: err.message };
    }
    if (!res || res.ok === false) {
      blocks.push('File: ' + entry.label + '（读取失败：' + ((res && res.error) || '未知错误') + '）');
      continue;
    }
    if (res.kind === 'text') {
      const content = res.content || '';
      const fence = content.includes('```') ? '````' : '```';
      const lang = langFromExt(res.ext);
      const note = res.truncated
        ? '（内容已截断，仅内联前 ' + content.length + ' 字符 / 共 ' + res.size + ' 字节）'
        : '';
      blocks.push('File: ' + entry.label + note + '\n' + fence + lang + '\n' + content +
        (content.endsWith('\n') ? '' : '\n') + fence);
    } else {
      const kindLabel = res.kind === 'image' ? '图片' : '二进制文件';
      blocks.push('File: ' + entry.label + '（' + kindLabel + '，' + res.size + ' 字节，未内联内容，可按路径读取）');
    }
  }
  if (!blocks.length) return text;
  const contextBlock = '<context>\n' + blocks.join('\n\n') + '\n</context>';
  return text ? text + '\n\n' + contextBlock : contextBlock;
}

async function addAttachments(paths) {
  const existing = new Set(state.attachments.map((a) => a.path));
  const fresh = [];
  (paths || []).forEach((p) => {
    if (typeof p === 'string' && p && !existing.has(p)) {
      existing.add(p);
      fresh.push(p);
    }
  });
  if (!fresh.length) {
    if ((paths || []).length) toast('附件已在列表中');
    return;
  }
  const added = [];
  for (const p of fresh) {
    try {
      const info = await actx.inspectFile(p);
      if (!info || info.ok === false) {
        toast('无法添加附件：' + ((info && info.error) || p));
        continue;
      }
      added.push({
        id: nextCtxId(), path: info.path, name: info.name, ext: info.ext,
        size: info.size, kind: info.kind, dataUrl: info.dataUrl || null,
      });
    } catch (err) {
      toast('无法添加附件：' + err.message);
    }
  }
  if (added.length) {
    state.attachments.push(...added);
    renderComposerChips();
  }
}

async function pickAttachments() {
  if (!actx.pickFiles) { toast('当前环境不支持选择附件'); return; }
  let paths = [];
  try {
    paths = await actx.pickFiles();
  } catch (err) {
    toast('选择附件失败：' + err.message);
    return;
  }
  await addAttachments(paths);
}

/* ---------- 上下文引用面板（@ 工作区文件搜索） ---------- */

const ctxPanel = {
  open: false,
  inlineStart: null, // 由输入 "@" 触发时记录 "@" 在输入框中的位置
  query: '',
  selected: 0,
  files: [],
  filesRoot: null,
  loading: false,
  results: [],
};

function ctxFilterFiles() {
  const q = (ctxPanel.query || '').trim().toLowerCase();
  let files = ctxPanel.files;
  if (!q) return files.slice(0, 80);
  const terms = q.split(/\s+/).filter(Boolean);
  files = files.filter((rel) => {
    const low = rel.toLowerCase();
    return terms.every((t) => low.includes(t));
  });
  const score = (rel) => {
    const low = rel.toLowerCase();
    const base = low.split('/').pop();
    let s = 0;
    if (base === q) s += 100;
    else if (base.startsWith(q)) s += 60;
    else if (base.includes(q)) s += 40;
    else if (low.startsWith(q)) s += 30;
    else s += 10;
    return s - (low.split('/').length - 1) * 2;
  };
  return files
    .map((rel, idx) => ({ rel, idx, s: score(rel) }))
    .sort((a, b) => b.s - a.s || a.idx - b.idx)
    .slice(0, 80)
    .map((x) => x.rel);
}

function renderContextList() {
  const list = $('context-list');
  if (!list) return;
  const mode = $('context-search-mode');
  if (mode) mode.textContent = ctxPanel.files.length ? ctxPanel.files.length + ' 个文件' : '';
  const files = ctxFilterFiles();
  ctxPanel.results = files;
  if (ctxPanel.selected >= files.length) ctxPanel.selected = Math.max(0, files.length - 1);
  list.innerHTML = '';
  if (ctxPanel.loading && !ctxPanel.files.length) {
    const empty = document.createElement('div');
    empty.className = 'ctx-empty';
    empty.textContent = '正在读取工作区文件…';
    list.appendChild(empty);
    return;
  }
  if (!files.length) {
    const empty = document.createElement('div');
    empty.className = 'ctx-empty';
    empty.textContent = ctxPanel.query ? '没有匹配「' + ctxPanel.query + '」的文件' : '工作区暂无可引用文件';
    list.appendChild(empty);
    return;
  }
  files.forEach((rel, idx) => {
    const item = document.createElement('button');
    item.type = 'button';
    item.className = 'ctx-item' + (idx === ctxPanel.selected ? ' selected' : '');
    const slash = rel.lastIndexOf('/');
    const name = slash >= 0 ? rel.slice(slash + 1) : rel;
    const dir = slash >= 0 ? rel.slice(0, slash + 1) : '';
    const ico = document.createElement('span');
    ico.className = 'ctx-item-ico';
    ico.innerHTML = FILE_ICON_SVG;
    const nameEl = document.createElement('span');
    nameEl.className = 'ctx-item-name';
    nameEl.textContent = name;
    const dirEl = document.createElement('span');
    dirEl.className = 'ctx-item-dir';
    dirEl.textContent = dir;
    item.append(ico, nameEl, dirEl);
    item.addEventListener('click', () => selectContextFile(rel));
    item.addEventListener('mouseenter', () => {
      if (ctxPanel.selected === idx) return;
      ctxPanel.selected = idx;
      list.querySelectorAll('.ctx-item').forEach((el, i) => el.classList.toggle('selected', i === idx));
    });
    list.appendChild(item);
  });
  const sel = list.querySelector('.ctx-item.selected');
  if (sel) sel.scrollIntoView({ block: 'nearest' });
}

async function openContextPanel(opts) {
  if (!state.workspace) { toast('工作区尚未就绪'); return; }
  const inlineStart = opts && typeof opts.inlineStart === 'number' ? opts.inlineStart : null;
  ctxPanel.open = true;
  ctxPanel.inlineStart = inlineStart;
  ctxPanel.query = '';
  ctxPanel.selected = 0;
  const panel = $('context-panel');
  const search = $('context-search');
  panel.classList.remove('hidden');
  $('btn-at').classList.add('active');
  search.value = '';
  const root = state.workspace;
  if (ctxPanel.filesRoot !== root) { ctxPanel.files = []; ctxPanel.filesRoot = root; }
  ctxPanel.loading = true;
  renderContextList();
  if (inlineStart == null) search.focus();
  try {
    const files = await actx.listWorkspaceFiles(root);
    if (ctxPanel.filesRoot !== root) return;
    ctxPanel.files = Array.isArray(files) ? files : [];
  } catch {
    if (ctxPanel.filesRoot === root) ctxPanel.files = [];
  } finally {
    if (ctxPanel.filesRoot === root) ctxPanel.loading = false;
  }
  if (ctxPanel.open && ctxPanel.filesRoot === root) renderContextList();
}

function closeContextPanel() {
  if (!ctxPanel.open) return;
  ctxPanel.open = false;
  ctxPanel.inlineStart = null;
  const panel = $('context-panel');
  if (panel) panel.classList.add('hidden');
  const btn = $('btn-at');
  if (btn) btn.classList.remove('active');
}

function moveContextSel(delta) {
  const n = ctxPanel.results.length;
  if (!n) return;
  ctxPanel.selected = (ctxPanel.selected + delta + n) % n;
  const list = $('context-list');
  list.querySelectorAll('.ctx-item').forEach((el, i) => el.classList.toggle('selected', i === ctxPanel.selected));
  const sel = list.querySelector('.ctx-item.selected');
  if (sel) sel.scrollIntoView({ block: 'nearest' });
}

function pickContextSelection() {
  const rel = ctxPanel.results[ctxPanel.selected];
  if (!rel) return false;
  selectContextFile(rel);
  return true;
}

function selectContextFile(rel) {
  if (!rel) return;
  const existing = state.references.find((r) => r.rel === rel);
  if (!existing) {
    state.references.push({
      id: nextCtxId(),
      rel,
      path: joinWorkspacePath(state.workspace, rel),
      name: rel.split('/').pop() || rel,
    });
    renderComposerChips();
  } else {
    toast('已在引用列表中：' + rel);
  }
  // 内联 "@" 触发：把输入框中已键入的 "@query" 删掉，改由标签承载。
  if (ctxPanel.inlineStart != null) {
    const input = $('prompt-input');
    const v = input.value;
    let end = ctxPanel.inlineStart + 1;
    while (end < v.length && !/\s/.test(v[end])) end += 1;
    input.value = v.slice(0, ctxPanel.inlineStart) + v.slice(end);
    const pos = ctxPanel.inlineStart;
    input.setSelectionRange(pos, pos);
    autoResize();
  }
  closeContextPanel();
  $('prompt-input').focus();
}

function bindContextControls() {
  $('btn-attach').addEventListener('click', pickAttachments);
  $('btn-at').addEventListener('click', (e) => {
    e.stopPropagation();
    if (ctxPanel.open) closeContextPanel();
    else openContextPanel();
  });
  const search = $('context-search');
  search.addEventListener('input', () => {
    ctxPanel.query = search.value;
    ctxPanel.selected = 0;
    renderContextList();
  });
  search.addEventListener('keydown', (e) => {
    if (e.isComposing) return;
    if (e.key === 'ArrowDown') { e.preventDefault(); moveContextSel(1); }
    else if (e.key === 'ArrowUp') { e.preventDefault(); moveContextSel(-1); }
    else if (e.key === 'Enter') { e.preventDefault(); pickContextSelection(); }
    else if (e.key === 'Escape') { e.preventDefault(); closeContextPanel(); $('prompt-input').focus(); }
  });
  document.addEventListener('mousedown', (e) => {
    if (!ctxPanel.open) return;
    const target = e.target;
    if (target && target.closest && (target.closest('#context-panel') || target.closest('#btn-at'))) return;
    closeContextPanel();
  });

  // 拖拽文件到输入框直接添加为附件。
  const composer = $('composer');
  let dragDepth = 0;
  const hasFiles = (e) => !!(e.dataTransfer && Array.from(e.dataTransfer.types || []).includes('Files'));
  composer.addEventListener('dragenter', (e) => {
    if (!hasFiles(e)) return;
    e.preventDefault();
    dragDepth += 1;
    composer.classList.add('dragging');
  });
  composer.addEventListener('dragover', (e) => {
    if (!hasFiles(e)) return;
    e.preventDefault();
    e.dataTransfer.dropEffect = 'copy';
  });
  composer.addEventListener('dragleave', () => {
    if (dragDepth <= 0) return;
    dragDepth -= 1;
    if (dragDepth === 0) composer.classList.remove('dragging');
  });
  composer.addEventListener('drop', (e) => {
    if (!hasFiles(e)) return;
    e.preventDefault();
    dragDepth = 0;
    composer.classList.remove('dragging');
    const files = Array.from(e.dataTransfer.files || []);
    const paths = files
      .map((f) => (actx.filePathOf ? actx.filePathOf(f) : (f.path || '')))
      .filter(Boolean);
    if (!paths.length) { toast('无法获取拖入文件的路径'); return; }
    addAttachments(paths);
  });
  window.addEventListener('dragover', (e) => { if (hasFiles(e)) e.preventDefault(); });
  window.addEventListener('drop', (e) => { if (hasFiles(e)) e.preventDefault(); });
}

function autoResize() {
  const input = $('prompt-input');
  input.style.height = 'auto';
  input.style.height = Math.min(input.scrollHeight, 200) + 'px';
}

function bindComposer() {
  const input = $('prompt-input');
  input.addEventListener('keydown', (e) => {
    if (ctxPanel.open && !e.isComposing) {
      if (e.key === 'ArrowDown') { e.preventDefault(); moveContextSel(1); return; }
      if (e.key === 'ArrowUp') { e.preventDefault(); moveContextSel(-1); return; }
      if (e.key === 'Tab' && ctxPanel.results.length) { e.preventDefault(); pickContextSelection(); return; }
      if (e.key === 'Escape') { e.preventDefault(); closeContextPanel(); return; }
      if (e.key === 'Enter' && !e.shiftKey) {
        e.preventDefault();
        if (ctxPanel.results.length) { pickContextSelection(); return; }
        closeContextPanel();
        handleSend();
        return;
      }
    }
    if (e.key === 'Enter' && !e.shiftKey && !e.isComposing) {
      e.preventDefault();
      handleSend();
    }
  });
  input.addEventListener('input', () => {
    autoResize();
    if (ctxPanel.open && ctxPanel.inlineStart != null) {
      const caret = input.selectionStart;
      if (caret <= ctxPanel.inlineStart) { closeContextPanel(); return; }
      const before = input.value.slice(ctxPanel.inlineStart + 1, caret);
      if (/\s/.test(before)) { closeContextPanel(); return; }
      ctxPanel.query = before;
      ctxPanel.selected = 0;
      $('context-search').value = before;
      renderContextList();
      return;
    }
    if (!ctxPanel.open) {
      const caret = input.selectionStart;
      if (caret > 0 && input.value[caret - 1] === '@') {
        const prev = caret > 1 ? input.value[caret - 2] : '';
        if (!prev || /\s/.test(prev)) openContextPanel({ inlineStart: caret - 1 });
      }
    }
  });
  $('btn-send').addEventListener('click', () => (state.busy ? handleStop() : handleSend()));
  $('token-ring').addEventListener('click', handleCompactClick);
  bindContextControls();
  $('btn-mic').addEventListener('click', () => toast('语音输入即将上线'));
  // 审批策略与沙箱已移入「模型管理」弹窗（按供应商配置，存 providers.json）。
}

function toggleHelp(show) {
  $('help-panel').classList.toggle('hidden', !show);
}

/* ---------------- settings panel（一级菜单 + 二级子面板） ----------------
   左侧一级菜单：账号信息（个人资料）、个性化（外观）；悬停或点击切换
   右侧二级子面板。外观含 语言 / 明暗模式 / 主题（强调色）/ 字体。 */
const PROFILE_KEY = 'actx.profile.name';
const LANG_KEY = 'actx.lang';
const FONT_KEY = 'actx.font';
const ACCENT_KEY = 'actx.accent';
// 主题（强调色）色板：dark / light 各一组 [accent, accent-2]。
const ACCENTS = {
  amber:  { label: '琥珀橙', dark: ['#ffa15e', '#ffc76a'], light: ['#c2410c', '#9a3412'] },
  jade:   { label: '苍翠',   dark: ['#5fbf87', '#8fd9b0'], light: ['#2f7d52', '#1f5c3a'] },
  violet: { label: '绛紫',   dark: ['#a78bfa', '#c4b0fd'], light: ['#6d28d9', '#4c1d95'] },
  azure:  { label: '天青',   dark: ['#60a5fa', '#93c5fd'], light: ['#1d4ed8', '#1e3a8a'] },
};

function currentAccent() { return localStorage.getItem(ACCENT_KEY) || 'amber'; }

// 把主题（强调色）写成根元素内联变量，优先级高于明暗模式的 CSS 调色板。
function applyAccent(name) {
  const a = ACCENTS[name];
  const root = document.documentElement;
  if (!a) { root.style.removeProperty('--accent'); root.style.removeProperty('--accent-2'); return; }
  const light = root.dataset.theme === 'light' ||
    (root.dataset.theme !== 'dark' && matchMedia('(prefers-color-scheme: light)').matches);
  const [accent, accent2] = light ? a.light : a.dark;
  root.style.setProperty('--accent', accent);
  root.style.setProperty('--accent-2', accent2);
}

// 字体偏好：default 恢复默认，serif/mono 走 <html data-font> 的 CSS 覆盖。
function applyFont(mode) {
  if (mode === 'serif' || mode === 'mono') document.documentElement.dataset.font = mode;
  else delete document.documentElement.dataset.font;
  localStorage.setItem(FONT_KEY, mode === 'serif' || mode === 'mono' ? mode : 'default');
}

// 字体大小：界面字号多为固定 px，用根元素整体缩放实现最一致。
// 以百分比数字（80–150）表示，100 为标准。
const FONT_SIZE_KEY = 'actx.fontsize';

function clampFontSize(v) {
  const n = Math.round(Number(v));
  if (!Number.isFinite(n)) return 100;
  return Math.min(150, Math.max(80, n));
}

function applyFontSize(pct) {
  const v = clampFontSize(pct);
  document.documentElement.style.zoom = v === 100 ? '' : String(v / 100);
  // 同步给 CSS 变量，供弹窗等固定尺寸元素换算（见 styles.css .modal）。
  document.documentElement.style.setProperty('--zoom', String(v / 100));
  localStorage.setItem(FONT_SIZE_KEY, String(v));
  return v;
}

// 个人资料名字：更新侧栏账号区（空值回退默认）。
function applyProfileName(name) {
  const n = (name || '').trim();
  $('user-name').textContent = n || 'hyzcreate';
  $('user-avatar').textContent = (n || 'H').charAt(0).toUpperCase();
}

// 应用启动时恢复所有外观/资料偏好。
function initAppearancePrefs() {
  applyAccent(currentAccent());
  applyFont(localStorage.getItem(FONT_KEY) || 'default');
  applyFontSize(localStorage.getItem(FONT_SIZE_KEY) || '100');
  applyProfileName(localStorage.getItem(PROFILE_KEY) || '');
  // 跟随系统时 OS 深浅切换不会触发 JS，这里监听并联动主题色。
  matchMedia('(prefers-color-scheme: light)').addEventListener('change', () => applyAccent(currentAccent()));
}

function switchSettingsSec(name) {
  document.querySelectorAll('.settings-nav-item').forEach((b) => b.classList.toggle('active', b.dataset.setSec === name));
  document.querySelectorAll('.settings-sec').forEach((s) => s.classList.toggle('hidden', s.dataset.sec !== name));
}

function syncSettingsUI() {
  const mode = currentTheme();
  document.querySelectorAll('#mode-seg button').forEach((b) => b.classList.toggle('current', b.dataset.mode === mode));
  const acc = currentAccent();
  document.querySelectorAll('#accent-dots button').forEach((b) => b.classList.toggle('current', b.dataset.accent === acc));
  $('set-lang').value = localStorage.getItem(LANG_KEY) || 'zh-CN';
  $('set-font').value = localStorage.getItem(FONT_KEY) || 'default';
  $('set-fontsize').value = localStorage.getItem(FONT_SIZE_KEY) || '100';
}

function openSettings() {
  $('plugin-placeholder').classList.add('hidden');
  $('settings-panel').classList.remove('hidden');
  $('profile-name').value = localStorage.getItem(PROFILE_KEY) || '';
  switchSettingsSec('profile');
  syncSettingsUI();
}

function closeSettings() {
  $('settings-panel').classList.add('hidden');
}

function bindSettings() {
  $('btn-settings').addEventListener('click', () => {
    if ($('settings-panel').classList.contains('hidden')) openSettings();
    else closeSettings();
  });
  $('settings-close').addEventListener('click', closeSettings);
  // 点击面板外的遮罩区域也可关闭。
  $('settings-panel').addEventListener('click', (e) => {
    if (e.target === $('settings-panel')) closeSettings();
  });
  // 一级菜单：点击或悬停都切换右侧二级子面板。
  document.querySelectorAll('.settings-nav-item').forEach((btn) => {
    btn.addEventListener('click', () => switchSettingsSec(btn.dataset.setSec));
    btn.addEventListener('mouseenter', () => switchSettingsSec(btn.dataset.setSec));
  });
  // 个人资料：修改名字。
  $('profile-save').addEventListener('click', () => {
    const name = $('profile-name').value.trim();
    if (name) localStorage.setItem(PROFILE_KEY, name);
    else localStorage.removeItem(PROFILE_KEY);
    applyProfileName(name);
    toast(name ? '已更新名字' : '已恢复默认名字');
  });
  // 明暗模式：复用现有主题机制（system/dark/light）。
  document.querySelectorAll('#mode-seg button').forEach((b) => {
    b.addEventListener('click', () => {
      applyTheme(b.dataset.mode);
      syncSettingsUI();
      toast('明暗模式：' + THEME_LABEL[b.dataset.mode]);
    });
  });
  // 主题（强调色）。
  document.querySelectorAll('#accent-dots button').forEach((b) => {
    b.addEventListener('click', () => {
      localStorage.setItem(ACCENT_KEY, b.dataset.accent);
      applyAccent(b.dataset.accent);
      syncSettingsUI();
      toast('主题：' + ACCENTS[b.dataset.accent].label);
    });
  });
  // 语言：先记录偏好，界面翻译后续接入。
  $('set-lang').addEventListener('change', () => {
    localStorage.setItem(LANG_KEY, $('set-lang').value);
    toast('语言偏好已保存');
  });
  // 字体。
  $('set-font').addEventListener('change', () => {
    applyFont($('set-font').value);
    toast('字体已更新');
  });
  // 字体大小：数字百分比（80–150）。
  $('set-fontsize').addEventListener('change', () => {
    const v = applyFontSize($('set-fontsize').value);
    $('set-fontsize').value = v;
    toast('字体大小：' + v + '%');
  });
}

function bindHelp() {
  $('btn-help').addEventListener('click', (e) => {
    e.stopPropagation();
    toggleHelp($('help-panel').classList.contains('hidden'));
  });
  document.addEventListener('click', (e) => {
    if (!e.target.closest('#help-panel') && !e.target.closest('#btn-help')) toggleHelp(false);
  });
}

function showConnBanner(info) {
  $('server-state').textContent = '连接已断开';
  $('server-dot').classList.remove('ok');
  $('server-dot').classList.add('err');
  const banner = $('conn-banner');
  const code = info && info.code != null ? '（code ' + info.code + '）' : '';
  banner.textContent = '与 app-server 的连接已断开' + code + '。请先执行 go build -o actx.exe . 构建后重启本应用。';
  banner.classList.add('show');
}

/* ---------------- bootstrap ---------------- */

async function init() {
  applyTheme(currentTheme()); // restore remembered theme / 恢复记忆的主题
  if (actx.messages) await migrateLegacyMessages(); // 旧 localStorage 存档 → JSONL
  bindTitlebar();
  bindSidebar();
  bindComposer();
  bindHelp();
  bindSettings();
  initAppearancePrefs();
  bindModelUI();
  bindMessagesDelegation(); // 工具卡片折叠/展开用事件委托，innerHTML 恢复后仍有效
  // token 圆环浮窗：悬停即时显示，不依赖原生 title。
  const ring = $('token-ring');
  ring.addEventListener('mouseenter', () => showUiTooltip(ring, tokenRingTooltipText()));
  ring.addEventListener('mouseleave', hideUiTooltip);
  bindGlobalTooltips(); // 其余 title 气泡统一成同款圆角浮窗
  actx.rpc.onNotification(handleNotification);
  actx.rpc.onExit(showConnBanner);

  try {
    const info = await actx.getInfo();
    state.repoRoot = info.repoRoot;
    state.workspace = info.repoRoot;
    state.platform = info.platform || '';
    const initRes = await actx.rpc.request('initialize', {
      clientInfo: { name: 'actx_electron', title: 'ACTX Electron', version: '0.1.0' },
    });
    actx.rpc.notify('initialized', {});
    state.ready = true;
    if (initRes && initRes.contextWindow > 0) {
      state.contextWindow = initRes.contextWindow;
    }
    // 检测 app-server 重启：launchId 与上次不同 → 所有内存线程已失效。
    // 标记 staleThreads，之后首次发送走静默重建（迁移消息存档，不再
    // 弹「原会话已失效」提示）。
    const launchId = (initRes && initRes.launchId) || '';
    const prevLaunch = localStorage.getItem('actx.launchId');
    if (launchId && prevLaunch && prevLaunch !== launchId) state.staleThreads = true;
    if (launchId) localStorage.setItem('actx.launchId', launchId);
    $('server-state').textContent = '已连接 app-server';
    $('server-dot').classList.add('ok');
    renderWorkspaceList(state.workspaceName || '');
    renderRecentList();
    // 重启后恢复最后一次活跃会话（消息 + 圆环用量 + 所属工作区），
    // 与关闭前端前保持一致；取 recents 中 ts 最大的一条（置顶不影响）。
    const lastUsed = loadRecents().slice().sort((a, b) => b.ts - a.ts)[0];
    if (lastUsed) {
      const ws = lastUsed.wsName
        ? loadWorkspaces().find((w) => w.name === lastUsed.wsName)
        : null;
      if (ws) {
        state.workspaceName = ws.name;
        state.workspace = ws.path || state.repoRoot;
        renderWorkspaceList(ws.name);
      }
      state.conversationId = lastUsed.id;
      await restoreMessages(lastUsed.id);
    }
    loadModels();
  } catch (err) {
    showErrorBar('初始化失败：' + err.message);
  }
}

window.addEventListener('DOMContentLoaded', init);
