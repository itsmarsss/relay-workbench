import { AppearanceSettings } from './Appearance';
import { NotificationSettings } from './Notifications';
import { UpdateSettings } from './UpdateSettings';
import { ConnectAgent } from './ConnectAgent';
import { SetupList } from './SetupList';
import { RoutingEvidence } from './WorkflowInsights';
import { useEffect, useMemo, useRef, useState } from 'react';
import { Select, ProviderIcon, ProviderName, providerName } from './UI';
import { Notice, useMutation, useResource, useSession } from './Session';
import type { RelayConfig } from './types';
import { asObject } from './task-data';
import { stageNames } from './presentation';
import { agentState as catalogState, agentStateLabel } from './agents';
const providers = ['codex', 'claude', 'pi'];
type SavedConfig = { config: RelayConfig; revision: string };
export function SettingsPage({
  onSave,
  mode = 'settings',
}: {
  mode?: 'settings' | 'agents';
  onSave: (revision: string, config: RelayConfig) => Promise<SavedConfig>;
}) {
  const { bootstrap } = useSession();
  const catalog = useModelCatalog();
  // All edits replace a top-level field. Reuse the immutable bootstrap until the
  // first edit and never clone or serialize every repository just to render.
  const [draft, setDraft] = useState<{ base: SavedConfig; changes: Record<string, unknown> }>(),
    [busy, setBusy] = useState(false),
    [message, setMessage] = useState('');
  const config = useMemo(
    () => (draft ? { ...draft.base.config, ...draft.changes } : bootstrap?.config),
    [draft, bootstrap?.config],
  );
  useEffect(() => {
    if (message !== 'Settings saved.') return;
    const timer = window.setTimeout(() => setMessage(''), 4000);
    return () => window.clearTimeout(timer);
  }, [message]);
  if (!config || !bootstrap) return <p role="status">Loading settings…</p>;
  const base = draft?.base ?? { config: bootstrap.config, revision: bootstrap.configRevision };
  function update(key: string, value: unknown) {
    setMessage('');
    setDraft((current) => {
      const changes = { ...current?.changes, [key]: value };
      if (!busy && JSON.stringify(value) === JSON.stringify(base.config[key])) delete changes[key];
      return Object.keys(changes).length ? { base, changes } : undefined;
    });
  }
  const agents = asObject(config.harnesses) || {},
    routing = asObject(config.routing) || {};
  // Whether each agent's CLI actually answers, from the model catalog.
  function agentState(id: string, on: boolean) {
    return catalogState(catalog.data?.[id], on, !!catalog.data || !!catalog.error);
  }
  // The agent a stage routed to a missing one falls back to.
  const fallbackAgent = ['claude', 'codex', 'pi'].find(
    (id) => agentState(id, asObject(agents[id])?.enabled !== false) === 'ready',
  );
  // Save only appears when something here differs from what is saved.
  const dirty = !!draft;
  function save() {
    if (!config || !draft || busy) return;
    setBusy(true);
    setMessage('');
    void onSave(base.revision, config)
      .then((saved) => {
        // Keep changes made while the request was in flight, on the revision
        // returned by the write itself. A second bootstrap could race another edit.
        setDraft((current) => {
          if (!current || current === draft) return undefined;
          const changes = { ...current.changes };
          for (const [key, value] of Object.entries(changes)) {
            if (
              value === config[key] ||
              JSON.stringify(value) === JSON.stringify(saved.config[key])
            )
              delete changes[key];
          }
          return Object.keys(changes).length ? { base: saved, changes } : undefined;
        });
        setMessage('Settings saved.');
      })
      .catch((e) => setMessage(e.message))
      .finally(() => setBusy(false));
  }
  return (
    <section className={`settings-page ${mode}-page`}>
      <div className="page-title">
        <div>
          <h1>{mode === 'agents' ? 'Agents' : 'Settings'}</h1>
          <p>
            {mode === 'agents'
              ? 'Configure providers and defaults for new tasks.'
              : 'Local configuration, execution limits, and private integration profiles.'}
          </p>
        </div>
      </div>
      <SectionMenu key={mode} />
      {mode === 'settings' && (
        <>
          <AppearanceSettings />
          <NotificationSettings />
          <UpdateSettings />
          <ConnectAgent />
          <section className="surface setup-settings">
            <div className="section-heading">
              <div>
                <h2>Setup</h2>
                <p>Everything Relay relies on. Installs and logins run only when you confirm.</p>
              </div>
            </div>
            <SetupList />
          </section>
        </>
      )}
      {mode === 'agents' && (
        <>
          <section className="agent-profiles" data-menu="Providers">
            <div className="agent-settings">
              {providers.map((id) => {
                const agent = asObject(agents[id]) || {};
                function field(key: string, value: unknown) {
                  update('harnesses', { ...agents, [id]: { ...agent, [key]: value } });
                }
                return (
                  <article className="surface agent-profile" key={id}>
                    <div className="agent-profile-heading">
                      <h2>
                        <ProviderName provider={id} size={30} />
                      </h2>
                      <p
                        className="agent-state"
                        data-state={agentState(id, agent.enabled !== false)}
                        title={String(asObject(catalog.data?.[id])?.error || '') || undefined}
                      >
                        {agentStateLabel[agentState(id, agent.enabled !== false)]}
                      </p>
                    </div>
                    <label className="field">
                      Executable
                      <input
                        value={String(agent.command || id)}
                        onChange={(e) => field('command', e.target.value)}
                        spellCheck={false}
                      />
                    </label>
                    <label className="field">
                      Default model
                      <ModelSelect
                        sharedCatalog={catalog}
                        provider={id}
                        value={String(agent.model || '')}
                        onChange={(value) => field('model', value)}
                      />
                    </label>
                    <label className="field">
                      Effort
                      <EffortSelect
                        provider={id}
                        value={String(agent.effort || '')}
                        onChange={(value) => field('effort', value)}
                      />
                    </label>
                    <label className="inline">
                      <input
                        type="checkbox"
                        checked={agent.enabled !== false}
                        onChange={(e) => field('enabled', e.target.checked)}
                        aria-label={`Enable ${providerName(id)} for routing`}
                      />
                      Enabled for routing
                    </label>
                  </article>
                );
              })}
            </div>
          </section>
          <section className="surface">
            <h2>Specialist routing</h2>
            <p className="form-note">Defaults for new tasks. Each task keeps its own routing.</p>
            <div className="form-grid">
              {['triage', 'investigate', 'plan', 'implement', 'review'].map((stage) => (
                <label className="field" key={stage}>
                  {stageNames[stage]}
                  <Select
                    label={`${stage} provider`}
                    value={String(routing[stage] || 'codex')}
                    options={providers.map((value) => ({
                      value,
                      label: providerName(value),
                      icon: <ProviderIcon provider={value} size={22} />,
                    }))}
                    onChange={(value) => update('routing', { ...routing, [stage]: value })}
                  />
                  {(() => {
                    const id = String(routing[stage] || 'codex');
                    const state = agentState(id, asObject(agents[id])?.enabled !== false);
                    return state === 'missing' || state === 'off' ? (
                      <small className="agent-state" data-state="missing">
                        {providerName(id)} is {state === 'off' ? 'turned off' : 'not installed'}, so{' '}
                        {fallbackAgent ? providerName(fallbackAgent) : 'an installed agent'} runs
                        this stage
                      </small>
                    ) : null;
                  })()}
                </label>
              ))}
            </div>
          </section>
          <section className="surface">
            <RoutingEvidence
              config={config}
              onApply={(stage, provider) => update('routing', { ...routing, [stage]: provider })}
            />
          </section>
        </>
      )}
      {mode === 'settings' && (
        <>
          <section className="surface">
            <h2>Execution</h2>
            <p className="form-note">Control concurrency, retries, and run duration.</p>
            <div className="form-grid">
              {[
                [
                  'concurrency',
                  'Concurrent tasks',
                  1,
                  8,
                  'Work in different repositories concurrently.',
                ],
                [
                  'maxRepairRounds',
                  'Automatic repair rounds',
                  1,
                  10,
                  'Pause for your input after repeated failures.',
                ],
                [
                  'maxRecoveryAttempts',
                  'Blocker recovery attempts',
                  0,
                  5,
                  'Agents try to resolve blockers before asking you.',
                ],
                [
                  'timeoutMinutes',
                  'Stage budget (minutes)',
                  1,
                  240,
                  'Time available for each stage before it pauses.',
                ],
              ].map(([key, label, min, max, hint]) => (
                <label className="field" key={key}>
                  {label}
                  <input
                    type="number"
                    min={Number(min)}
                    max={Number(max)}
                    value={Number(config[String(key)] || min)}
                    onChange={(e) => update(String(key), Number(e.target.value))}
                  />
                  <small className="form-note">{hint}</small>
                </label>
              ))}
            </div>
          </section>
          <section className="surface">
            <h2>Relay agent</h2>
            <div className="form-grid">
              <label className="field">
                Agent
                <Select
                  label="Default Relay agent"
                  value={String(asObject(config.workspaceAgent)?.provider || 'claude')}
                  options={providers.map((value) => ({
                    value,
                    label: providerName(value),
                    icon: <ProviderIcon provider={value} size={22} />,
                  }))}
                  onChange={(provider) =>
                    update('workspaceAgent', {
                      ...asObject(config.workspaceAgent),
                      provider,
                      model: '',
                      effort: '',
                    })
                  }
                />
              </label>
              <label className="field">
                Model
                <ModelSelect
                  sharedCatalog={catalog}
                  provider={String(asObject(config.workspaceAgent)?.provider || 'claude')}
                  value={String(asObject(config.workspaceAgent)?.model || '')}
                  onChange={(model) =>
                    update('workspaceAgent', { ...asObject(config.workspaceAgent), model })
                  }
                />
              </label>
              <label className="field">
                Effort
                <EffortSelect
                  provider={String(asObject(config.workspaceAgent)?.provider || 'claude')}
                  value={String(asObject(config.workspaceAgent)?.effort || '')}
                  onChange={(effort) =>
                    update('workspaceAgent', { ...asObject(config.workspaceAgent), effort })
                  }
                />
              </label>
            </div>
            <p className="muted">Execution and settings proposals always need your approval.</p>
            {Object.entries(asObject(asObject(config.workspaceAgent)?.permissions) || {}).map(
              ([key, value]) => (
                <label className="check-row permission-row" key={key}>
                  <input
                    type="checkbox"
                    checked={value === true}
                    onChange={(e) =>
                      update('workspaceAgent', {
                        ...asObject(config.workspaceAgent),
                        permissions: {
                          ...asObject(asObject(config.workspaceAgent)?.permissions),
                          [key]: e.target.checked,
                        },
                      })
                    }
                  />
                  <span>
                    {permissionLabels[key]?.[0] || key.replace(/([A-Z])/g, ' $1').toLowerCase()}
                    {permissionLabels[key] && <small>{permissionLabels[key][1]}</small>}
                  </span>
                </label>
              ),
            )}
            <label className="field">
              Also ask before
              <textarea
                rows={4}
                spellCheck={false}
                placeholder={'deploytool ship\nmcp__chat__send_*\n!dangerous-tool wipe'}
                value={(Array.isArray(asObject(config.workspaceAgent)?.confirmCommands)
                  ? (asObject(config.workspaceAgent)!.confirmCommands as unknown[])
                  : []
                )
                  .map(String)
                  .join('\n')}
                onChange={(e) =>
                  update('workspaceAgent', {
                    ...asObject(config.workspaceAgent),
                    confirmCommands: e.target.value.split('\n').slice(0, 100),
                  })
                }
              />
              <small className="form-note">
                Operator chats always ask before git push, opening, editing or commenting on pull
                requests, gh api writes, other HTTP writes, deleting and discarding work; merges and
                force pushes never run. Add one command prefix or MCP tool pattern per line; start a
                line with ! to block it outright.
              </small>
            </label>
          </section>
          <section className="surface">
            <div className="section-heading">
              <div>
                <h2>Storage and worktrees</h2>
                <p>Monitor free space, warning thresholds and rebuildable files.</p>
              </div>
              <a className="button-link" href="#storage">
                Manage storage
              </a>
            </div>
          </section>
          <StateTransfer />
        </>
      )}
      {(dirty || message) && (
        <div className="settings-save-bar" role="region" aria-label="Unsaved settings">
          <span role="status">
            {dirty && (!message || message === 'Settings saved.') ? 'Unsaved changes' : message}
          </span>
          {dirty && (
            <>
              <button
                type="button"
                disabled={busy}
                onClick={() => {
                  setDraft(undefined);
                  setMessage('');
                }}
              >
                Discard
              </button>
              <button className="primary" disabled={busy} onClick={save}>
                {busy ? 'Saving…' : mode === 'agents' ? 'Save agent settings' : 'Save settings'}
              </button>
            </>
          )}
        </div>
      )}
    </section>
  );
}
export function useModelCatalog(enabled = true) {
  return useResource<
    Record<string, { status?: string; models?: { id: string; name: string }[]; error?: string }>
  >(enabled ? '/api/models' : null);
}

