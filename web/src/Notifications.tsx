import { useEffect, useRef, useState } from 'react';
import { Setting } from './UI';
import type { Task } from './types';
import type { InboxItem } from './approvals';
import { askLine } from './chat-transcript';
const key = 'relay-desktop-notifications';
function enabled() {
  try {
    return localStorage.getItem(key) === 'true';
  } catch {
    return false;
  }
}
export function useTaskNotifications(tasks: Task[], ready: boolean) {
  const previous = useRef<Map<string, string> | null>(null);
  useEffect(() => {
    if (!ready) return;
    const next = new Map(
      tasks.map((task) => [task.id, `${task.status}:${task.currentRun?.id || ''}`]),
    );
    const old = previous.current;
    previous.current = next;
    if (
      !old ||
      !enabled() ||
      typeof Notification === 'undefined' ||
      Notification.permission !== 'granted'
    )
      return;
    for (const task of tasks) {
      const signature = next.get(task.id)!;
      if (
        old.get(task.id) === signature ||
        !['awaiting_plan', 'awaiting_final', 'blocked', 'completed'].includes(task.status)
      )
        continue;
      const seenKey = `${key}:seen:${task.id}`;
      try {
        if (localStorage.getItem(seenKey) === signature) continue;
        localStorage.setItem(seenKey, signature);
      } catch {}
      const label = (
        {
          awaiting_plan: 'Choose an approach',
          awaiting_final: 'Final review',
          blocked: 'Needs your decision',
          completed: 'Pipeline done',
        } as Record<string, string>
      )[task.status];
      try {
        const notice = new Notification(`${label} · ${task.title}`, {
          body: (
            task.latestSummary ||
            task.error ||
            'Open Relay to review the recorded result.'
          ).slice(0, 240),
          tag: `relay-${task.id}`,
        });
        notice.onclick = () => {
          window.focus();
          location.hash = `task/${task.id}/overview`;
          notice.close();
        };
      } catch {
        /* Browsers can reject notifications after permission is revoked. */
      }
    }
  }, [tasks, ready]);
}
export function NotificationSettings() {
  const [active, setActive] = useState(enabled),
    [message, setMessage] = useState(''),
    [busy, setBusy] = useState(false);
  async function toggle() {
    if (busy) return;
    if (active) {
      try {
        localStorage.setItem(key, 'false');
      } catch {}
      setActive(false);
      return;
    }
    if (typeof Notification === 'undefined') {
      setMessage('Desktop notifications are unavailable in this browser.');
      return;
    }
    setBusy(true);
    try {
      const permission = await Notification.requestPermission();
      if (permission !== 'granted') {
        setMessage('Notifications are blocked in browser permissions.');
        return;
      }
      localStorage.setItem(key, 'true');
      setActive(true);
      setMessage('');
    } catch {
      setMessage('Could not enable notifications. Check browser permissions.');
    } finally {
      setBusy(false);
    }
  }
  return (
    <Setting
      label="Desktop notifications"
      hint={
        message ? (
          <span role="status">{message}</span>
        ) : (
          'When a task needs you or finishes, while Relay is open.'
        )
      }
    >
      <input
        type="checkbox"
        aria-label="Desktop notifications"
        checked={active}
        disabled={busy}
        onChange={() => void toggle()}
      />
    </Setting>
  );
}

// Offered beside a running task while notifications are off: one click, and Relay tells you when
// it needs you instead of you checking back.
export function NotifyOffer() {
  const [state, setState] = useState(() =>
    typeof Notification === 'undefined' || enabled() ? 'hidden' : 'offer',
  );
  if (state === 'hidden') return null;
  if (state === 'on') return <span className="notify-offer muted">You'll get a notification.</span>;
  return (
    <button
      type="button"
      className="text-button notify-offer"
      onClick={() => {
        void Notification.requestPermission()
          .then((permission) => {
            if (permission === 'granted') {
              try {
                localStorage.setItem(key, 'true');
              } catch {}
              setState('on');
            } else setState('hidden');
          })
          .catch(() => setState('hidden'));
      }}
    >
      Notify me when it needs me
    </button>
  );
}

// A step an operator chat waits on gets a desktop notification once, so a confirmation is not
// missed while its chat is closed or Relay is in the background.
export function useConfirmationNotifications(items: InboxItem[]) {
  const seen = useRef<Set<string> | null>(null);
  useEffect(() => {
    const waiting = items.flatMap((item) =>
      item.kind === 'confirmation' ? [item] : item.confirmation ? [item.confirmation] : [],
    );
    const ids = new Set(waiting.map((item) => item.id));
    const before = seen.current;
    seen.current = ids;
    if (
      !before ||
      !enabled() ||
      typeof Notification === 'undefined' ||
      Notification.permission !== 'granted'
    )
      return;
    for (const item of waiting) {
      if (before.has(item.id)) continue;
      try {
        const notice = new Notification(`Confirm · ${item.chatName || 'Relay chat'}`, {
          body: (item.approval ? askLine(item.approval) : 'A chat step is waiting for you.').slice(
            0,
            240,
          ),
          tag: `relay-${item.id}`,
        });
        notice.onclick = () => {
          window.focus();
          location.hash = 'inbox';
          notice.close();
        };
      } catch {
        /* Browsers can reject notifications after permission is revoked. */
      }
    }
  }, [items]);
}
