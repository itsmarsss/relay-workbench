import { AppearanceSettings } from './Appearance';
import { NotificationSettings } from './Notifications';
import { RememberedPermissions, TrustedCommands } from './Asks';
import { UpdateSettings } from './UpdateSettings';
import { ConnectAgent } from './ConnectAgent';
import { SetupList } from './SetupList';
import { RoutingEvidence } from './WorkflowInsights';
import { useEffect, useMemo, useRef, useState } from 'react';
import { Icon, Select, Setting, ProviderIcon, ProviderName, providerName } from './UI';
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
  const relayAgent = asObject(config.workspaceAgent),
    relayProvider = String(relayAgent?.provider || 'claude');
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
        <h1>{mode === 'agents' ? 'Agents' : 'Settings'}</h1>
      </div>
      <SectionMenu key={mode} />
      {mode === 'agents' && (
        <>
          <section className="surface agent-profiles" data-menu="Providers">
            {providers.map((id) => {
              const agent = asObject(agents[id]) || {};
              function field(key: string, value: unknown) {
                update('harnesses', { ...agents, [id]: { ...agent, [key]: value } });
              }
              const state = agentState(id, agent.enabled !== false);
              return (
                <article className="agent-profile" key={id}>
                  <div className="agent-profile-heading">
                    <h2>
                      <ProviderName provider={id} size={20} />
                    </h2>
                    <span
                      className="agent-state"
                      data-state={state}
                      title={String(asObject(catalog.data?.[id])?.error || '') || undefined}
                    >
                      {agentStateLabel[state]}
                    </span>
                  </div>
                  <label className="field">
                    <span>Executable</span>
                    <input
                      value={String(agent.command || id)}
                      onChange={(e) => field('command', e.target.value)}
                      spellCheck={false}
                    />
                  </label>
                  <label className="field">
                    <span>Default model</span>
                    <ModelSelect
                      sharedCatalog={catalog}
                      provider={id}
                      value={String(agent.model || '')}
                      onChange={(value) => field('model', value)}
                    />
                  </label>
                  <label className="field">
                    <span>Effort</span>
                    <EffortSelect
                      provider={id}
                      value={String(agent.effort || '')}
                      onChange={(value) => field('effort', value)}
                    />
                  </label>
                  <label className="field agent-enabled">
                    <span>Enabled</span>
                    <input
                      type="checkbox"
                      checked={agent.enabled !== false}
                      onChange={(e) => field('enabled', e.target.checked)}
                      aria-label={`Enable ${providerName(id)} for routing`}
                    />
                  </label>
                </article>
              );
            })}
          </section>
          <section className="surface">
            <h2>
              Specialist routing <small>Defaults for new tasks</small>
            </h2>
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
            <h2>Preferences</h2>
            <AppearanceSettings />
            <NotificationSettings />
          </section>
          <section className="surface">
            <h2>Execution</h2>
            {(
              [
                ['concurrency', 'Concurrent tasks', 1, 8, 'How many tasks run at once.'],
                [
                  'timeoutMinutes',
                  'Stage budget (minutes)',
                  1,
                  240,
                  'A stage pauses when its time runs out.',
                ],
                [
                  'maxRepairRounds',
                  'Automatic repair rounds',
                  1,
                  10,
                  'How often a failed check is repaired before Relay asks you.',
                ],
                [
                  'maxRecoveryAttempts',
                  'Blocker recovery attempts',
                  0,
                  5,
                  'How often agents try to clear a blocker before Relay asks you.',
                ],
              ] as const
            ).map(([key, label, min, max, hint]) => (
              <Setting label={label} hint={hint} key={key}>
                <input
                  type="number"
                  aria-label={label}
                  min={min}
                  max={max}
                  value={Number(config[key] ?? min)}
                  onChange={(e) => update(key, Number(e.target.value))}
                />
              </Setting>
            ))}
          </section>
          <section className="surface">
            <h2>Relay agent</h2>
            <Setting label="Agent" hint="Answers in Relay chats.">
              <Select
                label="Default Relay agent"
                value={relayProvider}
                options={providers.map((value) => ({
                  value,
                  label: providerName(value),
                  icon: <ProviderIcon provider={value} size={18} />,
                }))}
                onChange={(provider) =>
                  update('workspaceAgent', { ...relayAgent, provider, model: '', effort: '' })
                }
              />
            </Setting>
            <Setting label="Model">
              <ModelSelect
                sharedCatalog={catalog}
                provider={relayProvider}
                value={String(relayAgent?.model || '')}
                onChange={(model) => update('workspaceAgent', { ...relayAgent, model })}
              />
            </Setting>
            <Setting label="Effort">
              <EffortSelect
                provider={relayProvider}
                value={String(relayAgent?.effort || '')}
                onChange={(effort) => update('workspaceAgent', { ...relayAgent, effort })}
              />
            </Setting>
            {Object.entries(asObject(relayAgent?.permissions) || {}).map(([key, value]) => {
              const label =
                permissionLabels[key]?.[0] || key.replace(/([A-Z])/g, ' $1').toLowerCase();
              return (
                <Setting label={label} hint={permissionLabels[key]?.[1]} key={key}>
                  <input
                    type="checkbox"
                    aria-label={label}
                    checked={value === true}
                    onChange={(e) =>
                      update('workspaceAgent', {
                        ...relayAgent,
                        permissions: {
                          ...asObject(relayAgent?.permissions),
                          [key]: e.target.checked,
                        },
                      })
                    }
                  />
                </Setting>
              );
            })}
            <Setting
              wide
              label="Also ask before"
              hint={
                <>
                  One command prefix or MCP tool pattern per line; start it with ! to block it.
                  Operator chats already ask before pushing, posting, other HTTP writes, deleting or
                  discarding work, and commands Relay cannot read. They never merge or force-push.
                </>
              }
            >
              <textarea
                rows={3}
                aria-label="Also ask before"
                spellCheck={false}
                placeholder={'deploytool ship\nmcp__chat__send_*\n!dangerous-tool wipe'}
                value={(Array.isArray(relayAgent?.confirmCommands)
                  ? (relayAgent.confirmCommands as unknown[])
                  : []
                )
                  .map(String)
                  .join('\n')}
                onChange={(e) =>
                  update('workspaceAgent', {
                    ...relayAgent,
                    confirmCommands: e.target.value.split('\n').slice(0, 100),
                  })
                }
              />
            </Setting>
            <Setting
              plain
              wide
              label="Trusted commands"
              hint="A program Relay does not know and its subcommand, saved until you remove it. Relay still asks when one would send, publish or delete something, or uses a login."
            >
              <TrustedCommands />
            </Setting>
            <Setting
              plain
              wide
              label="Allowed for now"
              hint="Answers that let the same kind of local step run without asking. Pushes, posts, approvals and deleting your work always ask."
            >
              <RememberedPermissions />
            </Setting>
          </section>
          <ConnectAgent />
          <section className="surface">
            <h2>Setup</h2>
            <SetupList />
          </section>
          <section className="surface">
            <h2>Updates and data</h2>
            <UpdateSettings />
            <Setting plain label="Storage" hint="Free space, warnings and what each task holds.">
              <a className="button-link" href="#storage">
                Manage storage
              </a>
            </Setting>
            <StateTransfer />
          </section>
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
        className="icon-button"
        aria-label="Refresh available models"
        title={mutation.error || entry?.error || catalog.error || 'Refresh available models'}
        disabled={mutation.busy}
        onClick={() => void mutation.run('/api/models/discover', { force: true }).catch(() => {})}
      >
        <Icon name="refresh" size={14} />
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
    <>
      <Setting
        plain
        label="Backup"
        hint="Tasks, activity, chats, memory, skills and images. Worktrees and build files stay on disk."
      >
        <button type="button" disabled={busy || !bootstrap} onClick={() => void download()}>
          {busy ? 'Preparing…' : 'Export state'}
        </button>
      </Setting>
      <details>
        <summary>Import a backup into another instance</summary>
        <p className="form-note">
          Run Relay with{' '}
          <code>--import-state relay-state.tar.gz --data-dir /path/to/new-state</code>. The
          destination must not exist. Imported tasks are read-only; create a fresh draft to run one
          again. Turn agents on in the new instance before using them.
        </p>
      </details>
      {error && <Notice>{error}</Notice>}
    </>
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
      hidden={sections.length < 4}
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
