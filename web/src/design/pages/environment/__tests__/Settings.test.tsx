// Environment › Settings (5-Tab Workbench: Models & Pricing · Connections ·
// Secrets · Access · Runtime): the Unified PageHead, 5-tab strip with inline
// filter, Provider cards + Provider Inspector Drawer, filterable single-line
// Prices table, Connections cards + Recipe Drawer, Secrets Vault Ledger + Add
// Secret Drawer, Access Audiences + 2-column People/Invites split, Runtime
// Tunables + Tunable Inspector Drawer + Modules & feature flags, URL deep-link
// compatibility (?tab=prices, ?tab=tunables, /settings/providers/anthropic,
// /settings/tunables/runtime.lease_ttl, /settings/reference), and API source.
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import envSettings from '../../../data/api/__fixtures__/views-settings.json';
import { fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { Route, Router } from 'wouter';
import { memoryLocation } from 'wouter/memory-location';
import {
  EnvSettings, EnvSettingsBody, INTRO, TABS, bootWords, contentsOf, counterWords, countsOf, matcher, perMillion, tabOf, targetOf,
} from '../Settings';
import { envSettingsView } from '../../../data/mock/settings';
import { resetLiveEnvMock } from '../../../data/mock/env';
import type { EnvSettingsView } from '../../../data/settingsViews';

function renderAt(path: string, search: string) {
  const { hook, searchHook } = memoryLocation({ path: `${path}${search}` });
  window.history.replaceState(null, '', `${path}${search}`);
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(
    <QueryClientProvider client={qc}>
      <Router hook={hook} searchHook={searchHook}>
        <Route path="/:page"><EnvSettings /></Route>
        <Route path="/:page/*"><EnvSettings /></Route>
      </Router>
    </QueryClientProvider>,
  );
}

function renderView(view: EnvSettingsView, child?: string, search = '') {
  window.history.replaceState(null, '', `/settings${search}`);
  return render(<Router><EnvSettingsBody view={view} child={child} /></Router>);
}

const tab = (name: RegExp) => screen.getByRole('tab', { name });

async function escape() {
  fireEvent.keyDown(document, { key: 'Escape' });
  await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull());
}

async function guide(buttonLabel: string, dialogTitle: string): Promise<string[]> {
  fireEvent.click(screen.getByRole('button', { name: buttonLabel }));
  const dialog = screen.getByRole('dialog', { name: dialogTitle });
  const lines = Array.from(dialog.querySelectorAll('code'), (c) => c.textContent ?? '');
  await escape();
  return lines;
}
const choose = (name: RegExp) => fireEvent.click(tab(name));

