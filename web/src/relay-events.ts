// A persistent EventSource per tab can exhaust the browser's HTTP/1.1
// connections. Share only invalidations and connection state. Every tab
// still fetches its own data with its own session token.
type Notice = 'open' | 'error' | 'change';
type Receive = (notice: Notice) => void;

function stream(receive: Receive, shared = false) {
  const source = new EventSource(shared ? '/api/events?shared=1' : '/api/events');
  // In browsers without tab sharing the server may ask us to rely on the
  // regular foreground refresh instead of holding another connection.
  source.addEventListener?.('poll', () => source.close());
  source.onopen = () => receive('open');
  source.onerror = () => receive('error');
  source.onmessage = () => receive('change');
  return () => source.close();
}

function subscribe(receive: Receive) {
  if (location.origin === 'null' || typeof BroadcastChannel === 'undefined' || !navigator.locks)
    return stream(receive);
  const name = 'relay-workspace-events';
  const channel = new BroadcastChannel(name);
  const controller = new AbortController();
  const { signal } = controller;
  let close: (() => void) | undefined;
  let release: (() => void) | undefined;
  let status: Notice | undefined;
  channel.onmessage = ({ data }) => {
    if (signal.aborted) return;
    if (close) {
      if (data === 'subscribe' && status) channel.postMessage('current-' + status);
      return;
    }
    if (data === 'change') receive('change');
    if (data === 'open' || data === 'error') {
      status = data;
      receive(data);
    }
    // Existing listeners don't need another refresh when a new tab joins.
    if (!status && (data === 'current-open' || data === 'current-error')) {
      status = data === 'current-open' ? 'open' : 'error';
      receive(status);
    }
  };
  channel.postMessage('subscribe');
  void navigator.locks
    .request(name, { signal }, async () => {
      if (signal.aborted) return;
      status = undefined;
      close = stream((notice) => {
        if (signal.aborted) return;
        if (notice !== 'change') status = notice;
        channel.postMessage(notice);
        receive(notice);
      }, true);
      await new Promise<void>((resolve) => {
        release = resolve;
      });
    })
    .catch(() => {
      if (!signal.aborted) {
        channel.close();
        close = stream(receive);
      }
    });
  return () => {
    controller.abort();
    channel.close();
    close?.();
    release?.();
  };
}

export function watchRelay(receive: Receive) {
  let stop = subscribe(receive);
  const restore = (event: PageTransitionEvent) => {
    if (event.persisted) stop = subscribe(receive);
  };
  const leave = () => stop();
  window.addEventListener('pagehide', leave);
  window.addEventListener('pageshow', restore);
  return () => {
    window.removeEventListener('pagehide', leave);
    window.removeEventListener('pageshow', restore);
    stop();
  };
}
