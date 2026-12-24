import { useEffect, useRef, useState } from 'react';
import { request, useMutation, useResource, useSession, Notice } from './Session';
import { Icon, Setting } from './UI';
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

// The wider answers a step may have: for a while, or for good when the only question is a program
// Relay does not know. One that leaves this machine, deletes work or takes a decision offers none.
export function ScopeButtons({
  approval,
  disabled,
  onRemember,
  onTrust,
}: {
  approval: Approval;
  disabled: boolean;
  onRemember: (scope: AskScope) => void;
  onTrust: (command: string) => void;
}) {
  return (
    <>
      {(approval.scopes || []).map((scope) => (
        <button key={scope} type="button" disabled={disabled} onClick={() => onRemember(scope)}>
          {scopeLabels[scope]}
        </button>
      ))}
      {approval.trust && (
        <button
          type="button"
          className="trust-command"
          disabled={disabled}
          title={`Saves “${approval.trust}” in Settings. Relay still asks when it would send, publish or delete something.`}
          onClick={() => onTrust(approval.trust!)}
        >
          Don’t ask again for <code>{approval.trust}</code>
        </button>
      )}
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
  async function answer(decision: 'allow' | 'deny' | 'trust') {
    if (!item || !approval || !quick || busy) return;
    setBusy(true);
    setError('');
    try {
      await request(`/api/chats/${item.chatId}/permission`, bootstrap?.token, {
        approvalId: approval.id,
        decision,
        ...(decision === 'trust' ? { trust: approval.trust } : {}),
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
            <ScopeButtons
              approval={{ ...approval, scopes: [] }}
              disabled={busy}
              onRemember={() => {}}
              onTrust={() => void answer('trust')}
            />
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

// UnfamiliarCommands turns on asking about commands only because Relay does not know them, and
// shows the trusted list that goes with it. It is saved at once and kept apart from the settings
// agents can propose.
export function UnfamiliarCommands() {
  const { data, error, refresh } = useResource<{ askUnfamiliar?: boolean }>('/api/permissions');
  const mutation = useMutation();
  const on = data?.askUnfamiliar === true;
  return (
    <>
      <Setting
        label="Ask about unfamiliar commands"
        hint="Also ask before a program Relay does not know, unless it only reads. Off, such a command runs unless it looks like it sends, publishes or deletes something, or uses a login."
      >
        <input
          type="checkbox"
          aria-label="Ask about unfamiliar commands"
          disabled={!data || mutation.busy}
          checked={on}
          onChange={(event) =>
            void mutation
              .run('/api/permissions', { askUnfamiliar: event.target.checked })
              .catch(() => {})
              .then(refresh)
          }
        />
      </Setting>
      {(error || mutation.error) && <Notice>{error || mutation.error}</Notice>}
      {on && (
        <Setting
          plain
          wide
          label="Trusted commands"
          hint="A program Relay does not know and its subcommand, saved until you remove it. Relay still asks when one would send, publish or delete something, or uses a login."
        >
          <TrustedCommands />
        </Setting>
      )}
    </>
  );
}

// TrustedCommands is the person's own list of commands Relay stops asking about only because it
// does not know them. Every change is saved at once, apart from the other settings.
function TrustedCommands() {
  const { data, error, refresh } = useResource<{ trusted: string[] }>('/api/permissions');
  const mutation = useMutation();
  const [draft, setDraft] = useState(''),
    [editing, setEditing] = useState<{ from: string; to: string } | null>(null);
  const rows = data?.trusted || [];
  async function save(body: { trust?: string; untrust?: string }) {
    try {
      await mutation.run('/api/permissions', body);
      await refresh();
      return true;
    } catch {
      return false;
    }
  }
  async function add() {
    if (draft.trim() && (await save({ trust: draft.trim() }))) setDraft('');
  }
  async function change() {
    if (!editing?.to.trim()) return;
    const same = editing.to.trim() === editing.from;
    if (same || (await save({ untrust: editing.from, trust: editing.to.trim() }))) setEditing(null);
  }
  return (
    <div className="remembered-permissions">
      {error && <Notice>{error}</Notice>}
      {mutation.error && <Notice>{mutation.error}</Notice>}
      {!!rows.length && (
        <ul>
          {rows.map((row) => (
            <li key={row}>
              {editing?.from === row ? (
                <>
                  <input
                    autoFocus
                    aria-label={`Change ${row}`}
                    spellCheck={false}
                    value={editing.to}
                    onChange={(e) => setEditing({ from: row, to: e.target.value })}
                    onKeyDown={(e) => {
                      if (e.key === 'Enter') {
                        e.preventDefault();
                        void change();
                      }
                      if (e.key === 'Escape') {
                        e.stopPropagation();
                        setEditing(null);
                      }
                    }}
                  />
                  <button type="button" disabled={mutation.busy} onClick={() => void change()}>
                    Save
                  </button>
                </>
              ) : (
                <>
                  <code>{row}</code>
                  <span className="trusted-actions">
                    <button
                      type="button"
                      aria-label={`Edit ${row}`}
                      disabled={mutation.busy}
                      onClick={() => setEditing({ from: row, to: row })}
                    >
                      Edit
                    </button>
                    <button
                      type="button"
                      aria-label={`Remove ${row}`}
                      disabled={mutation.busy}
                      onClick={() => void save({ untrust: row })}
                    >
                      Remove
                    </button>
                  </span>
                </>
              )}
            </li>
          ))}
        </ul>
      )}
      <div className="trusted-add">
        <input
          aria-label="Command to trust"
          placeholder="tool report"
          spellCheck={false}
          value={draft}
          onChange={(e) => setDraft(e.target.value)}
          onKeyDown={(e) => {
            if (e.key === 'Enter') {
              e.preventDefault();
              void add();
            }
          }}
        />
        <button type="button" disabled={mutation.busy || !draft.trim()} onClick={() => void add()}>
          Add
        </button>
      </div>
    </div>
  );
}
