import { useEffect, useState } from 'react';
import { Modal } from './Modal';
import { Markdown } from './Markdown';
import { Icon } from './UI';
import { useResource, useMutation, Notice } from './Session';
import './notebook.css';

type Page = {
  revision: number;
  markdown: string;
  links: string[];
  suggestedLinks: string[];
  readOnly?: boolean;
  needsReview?: boolean;
};
type Mail = { id: string; from: string; message: string; at: string };
type Scope = { address: string; name: string };
function urlFor(value: string) {
  try {
    const url = new URL(value);
    if (['http:', 'https:'].includes(url.protocol) && !url.username && !url.password) return url;
  } catch {}
  return null;
}

export function Notebook({ scope, onClose }: { scope: Scope; onClose: () => void }) {
  const path = '/api/notebook?address=' + encodeURIComponent(scope.address);
  const data = useResource<Page>(path),
    mail = useResource<Mail[]>('/api/agent-mail?address=' + encodeURIComponent(scope.address)),
    mutation = useMutation();
  const [draft, setDraft] = useState<Page | null>(null),
    [pin, setPin] = useState(''),
    [preview, setPreview] = useState(false),
    [error, setError] = useState(''),
    [discard, setDiscard] = useState(false);
  const page = draft || data.data;
  const changed = !!draft && data.data && draft.revision !== data.data.revision;
  const dirty = !!draft || !!pin.trim();
  useEffect(() => {
    if (!dirty) return;
    const protect = (event: BeforeUnloadEvent) => {
      event.preventDefault();
      event.returnValue = true;
    };
    window.addEventListener('beforeunload', protect);
    return () => window.removeEventListener('beforeunload', protect);
  }, [dirty]);
  function close() {
    if (mutation.busy) return;
    if (dirty) {
      setDiscard(true);
      return;
    }
    onClose();
  }
  function update(fields: Partial<Page>) {
    if (!page || page.readOnly) return;
    setDraft({ ...page, ...fields });
    setDiscard(false);
    setError('');
    mutation.clearError();
  }
  function add(url: string) {
    if (!page) return;
    const raw = url.trim();
    const safe = urlFor(raw);
    if (!safe) {
      setError('Use an HTTP or HTTPS link without login details.');
      return;
    }
    if (page.links.some((l) => urlFor(l)?.href === safe.href)) {
      setError('Already pinned.');
      return;
    }
    if (page.links.length >= 64) {
      setError('Unpin a link before adding more.');
      return;
    }
    update({ links: [...page.links, raw] });
    if (pin.trim() === raw) setPin('');
  }
  async function save() {
    if (!page || mutation.busy || changed || page.readOnly) return;
    if (pin.trim()) {
      setError('Pin the link or clear the link field before saving.');
      return;
    }
    try {
      const { revision, markdown, links } = page;
      await mutation.run(path, { revision, markdown, links }, 'PUT');
      onClose();
    } catch {
      void data.refresh();
    }
  }
  const suggested = page?.suggestedLinks?.filter((s) => !page.links.includes(s)) || [];
  function linkRow(link: string, pinned: boolean) {
    const url = urlFor(link);
    if (!url) return null;
    return (
      <div key={link} className="notebook-url">
        <a href={url.href} target="_blank" rel="noreferrer noopener" title={link}>
          <strong>{url.host}</strong>
          <span>{url.pathname + url.search + url.hash}</span>
        </a>
        {!page?.readOnly && (
          <button
            type="button"
            className="text-button"
            onClick={() =>
              pinned ? update({ links: page?.links.filter((u) => u !== link) }) : add(link)
            }
          >
            {pinned ? 'Unpin' : 'Pin'}
          </button>
        )}
      </div>
    );
  }
  return (
    <Modal
      title={'Notes and links · ' + scope.name}
      className="notebook-modal"
      onClose={close}
      footer={
        discard ? (
          <>
            <span>Discard unsaved edits?</span>
            <button type="button" onClick={() => setDiscard(false)}>
              Keep editing
            </button>
            <button type="button" onClick={onClose}>
              Discard edits
            </button>
          </>
        ) : (
          <>
            <button type="button" disabled={mutation.busy} onClick={close}>
              {dirty ? 'Cancel' : 'Close'}
            </button>
            {!page?.readOnly && (
              <button
                className="primary"
                type="button"
                disabled={!page || (!dirty && !page?.needsReview) || !!changed || mutation.busy}
                onClick={() => void save()}
              >
                {mutation.busy ? 'Saving…' : page?.needsReview ? 'Review and save' : 'Save notes'}
              </button>
            )}
          </>
        )
      }
    >
      {page ? (
        <>
          <p className="muted">
            {page.readOnly
              ? 'This notebook is read-only.'
              : page.needsReview
                ? 'Review imported notes before sharing them with agents.'
                : 'You and this agent can edit these notes. Saved notes and pinned links provide context for future turns.'}
          </p>
          {changed && data.data && (
            <div className="notebook-conflict" role="alert">
              Another edit was saved. Compare it with your draft before saving.
              <details>
                <summary>Show saved version</summary>
                <pre>{data.data.markdown}</pre>
                {data.data.links.join(' · ')}
              </details>
              <button onClick={() => setDraft(null)}>Use saved version</button>
              <button onClick={() => update({ revision: data.data!.revision })}>
                Keep my version for review
              </button>
            </div>
          )}
          <div className="notebook-grid">
            <section>
              <div className="section-heading">
                <h3>Markdown notes</h3>
                {!page.readOnly && (
                  <button
                    type="button"
                    className="text-button"
                    onClick={() => setPreview(!preview)}
                  >
                    {preview ? 'Edit' : 'Preview'}
                  </button>
                )}
              </div>
              {preview || page.readOnly ? (
                <div className="notebook-preview">
                  <Markdown text={page.markdown || 'No notes yet.'} breaks parentHeading={3} />
                </div>
              ) : (
                <textarea
                  aria-label="Markdown notes"
                  placeholder="Decisions, constraints, open questions…"
                  value={page.markdown}
                  disabled={mutation.busy}
                  onKeyDown={(e) => {
                    if (e.key === 's' && (e.metaKey || e.ctrlKey)) {
                      e.preventDefault();
                      if (dirty) void save();
                    }
                  }}
                  onChange={(e) => update({ markdown: e.target.value })}
                />
              )}
            </section>
            <section>
              <div className="section-heading">
                <h3>Quick links</h3>
                <small>{page.links.length} pinned</small>
              </div>
              {!page.readOnly && (
                <div className="notebook-pin">
                  <input
                    aria-label="Link to pin"
                    placeholder="Paste a link"
                    value={pin}
                    onChange={(e) => {
                      setPin(e.target.value);
                      setError('');
                    }}
                    onKeyDown={(e) => {
                      if (e.key === 'Enter') {
                        e.preventDefault();
                        add(pin);
                      }
                    }}
                  />
                  <button type="button" disabled={!pin.trim()} onClick={() => add(pin)}>
                    Pin link
                  </button>
                </div>
              )}
              {page.links.map((link) => linkRow(link, true))}
              {suggested.length > 0 ? (
                <>
                  <h4>Recently mentioned</h4>
                  {suggested.map((link) => linkRow(link, false))}
                </>
              ) : (
                !page.links.length && (
                  <p className="muted">Links mentioned in saved context appear here.</p>
                )
              )}
            </section>
          </div>
          {Array.isArray(mail.data) && !!mail.data.length && (
            <details className="notebook-inbox">
              <summary>Agent messages · {mail.data.length}</summary>
              {[...mail.data].reverse().map((m) => (
                <article key={m.id}>
                  <small>
                    {m.from} · {new Date(m.at).toLocaleString()}
                  </small>
                  <p>{m.message}</p>
                </article>
              ))}
            </details>
          )}
        </>
      ) : (
        !data.error && <p role="status">Loading notes…</p>
      )}
      {(data.error || error || mutation.error) && (
        <Notice>{data.error || error || mutation.error}</Notice>
      )}
    </Modal>
  );
}

export function NotebookButton({
  address = 'relay',
  name = 'Relay',
  compact = false,
}: {
  address?: string;
  name?: string;
  compact?: boolean;
}) {
  const [open, setOpen] = useState(false);
  const label = name + ' notes and links';
  return (
    <>
      <button
        type="button"
        aria-label={label}
        title={label}
        onClick={() => setOpen(true)}
        className={compact ? 'icon-button notebook-button' : 'notebook-button'}
      >
        <Icon name="memory" size={16} />
        {!compact && 'Notes'}
      </button>
      {open && <Notebook key={address} scope={{ address, name }} onClose={() => setOpen(false)} />}
    </>
  );
}
