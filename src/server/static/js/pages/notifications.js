'use strict';

(function () {
  const doc = document;
  const win = window;
  function connectLiveAlerts() {
    if (!doc.querySelector('[data-live-weather-alerts]')) return;
    const pageMeta = doc.querySelector('meta[name="wthr-notifications-page"]');
    const socketMeta = doc.querySelector('meta[name="wthr-notifications-websocket"]');
    if (!win.WebSocket || !pageMeta || !socketMeta || !pageMeta.content || !socketMeta.content) return;
    if (location.pathname !== pageMeta.content && location.pathname.indexOf(pageMeta.content + '/') !== 0) return;
    const socketURL = new URL(socketMeta.content, location.href);
    if (socketURL.origin !== location.origin) return;
    socketURL.protocol = location.protocol === 'https:' ? 'wss:' : 'ws:';
    const socket = new WebSocket(socketURL.href);
    socket.addEventListener('message', function () {
      location.reload();
    });
  }

  connectLiveAlerts();
})();