type ModelProps = {
  provider: string;
  value: string;
  onChange: (value: string) => void;
};
type ModelCatalog = ReturnType<typeof useModelCatalog>;

export function ModelSelect({
  sharedCatalog,
  ...props
}: ModelProps & { sharedCatalog?: ModelCatalog }) {
  return sharedCatalog ? (
    <ModelControl {...props} catalog={sharedCatalog} />
  ) : (
    <StandaloneModelSelect {...props} />
  );
}

function StandaloneModelSelect(props: ModelProps) {
  const catalog = useModelCatalog();
  return <ModelControl {...props} catalog={catalog} />;
}

function ModelControl({
  provider,
  value,
  onChange,
  catalog,
}: ModelProps & { catalog: ModelCatalog }) {
  const mutation = useMutation();
  const entry = catalog.data?.[provider];
  const options = useMemo(
    () => [
      { value: '', label: 'Provider default' },
      ...(entry?.models || []).map((model) => ({ value: model.id, label: model.name })),
    ],
    [entry],
  );
  return (
    <div className="model-control">
      <Select
        label={`${provider} model`}
        value={value}
        options={options}
        onChange={onChange}
        custom
      />
      <button
        type="button"
        className="text-button"
        title={mutation.error || entry?.error || catalog.error || 'Refresh available models'}
        disabled={mutation.busy}
        onClick={() => void mutation.run('/api/models/discover', { force: true }).catch(() => {})}
      >
        Refresh
      </button>
    </div>
  );
}
export { MemoryPage } from './MemoryPage';
export function EffortSelect({
  provider,
  value,
  onChange,
}: {
  provider: string;
  value: string;
  onChange: (value: string) => void;
}) {
  const levels =
    provider === 'codex'
      ? ['none', 'minimal', 'low', 'medium', 'high', 'xhigh', 'max', 'ultra']
      : provider === 'pi'
        ? ['off', 'minimal', 'low', 'medium', 'high', 'xhigh', 'max']
        : ['low', 'medium', 'high', 'xhigh', 'max'];
  return (
    <Select
      label="Agent effort"
      value={value}
      onChange={onChange}
      options={['', ...levels].map((value) => ({ value, label: value || 'Configured default' }))}
    />
  );
}

