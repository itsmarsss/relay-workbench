import { useEffect, useRef, useState } from 'react';
import { newDeck, parseDeck, type Deck } from './deck';

const storageKey = 'relay-react-deck-v1';

function readDeck(active?: string | null) {
  try {
    const saved = localStorage.getItem(storageKey);
    if (!saved) return null;
    const next = parseDeck(saved);
    if (active && next.tabs.some((tab) => tab.id === active)) next.active = active;
    return next;
  } catch {
    return null;
  }
}

function initialDeck() {
  const requested =
    typeof location === 'undefined'
      ? null
      : new URLSearchParams(location.hash.split('?')[1]).get('tab');
  return readDeck(requested) || newDeck();
}

// Layouts are shared by windows. Each window keeps its own current workspace.
// Only local changes write to storage, so incoming changes never echo back.
export function useDeck() {
  const [deck, setDeck] = useState(initialDeck);
  const current = useRef(deck);
  const unsaved = useRef(false);
  function save(next: Deck) {
    try {
      localStorage.setItem(storageKey, JSON.stringify(next));
      unsaved.current = false;
    } catch {
      // Keep editing the local copy until a subsequent change can save it.
      unsaved.current = true;
    }
  }
  function apply(next: Deck) {
    current.current = next;
    setDeck(next);
  }
  function update(change: (latest: Deck) => Deck) {
    // Another window may have edited the layout before its event arrived.
    const latest = unsaved.current
      ? current.current
      : readDeck(current.current.active) || current.current;
    const next = change(latest);
    if (next !== latest) save(next);
    apply(next);
  }
  useEffect(() => {
    function sync(event?: StorageEvent) {
      if (unsaved.current || (event && event.key !== storageKey)) return;
      const latest = readDeck(current.current.active);
      if (latest) apply(latest);
      else if (!event) save(current.current);
    }
    window.addEventListener('storage', sync);
    sync();
    return () => window.removeEventListener('storage', sync);
  }, []);
  return [deck, update, unsaved.current] as const;
}
