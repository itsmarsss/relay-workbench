import { createContext, useContext } from 'react';
import { Setting } from './UI';
export type Theme = 'system' | 'light' | 'dark';
export const Appearance = createContext({
  theme: 'system' as Theme,
  setTheme: (_value: Theme) => {},
  shortcuts: true,
  setShortcuts: (_value: boolean) => {},
  lowMotion: false,
  setLowMotion: (_value: boolean) => {},
});
export function AppearanceSettings() {
  const { theme, setTheme, lowMotion, setLowMotion, shortcuts, setShortcuts } =
    useContext(Appearance);
  return (
    <>
      <Setting label={<span id="theme-label">Theme</span>} plain>
        <div className="segmented" role="group" aria-labelledby="theme-label">
          {(['system', 'light', 'dark'] as const).map((value) => (
            <button
              type="button"
              key={value}
              aria-pressed={theme === value}
              onClick={() => setTheme(value)}
            >
              {value[0]!.toUpperCase() + value.slice(1)}
            </button>
          ))}
        </div>
      </Setting>
      <Setting label="Low motion" hint="Turns off animations and transitions.">
        <input
          type="checkbox"
          aria-label="Low motion"
          checked={lowMotion}
          onChange={(event) => setLowMotion(event.target.checked)}
        />
      </Setting>
      <Setting
        label="Single-key shortcuts"
        hint="/ jumps to work, N creates a task, and A or D allows or denies the step shown as waiting. Turn off if you use dictation."
      >
        <input
          type="checkbox"
          aria-label="Single-key shortcuts"
          checked={shortcuts}
          onChange={(event) => setShortcuts(event.target.checked)}
        />
      </Setting>
    </>
  );
}
