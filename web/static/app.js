// tp-agt web 前端：把浏览器里的 xterm.js 终端桥接到后端 PTY。
(function () {
  'use strict';

  var statusEl = document.getElementById('status');

  function setStatus(text, cls) {
    statusEl.textContent = text;
    statusEl.className = cls || '';
  }

  var term = new Terminal({
    cursorBlink: true,
    fontSize: 14,
    fontFamily: 'ui-monospace, SFMono-Regular, Menlo, Consolas, "Liberation Mono", monospace',
    theme: {
      background: '#0d1117',
      foreground: '#e6edf3',
      cursor: '#e6edf3',
      selectionBackground: '#264f78',
    },
    scrollback: 10000,
    allowProposedApi: true,
  });

  var fitAddon = new FitAddon.FitAddon();
  var webLinksAddon = new WebLinksAddon.WebLinksAddon();
  term.loadAddon(fitAddon);
  term.loadAddon(webLinksAddon);
  term.open(document.getElementById('terminal'));
  fitAddon.fit();
  term.focus();

  var ws = null;
  var reconnectTimer = null;
  var reconnectDelay = 1000;
  var manualClose = false;

  function connect() {
    clearTimeout(reconnectTimer);

    var proto = location.protocol === 'https:' ? 'wss://' : 'ws://';
    var url = proto + location.host + '/ws';
    ws = new WebSocket(url);
    ws.binaryType = 'arraybuffer';

    ws.onopen = function () {
      setStatus('已连接', 'connected');
      reconnectDelay = 1000;
      // 连接建立后同步一次终端尺寸，避免引擎以默认 80x24 启动。
      sendResize();
    };

    ws.onmessage = function (ev) {
      if (typeof ev.data === 'string') {
        // 控制消息：引擎退出后服务端发来 {"type":"exit","code":N}
        try {
          var msg = JSON.parse(ev.data);
          if (msg && msg.type === 'exit') {
            setStatus('会话已结束' + (typeof msg.code === 'number' ? '（退出码 ' + msg.code + '）' : ''), 'disconnected');
            return;
          }
        } catch (e) { /* 非 JSON 就当终端文本处理 */ }
        term.write(ev.data);
      } else if (ev.data instanceof ArrayBuffer) {
        term.write(new Uint8Array(ev.data));
      }
    };

    ws.onclose = function () {
      setStatus('连接断开，重连中…', 'disconnected');
      if (!manualClose) {
        reconnectTimer = setTimeout(connect, reconnectDelay);
        reconnectDelay = Math.min(reconnectDelay * 2, 10000);
      }
    };

    ws.onerror = function () {
      // onclose 会随后触发并安排重连。
    };
  }

  function sendResize() {
    if (ws && ws.readyState === WebSocket.OPEN) {
      ws.send(JSON.stringify({ type: 'resize', cols: term.cols, rows: term.rows }));
    }
  }

  // 终端尺寸变化 → 通知后端调整 PTY 尺寸。
  var resizeTimer = null;
  function handleResize() {
    fitAddon.fit();
    clearTimeout(resizeTimer);
    resizeTimer = setTimeout(sendResize, 100);
  }
  window.addEventListener('resize', handleResize);
  term.onResize(function () { handleResize(); });

  // 键盘输入 → 后端引擎 stdin。
  term.onData(function (data) {
    if (ws && ws.readyState === WebSocket.OPEN) {
      ws.send(JSON.stringify({ type: 'input', data: data }));
    }
  });

  connect();
})();
