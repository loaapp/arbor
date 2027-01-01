/*
 * An atom: the console's visual edition choice — Ninsei Corporate ('corporate',
 * executive anodized carbon-slate) or Ninsei Raw ('ninsei', street-neon blade
 * telemetry) — rendered as a two-option Segmented beside ThemeSwitch in the
 * rail's foot.
 *
 * Kept in localStorage under arbor.edition (absent, invalid or unreadable is
 * 'corporate') and applied to <html> as data-edition; roots that carry their
 * own data-edition (Console and KitPage) read useEdition() and sync ?v=.
 */
import { useSyncExternalStore } from 'react';
import { Segmented } from './Field';
import s from './EditionSwitch.module.css';

export type Edition = 'corporate' | 'ninsei';

export interface EditionOption {
  value: Edition;
  label: string;
  name: string;
  title: string;
}

export const EDITION_KEY = 'arbor.edition';
export const EDITION_QUERY = 'v';
export const DEFAULT_EDITION: Edition = 'corporate';

export const EDITIONS: readonly EditionOption[] = [
  { value: 'corporate', label: 'Corp', name: 'Ninsei Corporate', title: 'Ninsei Corporate' },
  { value: 'ninsei', label: 'Ninsei', name: 'Ninsei Raw', title: 'Ninsei Raw' },
];

const OPTIONS = EDITIONS.map(({ value, label, title }) => ({ value, label, title }));

export function isEdition(v: unknown): v is Edition {
  return v === 'corporate' || v === 'ninsei';
}

const listeners = new Set<() => void>();
const choiceListeners = new Set<(e: Edition) => void>();
let memoryChoice: Edition = DEFAULT_EDITION;

/** The stored edition; corporate when absent, invalid or storage refuses. */
export function readEdition(): Edition {
  try {
    const v = window.localStorage.getItem(EDITION_KEY);
    return isEdition(v) ? v : DEFAULT_EDITION;
  } catch {
    return memoryChoice;
  }
}

/** Sets data-edition on <html> from the choice. */
export function applyEdition(e: Edition = readEdition()): void {
  document.documentElement.setAttribute('data-edition', e);
}

/** Records and applies an edition, and tells every reader. */
export function setEdition(e: Edition): void {
  memoryChoice = e;
  try { window.localStorage.setItem(EDITION_KEY, e); } catch { /* memoryChoice holds for this page */ }
  applyEdition(e);
  listeners.forEach((l) => l());
}

/** Records an interactive user choice and notifies URL listeners (Console / KitPage). */
export function chooseEdition(e: Edition): void {
  setEdition(e);
  choiceListeners.forEach((fn) => fn(e));
}

export function onEditionChoice(fn: (e: Edition) => void): () => void {
  choiceListeners.add(fn);
  return () => { choiceListeners.delete(fn); };
}

function subscribe(l: () => void): () => void {
  listeners.add(l);
  return () => { listeners.delete(l); };
}

/** The current edition and its interactive setter. */
export function useEdition(): [Edition, (e: Edition) => void] {
  return [useSyncExternalStore(subscribe, readEdition, () => DEFAULT_EDITION), chooseEdition];
}

export function EditionSwitch() {
  const [value, choose] = useEdition();
  return (
    <div className={s.switch}>
      <Segmented size="sm" label="Design edition" options={OPTIONS} value={value} onChange={(v) => choose(v as Edition)} />
    </div>
  );
}

/** For tests: reset the fallback choice when localStorage is unavailable. */
export function resetEditionForTests(): void {
  memoryChoice = DEFAULT_EDITION;
}