describe('the environment Settings 5-tab workbench on the mock', () => {
  beforeEach(() => resetLiveEnvMock());

  it('the head: the page\'s name, where the configuration came from in words, the intro, no verbs', async () => {
    renderAt('/settings', '?source=mock');
    const title = await screen.findByRole('heading', { level: 1, name: 'Settings' });
    const header = title.closest('header')!;
    expect(title.parentElement!.previousElementSibling!.textContent).toBe('Environment');
    const facts = Array.from(header.querySelectorAll('p > span > span > span'), (p) => p.textContent);
    expect(facts).toHaveLength(4);
    expect(facts[0]).toMatch(/^started from \/etc\/arbor\/local\.settings\.yaml 4\s?d ago$/);
    expect(facts[1]).toMatch(/^last changed 5\s?h ago by richard: the tunable loop\.max_calls$/);
    expect(facts[2]).toBe('public URL https://arbor.example');
    expect(facts[3]).toBe('version 0.1.0-dev.1');
    expect(within(header).getByRole('note').textContent).toBe(INTRO);
    expect(header.querySelectorAll('button')).toHaveLength(0);
  });

  it('where the configuration came from, in words: a settings file, or flags and the environment alone', () => {
    const now = new Date('2026-11-10T12:00:00Z');
    expect(bootWords({ files: ['/etc/arbor/a.yaml'], bootedAt: '2026-11-10T10:00:00Z' }, now)).toBe('The nodes started 2h ago from the settings file /etc/arbor/a.yaml and their flags.');
    expect(bootWords({ files: [] }, now)).toBe('The nodes started from their command-line flags and environment variables, with no settings file.');
    renderView({ ...envSettingsView(), source: { files: [] } });
    expect(screen.getByText(/^started from its flags and environment variables \(no settings file\)/)).toBeTruthy();
  });

  it('the 5 workbench tabs: order, counts, hazard marks; first chosen; panel named by its tab', async () => {
    renderAt('/settings', '?source=mock');
    const list = await screen.findByRole('tablist', { name: 'Settings' });
    const tabs = within(list).getAllByRole('tab');
    expect(tabs.map((t) => t.firstChild!.textContent)).toEqual(['Models & Pricing', 'Connections', 'Secrets', 'Access', 'Runtime']);
    expect(tabs.map((t) => t.getAttribute('aria-selected'))).toEqual(['true', 'false', 'false', 'false', 'false']);
    expect(tabs.map((t) => t.getAttribute('tabindex'))).toEqual(['0', '-1', '-1', '-1', '-1']);
    const c = contentsOf(envSettingsView());
    expect(c.models.count).toBe(4);
    expect(c.models.hazard).toBe('1 model with no price');
    expect(c.access.hazard).toBe('1 invite lapsing within a day');
    expect(c.runtime.hazard).toBe('1 tunable not yet on every node');
    expect(within(tab(/^Models & Pricing/)).getByText('1 model with no price')).toBeTruthy();
    const panel = screen.getByRole('tabpanel');
    expect(panel.getAttribute('aria-labelledby')).toBe(tabs[0]!.id);
  });

  it('each workbench tab: Provider cards + Prices table, Access split, Runtime Tunables + Modules, and CLI guides', async () => {
    renderView(envSettingsView());
    // Models & Pricing: Provider cards + filterable single-line Prices table
    const providers = screen.getByRole('list', { name: 'Model providers' });
    expect(within(providers).getAllByRole('listitem')).toHaveLength(4);
    expect(within(providers).getByText('${CF_AIG_TOKEN}')).toBeTruthy();
    expect(within(providers).getByText('secret:anthropic-key')).toBeTruthy();
    expect(within(providers).queryByText('Calls failing')).toBeNull();
    expect(within(screen.getByRole('table', { name: 'Prices' })).getByText('unpriced')).toBeTruthy();
    expect(await guide('Providers CLI', 'Change the model providers')).toContain('arbor admin provider refresh cf');
    expect(await guide('Price sheet CLI', 'Change the prices')).toEqual(
      expect.arrayContaining(['arbor admin price get > prices.yaml', 'arbor admin price set prices.yaml']),
    );

    // Clicking a Provider card opens the Provider Inspector Drawer with models & CLI commands
    fireEvent.click(within(providers).getAllByText('anthropic')[0]!);
    const pDialog = screen.getByRole('dialog', { name: 'anthropic' });
    expect(within(pDialog).getByText('claude-sonnet-5')).toBeTruthy();
    expect(within(pDialog).getByText(/arbor admin provider refresh anthropic/)).toBeTruthy();
    await escape();

    // Access: Audiences table + 2-column People | Pending invites tables
    choose(/^Access/);
    expect(within(screen.getByRole('table', { name: 'Audiences' })).getAllByText('operator')).toHaveLength(2);
    expect(within(screen.getByRole('table', { name: 'People' })).getAllByRole('row')).toHaveLength(5);
    expect(within(screen.getByRole('table', { name: 'Pending invites' })).getAllByRole('row')).toHaveLength(3);
    expect(screen.getByText(/^\d+ audiences · \d+ (person|people) · 2 invites$/)).toBeTruthy();
    const access = await guide('How do I change this?', 'Change who may sign in');
    expect(access[0]).toMatch(/^--operator-audiences employee,service --audience-scopes partner=/);
    expect(access[1]).toBe('arbor admin identity invite --audience employee --name "<name>"');

    // Runtime: Tunables table + Tunable Inspector Drawer + Modules & Runtime feature flags
    choose(/^Runtime/);
    const tunablesTable = screen.getByRole('table', { name: 'Tunables' });
    expect(within(tunablesTable).getByText('2 drifted')).toBeTruthy();
    expect(await guide('Tunables CLI', 'Set a tunable')).toEqual(
      expect.arrayContaining(['arbor admin tunable set runtime.idle_hibernate 10m0s', 'arbor admin tunable unset runtime.idle_hibernate']),
    );
    // Clicking a drifted tunable row opens its Tunable Inspector Drawer with node drift & CLI commands
    fireEvent.click(within(tunablesTable).getByText('runtime.lease_ttl'));
    const tDialog = screen.getByRole('dialog', { name: 'runtime.lease_ttl' });
    expect(within(tDialog).getByText('local-1')).toBeTruthy();
    expect(within(tDialog).getAllByText(/still running 30s/)).toHaveLength(2);
    expect(within(tDialog).getByText('arbor admin tunable set runtime.lease_ttl 45s')).toBeTruthy();
    await escape();

    expect(screen.getByRole('table', { name: 'Modules' })).toBeTruthy();
    expect(await guide('Modules CLI', 'Change the modules')).toContain('--http-allow 10.20.0.0/16,orders.internal:8443');
  });

  it('the tabs changed in place (Connections, Secrets) have no CLI change guide', () => {
    renderView(envSettingsView(), undefined, '?tab=connections');
    expect(screen.queryByRole('button', { name: /How do I change this\?|CLI/ })).toBeNull();
    choose(/^Secrets/);
    expect(screen.queryByRole('button', { name: /How do I change this\?|CLI/ })).toBeNull();
  });

  it('the tabs by keyboard and legacy ?tab= aliases', () => {
    renderView(envSettingsView());
    const first = tab(/^Models & Pricing/);
    fireEvent.keyDown(first, { key: 'ArrowRight' });
    expect(tab(/^Connections/).getAttribute('aria-selected')).toBe('true');
    fireEvent.keyDown(tab(/^Connections/), { key: 'End' });
    expect(tab(/^Runtime/).getAttribute('aria-selected')).toBe('true');
    fireEvent.keyDown(tab(/^Runtime/), { key: 'ArrowRight' });
    expect(tab(/^Models & Pricing/).getAttribute('aria-selected')).toBe('true');
    fireEvent.keyDown(tab(/^Models & Pricing/), { key: 'ArrowLeft' });
    expect(tab(/^Runtime/).getAttribute('aria-selected')).toBe('true');
    fireEvent.keyDown(tab(/^Runtime/), { key: 'Home' });
    expect(tab(/^Models & Pricing/).getAttribute('aria-selected')).toBe('true');
    expect(tabOf('tunables', undefined)).toBe('runtime');
    expect(tabOf('modules', undefined)).toBe('runtime');
    expect(tabOf('prices', undefined)).toBe('models');
    expect(tabOf('providers', undefined)).toBe('models');
    expect(tabOf('nonsense', 'access')).toBe('access');
    expect(tabOf(null, undefined)).toBe('models');
    expect(TABS).toEqual(['models', 'connections', 'secrets', 'access', 'runtime']);
  });

  it('a ?tab= in the URL (including ?tab=tunables) opens its workbench tab', () => {
    renderView(envSettingsView(), undefined, '?tab=tunables');
    expect(tab(/^Runtime/).getAttribute('aria-selected')).toBe('true');
    expect(screen.getByRole('table', { name: 'Tunables' })).toBeTruthy();
  });

  it('the inline search filters across the 5 tabs and points empty tabs to matching ones', () => {
    renderView(envSettingsView());
    fireEvent.change(screen.getByRole('textbox', { name: 'Find a setting' }), { target: { value: 'anthropic' } });
    expect(within(screen.getByRole('list', { name: 'Model providers' })).getAllByRole('listitem')).toHaveLength(1);
    expect(within(screen.getByRole('table', { name: 'Prices' })).getAllByRole('row')).toHaveLength(4);
    expect(within(tab(/^Access/)).getByText('0')).toBeTruthy();
    choose(/^Access/);
    expect(screen.getByText('Nothing here matches. Matches in')).toBeTruthy();
    fireEvent.click(screen.getByRole('button', { name: 'Models & Pricing (4)' }));
    expect(tab(/^Models & Pricing/).getAttribute('aria-selected')).toBe('true');
    const counts = countsOf(envSettingsView(), matcher('anthropic'));
    expect(counts).toMatchObject({ models: 4, access: 0, runtime: 0 });
  });

  it('counters name what they count and match what is listed', () => {
    expect(counterWords(3, 3, 'model provider')).toBe('3 model providers');
    expect(counterWords(1, 1, 'module')).toBe('1 module');
    expect(counterWords(2, 5, 'person', 'people')).toBe('2 of 5 people');
  });

  it('a path under /settings opens its workbench tab and marks its card or row', () => {
    expect(targetOf('providers/anthropic')).toEqual({ tab: 'models', kind: 'provider', row: 'anthropic' });
    expect(targetOf('tunables/runtime.lease_ttl')).toEqual({ tab: 'runtime', kind: 'tunable', row: 'runtime.lease_ttl' });
    expect(targetOf('reference')).toEqual({ tab: 'runtime' });
    expect(targetOf('nowhere')).toEqual({});
    renderView(envSettingsView(), 'providers/anthropic');
    const marked = screen.getByRole('list', { name: 'Model providers' }).querySelectorAll('[data-mark]');
    expect(Array.from(marked, (m) => m.textContent!.slice(0, 9))).toEqual(['anthropic']);
  });

  it('an open breaker: its model provider card says its calls are failing, and Models & Pricing carries the hazard mark', () => {
    const v = envSettingsView();
    const open: EnvSettingsView = { ...v, providers: v.providers.map((p) => (p.name === 'anthropic' ? { ...p, breaker: { state: 'open', since: v.asOf } } : p)) };
    expect(contentsOf(open).models.hazard).toContain('anthropic: calls failing (circuit open)');
    renderView(open);
    expect(within(screen.getByRole('list', { name: 'Model providers' })).getByText('Calls failing')).toBeTruthy();
    expect(within(tab(/^Models & Pricing/)).getByText(/anthropic: calls failing \(circuit open\)/)).toBeTruthy();
  });

  it('helpers: the matcher and a price', () => {
    expect(matcher('')('x')).toBe(true);
    expect(matcher('ANTH key')('anthropic', 'secret:anthropic-key')).toBe(true);
    expect(matcher('anth zzz')('anthropic')).toBe(false);
    expect([perMillion(0), perMillion(0.1), perMillion(3), perMillion(2.25)]).toEqual(['free', '$0.10', '$3', '$2.25']);
  });
});

