import { useEffect, useRef, useState } from 'react';
import {
  contextLabels,
  contextSuggestions,
  readContextFiles,
  sourceError,
  type ContextFields,
  type ContextKind,
} from './context-fill';
import './context-drop.css';

export function ContextDrop({
  kind,
  current,
  onFill,
  disabled = false,
}: {
  kind: ContextKind;
  current: ContextFields;
  onFill: (fields: ContextFields) => void;
  disabled?: boolean;
}) {
  const [source, setSource] = useState('');
  const [reading, setReading] = useState(false);
  const [hover, setHover] = useState(false);
  const [notice, setNotice] = useState('');
  const [failure, setFailure] = useState('');
  const input = useRef<HTMLInputElement>(null);
  const editor = useRef<HTMLTextAreaElement>(null);
  const { fields, error } = contextSuggestions(kind, source, current);
  const labels = Object.keys(fields).map((key) => contextLabels[key as keyof ContextFields]);
  const pending = !!source.trim();
  const locked = disabled || reading;

  useEffect(() => {
    editor.current?.setCustomValidity(
      reading
        ? 'Wait for the files to load.'
        : pending
          ? 'Fill the empty fields or clear this context before continuing.'
          : '',
    );
  }, [pending, reading]);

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
  return (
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
      <div className="context-source">
        <textarea
          ref={editor}
          aria-label="Context to autofill"
          rows={pending ? 4 : 1}
          value={source}
          readOnly={locked}
          onChange={(event) => change(event.target.value)}
          placeholder="Paste notes or links, or drop .md or .txt files"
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
      </div>
      {pending && (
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
    </div>
  );
}
