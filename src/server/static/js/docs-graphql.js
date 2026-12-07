'use strict';

(function initializeGraphiQL() {
  const container = document.getElementById('graphiql');
  if (!container || !window.GraphiQL || !window.ReactDOM) return;

  const endpoint = container.dataset.endpoint || '/api/graphql';
  const url = location.protocol + '//' + location.host + endpoint;
  const wsProto = location.protocol === 'https:' ? 'wss:' : 'ws:';
  const subscriptionUrl = wsProto + '//' + location.host + endpoint;
  const fetcher = window.GraphiQL.createFetcher({ url: url, subscriptionUrl: subscriptionUrl });
  window.ReactDOM.render(
    window.React.createElement(window.GraphiQL, {
      fetcher: fetcher,
      isHeadersEditorEnabled: true,
      shouldPersistHeaders: true
    }),
    container
  );

  const labels = [
    container.dataset.queryLabel,
    container.dataset.variablesLabel,
    container.dataset.headersLabel
  ];
  const labelEditors = () => {
    container.querySelectorAll('.CodeMirror textarea').forEach((editor, index) => {
      if (!editor.hasAttribute('aria-label')) {
        editor.setAttribute('aria-label', labels[index] || labels[0]);
      }
    });
  };
  const observer = new MutationObserver(labelEditors);
  observer.observe(container, { childList: true, subtree: true });
  labelEditors();
})();
