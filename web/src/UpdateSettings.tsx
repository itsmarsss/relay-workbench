import { Notice, useMutation, useResource } from './Session';
import { Setting } from './UI';
import { ago } from './presentation';

type UpdateStatus = {
  enabled: boolean;
  available: boolean;
  state: string;
  summary: string;
  current?: string;
  latest?: string;
  checkedAt?: string;
};

// Keeping a Relay that runs from its own repository up to date with commits that passed CI.
export function UpdateSettings() {
  const status = useResource<UpdateStatus>('/api/updates'),
    mutation = useMutation();
  const value = status.data;
  async function send(body: Record<string, unknown>) {
    await mutation.run('/api/updates', body);
    await status.refresh();
  }
  return (
    <>
      <Setting
        plain
        label="Automatic updates"
        hint={
          !value ? (
            ''
          ) : value.available ? (
            <span role="status" className="update-status" data-state={value.state}>
              {value.enabled
                ? value.summary || 'Waiting for the first check.'
                : 'Off. When on, Relay takes new commits on main once their CI passes, then restarts when nothing is running.'}
              {value.current && ` · running ${value.current}`}
              {value.checkedAt && ` · checked ${ago(value.checkedAt).toLowerCase()}`}
            </span>
          ) : (
            'Work when Relay runs from a clone of its repository.'
          )
        }
      >
        {value?.available ? (
          <>
            <input
              type="checkbox"
              aria-label="Automatic updates"
              checked={value.enabled}
              disabled={mutation.busy}
              onChange={() => void send({ enabled: !value.enabled }).catch(() => {})}
            />
            {value.enabled && (
              <button
                type="button"
                disabled={mutation.busy}
                onClick={() => void send({ check: true }).catch(() => {})}
              >
                Check now
              </button>
            )}
          </>
        ) : (
          value && <span className="muted">Unavailable</span>
        )}
      </Setting>
      {(status.error || mutation.error) && <Notice>{status.error || mutation.error}</Notice>}
    </>
  );
}
