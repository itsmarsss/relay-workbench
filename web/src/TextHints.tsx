import { useEffect, useRef } from 'react';

// Use the text already on the page. Accessible names and descriptions stay
// on the controls, including when the pointer preview is dismissed.
export function TextHints() {
  const hint = useRef<HTMLDivElement>(null);
  useEffect(() => {
    const box = hint.current!;
    let target: HTMLElement | null = null;
    let fromKeyboard = false;
    let timer: number | undefined;
    function hide() {
      if (!target) return;
      clearTimeout(timer);
      target = null;
      fromKeyboard = false;
      box.hidden = true;
      box.textContent = '';
    }
    function show() {
      if (!target?.isConnected || !target.getClientRects().length) return hide();
      const clipped =
        target.scrollWidth > target.clientWidth + 1 ||
        target.scrollHeight > target.clientHeight + 1;
      const text = target.dataset.hint || (clipped && target.textContent?.trim());
      if (!text) return;
      box.textContent = text;
      box.hidden = false;
      const edge = target.closest('.sidebar')?.getBoundingClientRect().right;
      const rect = target.getBoundingClientRect();
      const { width, height } = box.getBoundingClientRect();
      const beside = edge !== undefined && edge + 16 + width <= innerWidth;
      const left = beside ? edge + 8 : rect.left;
      const below = rect.bottom + 6;
      const top = beside
        ? rect.top + (rect.height - height) / 2
        : below + height <= innerHeight - 8
          ? below
          : rect.top - height - 6;
      box.style.left = Math.max(8, Math.min(left, innerWidth - width - 8)) + 'px';
      box.style.top = Math.max(8, Math.min(top, innerHeight - height - 8)) + 'px';
    }
    function enter(event: PointerEvent | FocusEvent) {
      const el = event.target;
      if (!(el instanceof Element) || el.closest('dialog')) return;
      const keyboard = event.type === 'focusin';
      if (keyboard && !el.matches(':focus-visible')) return;
      if ('pointerType' in event && event.pointerType === 'touch') return;
      const next =
        el.closest<HTMLElement>('[data-hint],[data-overflow]') ||
        (keyboard ? el.querySelector<HTMLElement>('[data-overflow]') : null);
      if (next === target || (fromKeyboard && !keyboard && !next)) return;
      hide();
      if (!next) return;
      target = next;
      fromKeyboard = keyboard;
      timer = window.setTimeout(show, keyboard ? 150 : 500);
    }
    function leave(event: PointerEvent | FocusEvent) {
      if (fromKeyboard && event.type === 'pointerout') return;
      if (target && event.relatedTarget instanceof Node && target.contains(event.relatedTarget))
        return;
      hide();
    }
    const controller = new AbortController();
    const options = { signal: controller.signal, capture: true };
    document.addEventListener('pointerover', enter, options);
    document.addEventListener('focusin', enter, options);
    document.addEventListener('pointerout', leave, options);
    document.addEventListener('focusout', leave, options);
    window.addEventListener(
      'scroll',
      () => {
        // Tabbing can scroll a focused item into view before its hint appears.
        if (target && !(fromKeyboard && box.hidden)) hide();
      },
      options,
    );
    for (const type of ['resize', 'pointerdown', 'keydown', 'blur', 'popstate', 'hashchange'])
      window.addEventListener(type, hide, options);
    return () => {
      controller.abort();
      hide();
    };
  }, []);
  return <div className="text-hint" aria-hidden="true" ref={hint} hidden />;
}
