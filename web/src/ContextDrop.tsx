import { useEffect, useRef, useState } from 'react';
import {
  contextLabels,
  contextSuggestions,
  mergeFormFill,
  readContextFiles,
  sourceError,
  type ContextFields,
  type ContextKind,
} from './context-fill';
import { fillWithAgent } from './agent-fill';
import { Icon, providerName } from './Icons';
import { Modal } from './Modal';
import { useSession } from './Session';
import { asObject } from './task-data';
import './context-drop.css';

export function ContextDrop({
  kind,
  current,
  onFill,
  disabled = false,
  subject = kind,
}: {
  kind: ContextKind;
  current: ContextFields;
  onFill: (fields: ContextFields) => void;
  disabled?: boolean;
  subject?: string;
}) {
  const { bootstrap } = useSession();
  const providerID = String(asObject(bootstrap?.config.workspaceAgent)?.provider || 'claude');
  const provider = providerName(providerID);
  const agentDisabled =
    asObject(asObject(bootstrap?.config.harnesses)?.[providerID])?.enabled === false;
  const [focused, setFocused] = useState(false);
  const [original, setOriginal] = useState('');
  const [preview, setPreview] = useState<ContextFields | null>(null);
  const request = useRef<AbortController | null>(null);
  const streamed = useRef<HTMLDListElement>(null);
  useEffect(() => {
    streamed.current?.lastElementChild?.scrollIntoView({ block: 'nearest' });
  }, [preview]);
  const latest = useRef({ current, onFill, disabled });
  useEffect(() => {
    latest.current = { current, onFill, disabled };
  });
  useEffect(() => () => request.current?.abort(), []);
  const [source, setSource] = useState('');
  const [reading, setReading] = useState(false);
  const [hover, setHover] = useState(false);
  const [notice, setNotice] = useState('');
  const [failure, setFailure] = useState('');
  const input = useRef<HTMLInputElement>(null);
  const start = useRef<HTMLButtonElement>(null);
  const opened = useRef(false);
  useEffect(() => {
    if (opened.current && !focused) start.current?.focus({ preventScroll: true });
    opened.current = focused;
  }, [focused]);
  const editor = useRef<HTMLTextAreaElement>(null);
  const { fields, error } = focused
    ? { fields: {}, error: sourceError(source) }
    : contextSuggestions(kind, source, current);
  const labels = Object.keys(fields).map((key) => contextLabels[key as keyof ContextFields]);
  const pending = !!source.trim();
  const locked = disabled || reading || !!preview;
  const ready = !!bootstrap?.token && !agentDisabled && !locked && pending && !error;

  useEffect(() => {
    editor.current?.setCustomValidity(
      focused
        ? ''
        : reading
          ? 'Wait for the files to load.'
          : pending
            ? 'Fill the empty fields or clear this context before continuing.'
            : '',
    );
  }, [pending, reading, focused]);

  function change(text: string) {
    setNotice('');
    setFailure('');
    setSource(text);
  }
  async function addFiles(files: File[]) {
    if (!files.length || locked) return;
    setReading(true);
    setNotice('');
    try {
      const incoming = await readContextFiles(files);
      const combined = [source.trimEnd(), incoming].filter(Boolean).join('\n\n');
      const problem = sourceError(combined);
      if (problem) throw new Error(problem);
      change(combined);
    } catch (e) {
      setFailure(e instanceof Error ? e.message : 'Could not read these files.');
    } finally {
      setReading(false);
    }
  }
  function apply() {
    if (locked || error || !labels.length) return;
    onFill(fields);
    change('');
    setNotice('Review the filled fields before saving.');
  }
  function stop() {
    request.current?.abort();
    request.current = null;
    setPreview(null);
    editor.current?.focus();
  }
  function close() {
    stop();
    setFailure('');
    setFocused(false);
  }
  async function draft() {
    if (!ready || !bootstrap?.token || request.current) return;
    const controller = new AbortController();
    request.current = controller;
    setFailure('');
    setPreview({});
    try {
      const suggestions = await fillWithAgent(
        kind,
        source,
        bootstrap.token,
        controller.signal,
        (next) => {
          if (!controller.signal.aborted) setPreview(next);
        },
      );
      if (controller.signal.aborted) return;
      const { current, onFill, disabled } = latest.current;
      if (disabled) throw new Error('The form is busy. Try again when it is ready.');
      const empty = mergeFormFill(kind, source, current, suggestions);
      if (!Object.keys(empty).length)
        throw new Error('All suggested fields already have values. Your entries are unchanged.');
      onFill(empty);
      setOriginal(source);
      change('');
      setNotice('Review the filled fields before saving.');
      setFocused(false);
    } catch (e) {
      if (!controller.signal.aborted)
        setFailure(e instanceof Error ? e.message : 'Could not fill the form.');
    } finally {
      if (request.current === controller) {
        request.current = null;
        setPreview(null);
      }
    }
  }

  const box = (
    <div
      className="context-drop"
      data-hover={hover}
      onDragOver={(event) => {
        event.preventDefault();
        if (!locked) setHover(true);
      }}
      onDragLeave={(event) => {
        if (!event.currentTarget.contains(event.relatedTarget as Node | null)) setHover(false);
      }}
      onDrop={(event) => {
        event.preventDefault();
        setHover(false);
        if (locked) return;
        const files = Array.from(event.dataTransfer.files);
        if (files.length) {
          void addFiles(files);
          return;
        }
        const text = event.dataTransfer.getData('text/plain');
        const links = event.dataTransfer
          .getData('text/uri-list')
          .split(/\r?\n/)
          .filter((url) => url && !url.startsWith('#') && !text.includes(url));
        const incoming = [text, ...links].filter(Boolean).join('\n');
        if (incoming) change([source.trimEnd(), incoming].filter(Boolean).join('\n\n'));
        else setFailure('Drop text, a link or a .md or .txt file.');
      }}
    >
      <div className="context-source" data-filling={!!preview}>
        <textarea
          ref={editor}
          aria-label="Context to autofill"
          rows={focused ? (preview ? 2 : 7) : pending ? 4 : 1}
          onKeyDown={(event) => {
            if (
              focused &&
              event.key === 'Enter' &&
              (event.ctrlKey || event.metaKey) &&
              !event.nativeEvent.isComposing
            ) {
              event.preventDefault();
              event.stopPropagation();
              void draft();
            }
          }}
          value={source}
          readOnly={locked}
          onChange={(event) => change(event.target.value)}
          placeholder={
            focused
              ? 'Paste a conversation, rough notes, links or a ticket. Include any constraints you want to keep.'
              : 'Paste notes, links or files'
          }
          onPaste={(event) => {
            if (event.clipboardData.files.length) {
              event.preventDefault();
              void addFiles(Array.from(event.clipboardData.files));
            }
          }}
        />
        <input
          ref={input}
          aria-label="Choose context files"
          type="file"
          hidden
          multiple
          accept=".md,.txt"
          disabled={locked}
          onChange={(event) => {
            void addFiles(Array.from(event.currentTarget.files || []));
            event.currentTarget.value = '';
          }}
        />
        <button type="button" disabled={locked} onClick={() => input.current?.click()}>
          Add files
        </button>
        {focused ? (
          <span className="context-hint">.md or .txt · 256 KiB total</span>
        ) : (
          <button
            type="button"
            disabled={locked}
            ref={start}
            className="context-ai-start"
            onClick={() => {
              setFocused(true);
              setFailure('');
              setNotice('');
            }}
          >
            <Icon name="bolt" size={14} />
            Start with AI
          </button>
        )}
      </div>
      {!focused && pending && (
        <div className="context-actions">
          <span>
            {labels.length
              ? 'Fill only empty fields · ' + labels.join(', ')
              : 'No empty fields match this context.'}
          </span>
          <button type="button" disabled={locked} onClick={() => change('')}>
            Clear
          </button>
          <button type="button" disabled={locked || !!error || !labels.length} onClick={apply}>
            Fill empty fields
          </button>
        </div>
      )}
      {(failure || error) && (
        <small role="alert" className="error">
          {failure || error}
        </small>
      )}
      {(notice || reading) && (
        <small role="status">{reading ? 'Reading local files…' : notice}</small>
      )}
      {original && !focused && (
        <details className="context-original">
          <summary>Original input</summary>
          <div tabIndex={0}>{original}</div>
        </details>
      )}
    </div>
  );
  if (!focused) return box;
  return (
    <Modal
      title={'Draft a ' + subject + ' with AI'}
      className="context-modal"
      onClose={close}
      onSubmit={() => void draft()}
      footer={
        <>
          {!preview && (
            <span className="context-shortcut" aria-hidden="true">
              ⌘ / Ctrl + Enter
            </span>
          )}
          <button type="button" onClick={close}>
            Back to form
          </button>
          {preview ? (
            <button type="button" key="stop" onClick={stop}>
              Stop filling
            </button>
          ) : (
            <button
              type="submit"
              key="fill"
              className="primary"
              aria-keyshortcuts="Control+Enter Meta+Enter"
              disabled={!ready}
            >
              Fill with AI
            </button>
          )}
        </>
      }
    >
      <p className="context-disclosure" hidden={!!preview}>
        {agentDisabled ? (
          <>{provider} is disabled. Enable it in Agents or go back to fill fields locally.</>
        ) : (
          <>Send this text to {provider} to fill empty fields. Review and edit before saving.</>
        )}
      </p>
      {box}
      {preview && (
        <section className="context-preview" aria-live="polite">
          <strong role="status">
            {Object.keys(preview).length
              ? 'Filling fields…'
              : provider + ' is reading your context…'}
          </strong>
          <dl ref={streamed}>
            {Object.entries(preview).map(([key, value]) => {
              const field = key as keyof ContextFields;
              return (
                <div key={field}>
                  <dt>{contextLabels[field]}</dt>
                  <dd tabIndex={0}>{current[field]?.trim() ? 'Keeping your entry' : value}</dd>
                </div>
              );
            })}
          </dl>
        </section>
      )}
    </Modal>
  );
}
