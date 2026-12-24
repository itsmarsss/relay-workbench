import { useState } from 'react';
import { Icon, Setting } from './UI';
import { Notice, useMutation } from './Session';
import { RepositorySetup } from './RepositorySetup';
import type { RelayConfig, RepositoryProfile } from './types';
type Discovered = { path: string; name: string; configuredId?: string };
type DiscoveryReport = {
  repositories: Discovered[];
  roots: string[];
  warnings: string[];
  truncated: boolean;
};
// The end of a long path is what tells repositories apart; the full path is on hover.
function shortPath(path: string) {
  const parts = path.split('/').filter(Boolean);
  return parts.length > 3 ? '…/' + parts.slice(-3).join('/') : path;
}
// How tasks use a repository, in one line.
function repositoryFacts(repo: RepositoryProfile) {
  return [
    {
      worktree: 'New worktree per task',
      managed: 'Managed task worktree',
      attach: 'Attached checkout',
    }[repo.strategy],
    repo.verificationMode === 'agent'
      ? 'agent discovers checks'
      : `${repo.checks.length} required ${repo.checks.length === 1 ? 'check' : 'checks'}`,
    repo.setup.length &&
      `${repo.setup.length} setup ${repo.setup.length === 1 ? 'command' : 'commands'}`,
    repo.cwd && repo.cwd !== '.' && `works in ${repo.cwd}`,
  ]
    .filter(Boolean)
    .join(' · ');
}
type Added = { repository: RepositoryProfile; existing?: boolean; detected?: string[] };
export function RepositoriesPage({
  config,
  onEdit,
  onAdd,
  onChanged,
}: {
  config: RelayConfig;
  onEdit: (profile: RepositoryProfile) => void;
  onAdd: (profile?: RepositoryProfile) => void;
  onChanged: () => void;
}) {
  const [root, setRoot] = useState(''),
    [report, setReport] = useState<DiscoveryReport | null>(null),
    [url, setUrl] = useState(''),
    [folder, setFolder] = useState(''),
    [added, setAdded] = useState<Added | null>(null),
    [adding, setAdding] = useState(''),
    [settingUp, setSettingUp] = useState<RepositoryProfile | null>(null);
  const mutation = useMutation(),
    quick = useMutation();
  // One click: Relay saves a profile from what it detects; editing it is optional.
  async function addNow(path: string) {
    setAdding(path);
    try {
      setAdded(await quick.run<Added>('/api/repositories/add', { path }));
      onChanged();
    } catch {
    } finally {
      setAdding('');
    }
  }
  async function clone() {
    try {
      setAdded(
        await quick.run<Added>('/api/repositories/clone', {
          url: url.trim(),
          ...(folder.trim() ? { directory: folder.trim() } : {}),
        }),
      );
      setUrl('');
      onChanged();
    } catch {}
  }
  function scan(common = false) {
    void mutation
      .run<DiscoveryReport>('/api/repositories/discover', {
        details: true,
        ...(!common && root.trim() ? { roots: [root.trim()] } : {}),
      })
      .then(setReport)
      .catch(() => {});
  }
  return (
    <section className="repositories-page">
      <div className="page-title">
        <div>
          <h1>Repositories</h1>
          <p>
            {config.repositories.length} connected. Tasks work in their own copy of a repository.
          </p>
        </div>
        <button className="primary" onClick={() => onAdd()}>
          <Icon name="plus" size={16} />
          Add repository
        </button>
      </div>
      {config.repositories.length ? (
        <div className="quiet-list repository-list">
          {config.repositories.map((repo) => (
            <article className="quiet-row repository-card" key={repo.id}>
              <Icon name="repository" size={16} />
              <div className="quiet-copy">
                <h2>
                  {repo.name} <code title={repo.path}>{shortPath(repo.path)}</code>
                </h2>
                <small className="overview-facts">{repositoryFacts(repo)}</small>
              </div>
              <span className="repository-card-actions">
                <button className="text-button" onClick={() => setSettingUp(repo)}>
                  Set up with an agent
                </button>
                <button aria-label={`Edit ${repo.name}`} onClick={() => onEdit(repo)}>
                  Edit
                </button>
              </span>
            </article>
          ))}
        </div>
      ) : (
        <div className="empty-state">
          <h2>Connect your first repository</h2>
          <p>
            Paste a repository URL below, or find a checkout already on this machine. Relay works
            out its name, install step and checks.
          </p>
        </div>
      )}
      <section className="surface repository-add" aria-label="Find or clone a repository">
        <h2>Find or clone a repository</h2>
        <form
          onSubmit={(event) => {
            event.preventDefault();
            void clone();
          }}
        >
          <Setting
            plain
            wide
            label={<label htmlFor="repository-clone-url">Clone from a URL</label>}
            hint="Uses your own Git login."
          >
            <input
              id="repository-clone-url"
              required
              value={url}
              onChange={(event) => setUrl(event.target.value)}
              placeholder="https://github.com/owner/repo"
              autoComplete="off"
              spellCheck={false}
            />
            <button disabled={quick.busy || !url.trim()}>
              {quick.busy && !adding ? 'Cloning…' : 'Clone and add'}
            </button>
          </Setting>
          {(url.trim() || folder) && (
            <Setting wide label="Clone into" hint="An absolute folder path.">
              <input
                aria-label="Folder to clone into"
                value={folder}
                onChange={(event) => setFolder(event.target.value)}
                placeholder="~/relay-repositories"
              />
            </Setting>
          )}
        </form>
        <form
          onSubmit={(event) => {
            event.preventDefault();
            scan();
          }}
        >
          <Setting
            plain
            wide
            label={<label htmlFor="repository-search-folder">Search folder</label>}
            hint="Lists Git checkouts up to four folders deep, for you to choose from."
          >
            <input
              id="repository-search-folder"
              required
              value={root}
              onChange={(event) => setRoot(event.target.value)}
              placeholder="Absolute folder path"
            />
            <button disabled={mutation.busy}>Scan folder</button>
            <button
              type="button"
              className="text-button"
              disabled={mutation.busy}
              onClick={() => scan(true)}
            >
              {mutation.busy ? 'Scanning…' : 'Scan common folders'}
            </button>
          </Setting>
        </form>
        {quick.error && <Notice>{quick.error}</Notice>}
        {added && (
          <p role="status" className="repository-added">
            <strong>{added.repository.name}</strong>{' '}
            {added.existing ? 'was already added.' : 'is ready.'}{' '}
            {!!added.detected?.length && `Install step: ${added.detected.join(', ')}. `}
            <button
              type="button"
              className="text-button"
              onClick={() => setSettingUp(added.repository)}
            >
              Set up with an agent
            </button>{' '}
            <button type="button" className="text-button" onClick={() => onEdit(added.repository)}>
              Edit settings
            </button>
          </p>
        )}
        {mutation.error && <Notice>{mutation.error}</Notice>}
        <div aria-live="polite">
          {mutation.busy ? (
            <p role="status" className="form-note">
              Looking for Git checkouts…
            </p>
          ) : report ? (
            <>
              {report.repositories.length ? (
                <ul className="discovered-repositories">
                  {report.repositories.map((repo) => {
                    const configured = config.repositories.some(
                      (item) => item.path === repo.path || item.id === repo.configuredId,
                    );
                    return (
                      <li key={repo.path}>
                        <Icon name="repository" size={18} />
                        <div>
                          <strong>{repo.name}</strong>
                          <code>{repo.path}</code>
                        </div>
                        {configured ? (
                          <span className="discovery-added">Added</span>
                        ) : (
                          <button disabled={quick.busy} onClick={() => void addNow(repo.path)}>
                            {adding === repo.path ? 'Adding…' : 'Add'}
                          </button>
                        )}
                      </li>
                    );
                  })}
                </ul>
              ) : (
                <p>No Git checkouts found. Try a specific parent folder.</p>
              )}
              {report.truncated && (
                <p className="form-note">Scan limit reached. Try a narrower folder.</p>
              )}
              {report.warnings.map((warning, index) => (
                <p className="form-note" key={index}>
                  {warning}
                </p>
              ))}
              <details className="discovery-scope">
                <summary>Scanned folders ({report.roots.length})</summary>
                <ul>
                  {report.roots.map((path) => (
                    <li key={path}>
                      <code>{path}</code>
                    </li>
                  ))}
                </ul>
              </details>
            </>
          ) : null}
        </div>
      </section>
      {settingUp && (
        <RepositorySetup
          repositoryId={settingUp.id}
          name={settingUp.name}
          onClose={() => setSettingUp(null)}
          onSaved={onChanged}
        />
      )}
    </section>
  );
}
