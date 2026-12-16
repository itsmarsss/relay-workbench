import { useEffect, useState } from 'react';
import {
  boardFilters,
  boardURL,
  savedTaskViews,
  type BoardFilters,
  type TaskViewPreset,
} from './board';
import { Modal } from './Modal';
import { Icon, Select } from './UI';

const key = 'relay-task-views-v1';
function readViews() {
  try {
    return savedTaskViews(localStorage.getItem(key));
  } catch {
    return [];
  }
}

export function TaskViews({
  filters,
  onApply,
}: {
  filters: BoardFilters;
  onApply: (view: BoardFilters) => void;
}) {
  const [views, setViews] = useState(readViews);
  const [name, setName] = useState<string | null>(null);
  const [error, setError] = useState('');
  const url = boardURL(filters);
  const active = views.find((v) => v.url === url);
  const match = views.find((v) => v.name === name?.trim());
  useEffect(() => {
    const sync = (event: StorageEvent) => {
      if (event.key === key || !event.key) setViews(readViews());
    };
    window.addEventListener('storage', sync);
    return () => window.removeEventListener('storage', sync);
  }, []);
  function save(updated: TaskViewPreset[]) {
    try {
      localStorage.setItem(key, JSON.stringify(updated));
      setViews(updated);
      setName(null);
    } catch {
      setError(
        'Could not save views in this browser. Check storage permissions and available space.',
      );
    }
  }
  return (
    <>
      <div className="task-view-buttons">
        {views.length > 0 && (
          <Select
            label="Saved views"
            options={[
              { value: '', label: 'Saved views', disabled: true },
              ...views.map((v) => ({ value: v.name, label: v.name })),
            ]}
            value={active?.name || ''}
            onChange={(value) => {
              const view = views.find((v) => v.name === value);
              if (view) onApply(boardFilters(view.url));
            }}
          />
        )}
        <button
          type="button"
          onClick={() => {
            setName(active?.name || '');
            setError('');
          }}
        >
          <Icon name={active ? 'settings' : 'plus'} size={15} />
          {active ? 'Manage view' : 'Save view'}
        </button>
      </div>
      {name !== null && (
        <Modal
          title={active ? 'Manage task view' : 'Save task view'}
          onClose={() => setName(null)}
          onSubmit={(event) => {
            event.preventDefault();
            if (!name.trim() || (active && match && match !== active)) return;
            const target = active || match;
            const item = { name: name.trim(), url };
            save(target ? views.map((v) => (v === target ? item : v)) : [...views, item]);
          }}
          footer={
            <>
              {active && (
                <button
                  type="button"
                  className="danger"
                  onClick={() => save(views.filter((v) => v !== active))}
                >
                  Delete view
                </button>
              )}
              <button type="button" onClick={() => setName(null)}>
                Cancel
              </button>
              <button
                type="submit"
                className="primary"
                disabled={!name.trim() || !!(active && match && match !== active)}
              >
                {active ? 'Save changes' : match ? 'Replace view' : 'Save view'}
              </button>
            </>
          }
        >
          <p>
            Save this search, filters, sort order and layout in this browser. The view updates as
            tasks change.
          </p>
          <label className="field">
            <span>View name</span>
            <input
              value={name}
              onChange={(e) => setName(e.target.value)}
              required
              maxLength={60}
              placeholder="Release reviews"
            />
          </label>
          {match && match !== active && (
            <p role="status">
              {active
                ? 'Choose a different name. This one is already in use.'
                : 'Saving will replace the existing view with this name.'}
            </p>
          )}
          {error && <p role="alert">{error}</p>}
        </Modal>
      )}
    </>
  );
}