function StateTransfer() {
  const { bootstrap } = useSession();
  const [busy, setBusy] = useState(false),
    [error, setError] = useState('');
  async function download() {
    if (!bootstrap || busy) return;
    setBusy(true);
    setError('');
    try {
      const response = await fetch('/api/state/export', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json', 'X-Relay-Token': bootstrap.token },
        body: '{}',
      });
      if (!response.ok) {
        const value = await response.json();
        throw new Error(value.error || 'Could not export state');
      }
      const url = URL.createObjectURL(await response.blob());
      const link = document.createElement('a');
      link.href = url;
      link.download = 'relay-state.tar.gz';
      link.click();
      window.setTimeout(() => URL.revokeObjectURL(url), 1000);
    } catch (e) {
      setError(e instanceof Error ? e.message : 'Export failed');
    } finally {
      setBusy(false);
    }
  }
  return (
    <section className="surface">
      <div className="section-heading">
        <div>
          <h2>Backup and restore</h2>
          <p className="muted">
            Save tasks, activity, chats, memory and images. Worktrees and build files stay on disk.
          </p>
        </div>
        <button disabled={busy || !bootstrap} onClick={() => void download()}>
          {busy ? 'Preparing…' : 'Export state'}
        </button>
      </div>
      <details>
        <summary>Import into another instance</summary>
        <p>
          Import with the Go command using{' '}
          <code>--import-state relay-state.tar.gz --data-dir /path/to/new-state</code>. The
          destination must not exist. Imported tasks stay read-only; create a fresh draft to run
          them in new worktrees. Providers are disabled until you configure the new instance.
        </p>
      </details>
      {error && <Notice>{error}</Notice>}
    </section>
  );
}

