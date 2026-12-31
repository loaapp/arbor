// The console's visual edition (?v=corporate|ninsei, localStorage `arbor.edition`),
// keeping both Ninsei Corporate ('corporate', default) and Ninsei Raw ('ninsei').
import { useCallback, useEffect } from 'react';
import {
  DEFAULT_EDITION,
  EDITIONS,
  EDITION_KEY,
  EDITION_QUERY,
  isEdition,
  onEditionChoice,
  setEdition,
  useEdition,
  type Edition,
  type EditionOption,
} from '../EditionSwitch';
import { useQueryState } from './query';

export {
  DEFAULT_EDITION,
  EDITIONS,
  EDITION_KEY,
  EDITION_QUERY,
  isEdition,
  type Edition,
  type EditionOption,
};

function safeLocalStorage(): Storage | undefined {
  try {
    return typeof window === 'undefined' ? undefined : window.localStorage;
  } catch {
    return undefined;
  }
}

export function storedEdition(storage: Pick<Storage, 'getItem'> | undefined = safeLocalStorage()): Edition | undefined {
  try {
    const v = storage?.getItem(EDITION_KEY);
    return isEdition(v) ? v : undefined;
  } catch {
    return undefined;
  }
}

export function storeEdition(e: Edition, storage: Pick<Storage, 'setItem'> | undefined = safeLocalStorage()): void {
  try {
    storage?.setItem(EDITION_KEY, e);
  } catch {
    /* storage unavailable: URL query still carries it */
  }
}

export function resolveEdition(
  search: string,
  storage: Pick<Storage, 'getItem'> | undefined = safeLocalStorage(),
): Edition {
  const q = new URLSearchParams(search).get(EDITION_QUERY);
  if (isEdition(q)) return q;
  return storedEdition(storage) ?? DEFAULT_EDITION;
}

export function useConsoleEdition(): [Edition, (e: Edition) => void] {
  const q = useQueryState();
  const [stored] = useEdition();
  const raw = q.get(EDITION_QUERY);
  const fromQuery = isEdition(raw) ? raw : undefined;
  const edition = fromQuery ?? stored;
  const { set } = q;

  useEffect(() => {
    if (fromQuery && fromQuery !== stored) setEdition(fromQuery);
  }, [fromQuery, stored]);

  useEffect(() => onEditionChoice((next) => {
    set({ [EDITION_QUERY]: next === DEFAULT_EDITION ? null : next }, { replace: true });
  }), [set]);

  const choose = useCallback((next: Edition) => {
    setEdition(next);
    set({ [EDITION_QUERY]: next === DEFAULT_EDITION ? null : next }, { replace: true });
  }, [set]);

  return [edition, choose];
}
