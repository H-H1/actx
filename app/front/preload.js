// ACTX Electron preload: the only bridge between renderer and main.
// contextIsolation: true, nodeIntegration: false — renderer never touches node.
'use strict';

const { contextBridge, ipcRenderer, webUtils } = require('electron');

contextBridge.exposeInMainWorld('actx', {
  // App metadata (repo root used as conversation cwd, binary path, platform).
  getInfo: () => ipcRenderer.invoke('app:info'),

  // Native directory picker; resolves to a path string or null on cancel.
  // 系统目录选择框；取消时返回 null。
  pickDirectory: () => ipcRenderer.invoke('dialog:pick-directory'),

  // Composer attachments & "@" context references.
  // 输入框附件（+）与上下文引用（@）：选择文件、读取元数据/内容、列出工作区文件。
  pickFiles: () => ipcRenderer.invoke('dialog:pick-files'),
  filePathOf: (file) => {
    try { return webUtils.getPathForFile(file) || ''; } catch { return ''; }
  },
  inspectFile: (filePath) => ipcRenderer.invoke('file:inspect', filePath),
  readContextFile: (filePath) => ipcRenderer.invoke('file:read-context', filePath),
  listWorkspaceFiles: (root) => ipcRenderer.invoke('workspace:list-files', root),

  // Per-conversation message archive persisted as JSONL under ~/.ACTX/front/messages.
  // 按会话存的消息存档（JSONL，位于 ~/.ACTX/front/messages）。
  messages: {
    read: (id) => ipcRenderer.invoke('msg:read', id),
    append: (id, html, tokens) => ipcRenderer.invoke('msg:append', id, html, tokens),
    // Context compaction fork: writes pointer lines in both archives and
    // seeds the new archive with the full rendered snapshot.
    // 上下文压缩派生：在两个存档中写入指针行，并用完整渲染快照初始化新存档。
    fork: (oldId, newId, oldHtml, newHtml, oldTokens, newTokens) =>
      ipcRenderer.invoke('msg:fork', oldId, newId, oldHtml, newHtml, oldTokens, newTokens),
    delete: (id) => ipcRenderer.invoke('msg:delete', id),
  },

  rpc: {
    // request(method, params) -> Promise resolved with JSON-RPC result.
    request: (method, params) => ipcRenderer.invoke('rpc:request', method, params || {}),
    // One-way notification to the server (e.g. "initialized").
    notify: (method, params) => ipcRenderer.send('rpc:notify', method, params || {}),
    // Reply to a server-initiated request (approval verdict): {"id":N,"result":{"decision":...}}.
    respond: (id, result) => ipcRenderer.send('rpc:respond', id, result),
    // Subscribe to every server-initiated message (notifications + approval
    // requests, which carry an id). Returns an unsubscribe function.
    onNotification: (cb) => {
      const handler = (_event, msg) => cb(msg);
      ipcRenderer.on('rpc:notification', handler);
      return () => ipcRenderer.removeListener('rpc:notification', handler);
    },
    // Child process exited / failed to spawn.
    onExit: (cb) => {
      const handler = (_event, info) => cb(info);
      ipcRenderer.on('rpc:exit', handler);
      return () => ipcRenderer.removeListener('rpc:exit', handler);
    },
  },

  window: {
    minimize: () => ipcRenderer.send('window:minimize'),
    maximize: () => ipcRenderer.send('window:maximize'), // toggles max/restore
    close: () => ipcRenderer.send('window:close'),
    // Open an http(s) link with the system browser (main validates the URL).
    // 用系统浏览器打开 http(s) 链接（主进程校验 URL）。
    openExternal: (url) => ipcRenderer.send('window:open-external', url),
    onMaximized: (cb) => {
      const handler = (_event, value) => cb(value);
      ipcRenderer.on('window:maximized', handler);
      return () => ipcRenderer.removeListener('window:maximized', handler);
    },
  },
});