describe('the environment Settings on the API source', () => {
  afterEach(() => vi.restoreAllMocks());

  it('reads the node\'s views/settings and draws the 5-tab workbench on it', async () => {
    const fetchSpy = vi.spyOn(globalThis, 'fetch').mockImplementation(async (input) => {
      const url = String(input);
      if (url.includes('/v1/admin/recipes')) return new Response(JSON.stringify({ callback: { path: ['/v1', 'connections', 'callback'].join('/') }, recipes: [] }), { status: 200, headers: { 'Content-Type': 'application/json' } });
      if (url.includes('/v1/admin/secrets')) return new Response(JSON.stringify({ scope: 'env', secrets: [] }), { status: 200, headers: { 'Content-Type': 'application/json' } });
      return new Response(JSON.stringify(envSettings), { status: 200, headers: { 'Content-Type': 'application/json' } });
    });
    renderAt('/settings', '?source=api&tab=modules');
    expect(await screen.findByRole('tablist', { name: 'Settings' })).toBeTruthy();
    expect(screen.queryByRole('alert')).toBeNull();
    expect(screen.getByRole('heading', { level: 1, name: 'Settings' })).toBeTruthy();
    expect(screen.getByText('examples/settings/cloudflare-ai-gateway.yaml')).toBeTruthy();
    expect(tab(/^Runtime/).getAttribute('aria-selected')).toBe('true');
    expect(screen.getByRole('table', { name: 'Tunables' })).toBeTruthy();
    fireEvent.click(screen.getByRole('button', { name: 'Modules CLI' }));
    expect(within(screen.getByRole('dialog')).getByText('arbor settings schema --env local')).toBeTruthy();
    expect(fetchSpy.mock.calls.some(([u]) => new URL(String(u), 'http://console.test').pathname === '/v1/admin/views/settings')).toBe(true);
  });
});
