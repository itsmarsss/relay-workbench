// Leave room beside the event stream for terminal input and regular API reads
// on a six-connection HTTP/1.1 origin. A slot belongs to a viewer, never the
// underlying terminal. Releasing one leaves the task and its session running.
const limit = 3;
let active = 0;
const waiting = new Set<() => void>();

// A per-page fallback for browsers where Web Locks are unavailable.
function localSlot(signal: AbortSignal, run: () => Promise<void>) {
  const cancel = () => waiting.delete(start);
  const start = () => {
    waiting.delete(start);
    signal.removeEventListener('abort', cancel);
    if (signal.aborted) return;
    active++;
    void run().finally(() => {
      active--;
      waiting.values().next().value?.();
    });
  };
  if (active < limit) start();
  else {
    waiting.add(start);
    signal.addEventListener('abort', cancel, { once: true });
  }
}

async function slot(signal: AbortSignal, run: () => Promise<void>) {
  if (location.origin === 'null' || !navigator.locks) return localSlot(signal, run);
  // Queue for the first available slot across tabs. Cancel the other requests
  // as soon as one succeeds, including when two grants arrive together.
  const pending = new AbortController();
  const cancel = () => pending.abort();
  signal.addEventListener('abort', cancel, { once: true });
  try {
    await Promise.allSettled(
      Array.from({ length: limit }, (_, index) =>
        navigator.locks.request(
          'relay-terminal-view-' + index,
          { signal: pending.signal },
          async () => {
            if (pending.signal.aborted) return;
            pending.abort();
            await run();
          },
        ),
      ),
    );
    if (!pending.signal.aborted) localSlot(signal, run);
  } finally {
    signal.removeEventListener('abort', cancel);
  }
}

export function watchTerminal(
  host: HTMLElement,
  stream: (signal: AbortSignal) => Promise<void>,
  preview: () => void,
) {
  let current: AbortController | undefined;
  let timer: number | undefined;
  function pause() {
    clearTimeout(timer);
    current?.abort();
    current = undefined;
  }
  function sync() {
    if (document.hidden || host.closest('[inert], [hidden]') || !host.getClientRects().length)
      return pause();
    if (current) return;
    current = new AbortController();
    const { signal } = current;
    timer = window.setTimeout(preview, 120);
    void slot(signal, async () => {
      if (signal.aborted) return;
      clearTimeout(timer);
      // xterm may still be processing a large snapshot at unmount.
      // Never keep a browser lock while waiting for its write callback.
      await Promise.race([
        new Promise<void>((resolve) =>
          signal.addEventListener('abort', () => resolve(), { once: true }),
        ),
        stream(signal),
      ]);
    });
  }
  const pane = host.closest('.pane');
  const attributes = new MutationObserver(sync);
  if (pane) attributes.observe(pane, { attributeFilter: ['inert'] });
  const size = new ResizeObserver(sync);
  size.observe(host);
  document.addEventListener('visibilitychange', sync);
  window.addEventListener('pagehide', pause);
  window.addEventListener('pageshow', sync);
  sync();
  return () => {
    attributes.disconnect();
    size.disconnect();
    document.removeEventListener('visibilitychange', sync);
    window.removeEventListener('pagehide', pause);
    window.removeEventListener('pageshow', sync);
    pause();
  };
}
