import { useState } from 'react';
import { Markdown } from './Markdown';
import { optionLead, tradeoffPoints } from './task-data';

type Option = { id: string; title: string; description: string; tradeoffs: string };

// A long agent summary shows its opening lines; the rest opens on request.
export function ClampedText({ text }: { text: string }) {
  const [open, setOpen] = useState(false);
  const long = text.length > 320;
  return (
    <div className="clamped-text">
      <p className={long && !open ? 'clamped' : ''}>{text}</p>
      {long && (
        <button
          type="button"
          className="text-button"
          aria-expanded={open}
          onClick={() => setOpen(!open)}
        >
          {open ? 'Show less' : 'Show more'}
        </button>
      )}
    </div>
  );
}

// One layout for every choice an agent hands back. The recommended option leads. The chosen one
// shows why it is recommended and its tradeoffs; the others fold to their idea, so every option and
// the buttons fit on screen. With nothing chosen yet, all of them show their tradeoffs.
export function DecisionOptions({
  name,
  options,
  selected,
  onSelect,
  recommendedId = '',
  reason = '',
}: {
  name: string;
  options: Option[];
  selected: string;
  onSelect?: (id: string) => void;
  recommendedId?: string;
  reason?: string;
}) {
  const [open, setOpen] = useState<Record<string, boolean>>({});
  const ordered = [...options].sort(
    (a, b) => Number(b.id === recommendedId) - Number(a.id === recommendedId),
  );
  return (
    <div className="plan-options">
      {ordered.map((option) => {
        const { lead, rest } = optionLead(option.description);
        const points = tradeoffPoints(option.tradeoffs);
        const shown = !!open[option.id];
        const folded = !shown && !!selected && selected !== option.id;
        const more = folded || !!rest || lead.length > 360;
        return (
          <article
            key={option.id}
            className={
              onSelect ? (selected === option.id ? 'selectable selected' : 'selectable') : ''
            }
            onClick={() => onSelect?.(option.id)}
          >
            <h3>
              {onSelect && (
                <input
                  type="radio"
                  name={name}
                  aria-label={`Select ${option.title}`}
                  checked={selected === option.id}
                  onChange={() => onSelect(option.id)}
                />
              )}
              <span>
                {option.title} {option.id === recommendedId && <small>Recommended</small>}
              </span>
              {(more || shown) && (
                <button
                  type="button"
                  className="text-button"
                  aria-expanded={shown}
                  aria-label={`${shown ? 'Hide' : 'Show'} details of ${option.title}`}
                  onClick={(event) => {
                    event.stopPropagation();
                    setOpen({ ...open, [option.id]: !shown });
                  }}
                >
                  {shown ? 'Hide details' : 'Show details'}
                </button>
              )}
            </h3>
            {(lead || shown) && (
              <div className={shown ? 'option-lead' : 'option-lead clamped'}>
                <Markdown text={shown ? option.description : lead} />
              </div>
            )}
            {!folded && option.id === recommendedId && reason && (
              <div className="option-note">
                <h4>Why this one</h4>
                <Markdown text={reason} />
              </div>
            )}
            {!folded && (
              <div className="option-note">
                <h4>Tradeoffs</h4>
                {points ? (
                  <ul className="tradeoff-points">
                    {points.map((point, index) => (
                      <li key={index} className={point.kind}>
                        <span aria-hidden="true">{point.kind === 'pro' ? '+' : '−'}</span>
                        <span className="sr-only">{point.kind === 'pro' ? 'Pro: ' : 'Con: '}</span>
                        <Markdown text={point.text} />
                      </li>
                    ))}
                  </ul>
                ) : (
                  <Markdown text={option.tradeoffs} />
                )}
              </div>
            )}
          </article>
        );
      })}
    </div>
  );
}
