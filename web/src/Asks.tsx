import { useEffect, useRef, useState } from 'react';
import { request, useMutation, useResource, useSession, Notice } from './Session';
import { Icon } from './UI';
import {
  approvalText,
  askSteps,
  scopeLabels,
  type Approval,
  type AskScope,
} from './chat-transcript';
import { answerable, operationLabels, waitingAsks, type InboxItem } from './approvals';

// A step waiting for the person, wherever it is shown: what happens, where, and whether it can be
// undone, one line each.
export function AskSteps({ approval }: { approval: Approval }) {
  return (
    <ul className="ask-steps">
      {askSteps(approval).map((step) => (
        <li key={step.rule + step.what}>
          <strong>{step.what}</strong>
          {(step.where || step.undo) && (
            <small>{[step.where, step.undo].filter(Boolean).join(' · ')}</small>
          )}
        </li>
      ))}
    </ul>
  );
}

// The wider answers a step may have. One that leaves this machine, deletes work or takes a
// decision offers none.
export function ScopeButtons({
  approval,
  disabled,
  onRemember,
}: {
  approval: Approval;
  disabled: boolean;
  onRemember: (scope: AskScope) => void;
}) {
  return (
    <>
      {(approval.scopes || []).map((scope) => (
        <button key={scope} type="button" disabled={disabled} onClick={() => onRemember(scope)}>
          {scopeLabels[scope]}
        </button>
      ))}
    </>
  );
}

// How long an ask must have been on screen before a key answers it, so a key pressed for one ask
// never lands on the next.
const settle = 700;

// AskBar shows the oldest waiting step on every page and takes a one-key answer.
export function AskBar({
  items,
  shortcuts,
  onOpen,
}: {
  items: InboxItem[];
  shortcuts: boolean;
  onOpen: () => void;
}) {
  const { bootstrap } = useSession();
  const [done, setDone] = useState<string[]>([]),
    [busy, setBusy] = useState(false),
    [error, setError] = useState('');
  const waiting = waitingAsks(items).filter((item) => !done.includes(item.approval!.id));
  const item = waiting[0],
    approval = item?.approval,
    quick = !!item && answerable(item);
  const shown = useRef({ id: '', at: 0 });
  useEffect(() => {
    shown.current = { id: approval?.id || '', at: Date.now() };
    setError('');
  }, [approval?.id]);
  async function answer(decision: 'allow' | 'deny') {
    if (!item || !approval || !quick || busy) return;
    setBusy(true);
    setError('');
    try {
      await request(`/api/chats/${item.chatId}/permission`, bootstrap?.token, {
        approvalId: approval.id,
        decision,
      });
      setDone((ids) => [...ids.slice(-50), approval.id]);
    } catch (failure) {
      setError(failure instanceof Error ? failure.message : 'Could not answer.');
    } finally {
      setBusy(false);
      window.dispatchEvent(new Event('relay-data-change'));
    }
  }
  useEffect(() => {
    if (!shortcuts || !quick) return;
    function key(event: KeyboardEvent) {
      const letter = event.key.toLowerCase();
      if (
        (letter !== 'a' && letter !== 'd') ||
        event.defaultPrevented ||
        event.isComposing ||
        event.repeat ||
        event.ctrlKey ||
        event.metaKey ||
        event.altKey ||
        event.shiftKey ||
        shown.current.id !== approval?.id ||
        Date.now() - shown.current.at < settle ||
        document.querySelector('dialog[open]') ||
        (event.target as HTMLElement)?.closest?.(
          'input,textarea,select,[contenteditable]:not([contenteditable=false]),[role=combobox],[role=textbox],[role=listbox],[role=menu],.live-terminal-screen',
        )
      )
        return;
      event.preventDefault();
      void answer(letter === 'a' ? 'allow' : 'deny');
    }
    window.addEventListener('keydown', key);
    return () => window.removeEventListener('keydown', key);
  });
  if (!item || !approval) return null;
  const operation = approval.preview?.operation || '';
  return (
    <section className="ask-bar" aria-label="Waiting for your answer">
      <header>
        <Icon name="alert" size={15} />
        <span>
          {waiting.length > 1 ? `1 of ${waiting.length} steps waiting` : 'A step is waiting'} in “
          {item.chatName}”
        </span>
      </header>
      {quick ? (
        <>
          <AskSteps approval={approval} />
          {approval.cwd && <small className="ask-place">In {approval.cwd}</small>}
          <pre>
            <code>{approvalText(approval)}</code>
          </pre>
        </>
      ) : (
        <p>{operationLabels[operation] || operation} needs your decision.</p>
      )}
      {error && <Notice>{error}</Notice>}
      <div className="confirm-actions">
        {quick && (
          <>
            <button
              type="button"
              className="primary"
              aria-keyshortcuts={shortcuts ? 'a' : undefined}
              disabled={busy}
              onClick={() => void answer('allow')}
            >
              Allow {shortcuts && <kbd aria-hidden="true">A</kbd>}
            </button>
            <button
              type="button"
              aria-keyshortcuts={shortcuts ? 'd' : undefined}
              disabled={busy}
              onClick={() => void answer('deny')}
            >
              Deny {shortcuts && <kbd aria-hidden="true">D</kbd>}
            </button>
          </>
        )}
        <button type="button" className={quick ? 'text-button' : 'primary'} onClick={onOpen}>
          {quick ? 'Open inbox' : 'Review'}
        </button>
      </div>
    </section>
  );
}

type Permission = {
  id: string;
  label: string;
  scope: AskScope;
  name: string;
  expiresAt: string;
};

// RememberedPermissions lists the answers still in force. Each can be ended at once.
export function RememberedPermissions() {
  const { data, error, refresh } = useResource<{ permissions: Permission[] }>('/api/permissions');
  const mutation = useMutation();
  const rows = data?.permissions || [];
  return (
    <div className="remembered-permissions">
      {error && <Notice>{error}</Notice>}
      {mutation.error && <Notice>{mutation.error}</Notice>}
      {!rows.length && (
        <p className="muted">
          None. Steps that stay on this machine offer an 8-hour answer when they ask.
        </p>
      )}
      {!!rows.length && (
        <ul>
          {rows.map((row) => (
            <li key={row.id}>
              <span>
                <strong>{row.label}</strong>
                <small>
                  {{ task: 'Task', repository: 'Repository', chat: 'Chat' }[row.scope]} “{row.name}”
                  · until{' '}
                  {new Date(row.expiresAt).toLocaleTimeString([], {
                    hour: 'numeric',
                    minute: '2-digit',
                  })}
                </small>
              </span>
              <button
                type="button"
                aria-label={`End: ${row.label} (${row.name})`}
                disabled={mutation.busy}
                onClick={() =>
                  void mutation
                    .run('/api/permissions', { revoke: row.id })
                    .catch(() => {})
                    .then(refresh)
                }
              >
                End
              </button>
            </li>
          ))}
        </ul>
      )}
    </div>
  );
}
