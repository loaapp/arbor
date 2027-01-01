import { beforeEach, describe, expect, it } from 'vitest';
import { fireEvent, render, screen, within } from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { Router } from 'wouter';
import { memoryLocation } from 'wouter/memory-location';
import Console from '../Console';
import { resetLiveEnvMock } from '../../data/mock/env';
import { resetEditionForTests } from '../../EditionSwitch';
import { EDITION_KEY, resolveEdition } from '../edition';

function renderWithSearch(pathAndQuery: string) {
  const { hook, searchHook } = memoryLocation({ path: pathAndQuery });
  window.history.replaceState(null, '', pathAndQuery);
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(
    <QueryClientProvider client={qc}>
      <Router hook={hook} searchHook={searchHook}>
        <Console />
      </Router>
    </QueryClientProvider>,
  );
}

describe('visual edition switcher', () => {
  beforeEach(() => {
    window.localStorage.removeItem(EDITION_KEY);
    document.documentElement.removeAttribute('data-edition');
    resetEditionForTests();
    resetLiveEnvMock();
  });

  it('resolves ?v= from query and defaults to corporate', () => {
    expect(resolveEdition('')).toBe('corporate');
    expect(resolveEdition('?v=corporate')).toBe('corporate');
    expect(resolveEdition('?v=ninsei')).toBe('ninsei');
    expect(resolveEdition('?v=bogus')).toBe('corporate');
    window.localStorage.setItem(EDITION_KEY, 'ninsei');
    expect(resolveEdition('')).toBe('ninsei');
    expect(resolveEdition('?v=corporate')).toBe('corporate');
  });

  it('applies data-edition from ?v= and toggles between Ninsei Corporate and Ninsei Raw in the rail', async () => {
    const { container } = renderWithSearch('/?source=mock&v=ninsei');
    await screen.findByRole('heading', { level: 1, name: 'Environment' }, { timeout: 4000 });
    const root = container.firstElementChild as HTMLElement;
    expect(root.getAttribute('data-edition')).toBe('ninsei');

    const group = screen.getByRole('radiogroup', { name: 'Design edition' });
    fireEvent.click(within(group).getByRole('radio', { name: 'Corp' }));
    expect(root.getAttribute('data-edition')).toBe('corporate');
    expect(window.localStorage.getItem(EDITION_KEY)).toBe('corporate');

    fireEvent.click(within(group).getByRole('radio', { name: 'Ninsei' }));
    expect(root.getAttribute('data-edition')).toBe('ninsei');
    expect(window.localStorage.getItem(EDITION_KEY)).toBe('ninsei');
  });
});