// What each Relay agent permission lets it do, in words.
const permissionLabels: Record<string, [string, string]> = {
  readSettings: ['Read settings', 'See how Relay, agents and repositories are configured.'],
  readMemory: ['Read memory', 'Use the knowledge you approved on the Memory page.'],
  createDrafts: ['Create task drafts', 'Draft new tasks for you to start.'],
  proposeTasks: ['Propose task changes', 'Suggest starts, retries and edits for you to approve.'],
  proposeSettings: [
    'Propose settings changes',
    'Suggest configuration changes for you to approve.',
  ],
};

// Jump links to each section of a long settings page, taken from its headings.
function SectionMenu() {
  const menu = useRef<HTMLElement>(null),
    [sections, setSections] = useState<{ id: string; label: string }[]>([]);
  useEffect(() => {
    const page = menu.current?.closest('.settings-page');
    if (!page) return;
    const found: { id: string; label: string }[] = [];
    page
      .querySelectorAll<HTMLElement>(':scope > section, :scope > .agent-profiles')
      .forEach((section) => {
        const heading = section.querySelector('h2');
        const label = section.dataset.menu || heading?.textContent?.trim();
        if (!label) return;
        const id = 'settings-' + label.toLowerCase().replace(/[^a-z0-9]+/g, '-');
        section.id = id;
        found.push({ id, label });
      });
    setSections(found);
  }, []);
  return (
    <nav
      ref={menu}
      className="settings-menu"
      aria-label="Settings sections"
      hidden={sections.length < 3}
    >
      {sections.map((section) => (
        <a
          key={section.id}
          href={'#' + section.id}
          onClick={(event) => {
            event.preventDefault();
            document.getElementById(section.id)?.scrollIntoView({
              block: 'start',
              behavior:
                document.documentElement.dataset.lowMotion === 'true' ? 'instant' : 'smooth',
            });
          }}
        >
          {section.label}
        </a>
      ))}
    </nav>
  );
}
