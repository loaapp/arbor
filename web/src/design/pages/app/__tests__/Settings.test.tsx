// The app's Settings 5-Tab Workbench (`Models & Endpoints · Capabilities &
// Policy · Schedules · Connections · Secrets`) as an operator meets it:
// - unified PageHead with `Environment JSON…` (`?peek=document`) trigger
// - full-width 1-line drift & capability grant status ribbon
// - URL-addressable 5-tab strip (`?tab=models | capabilities | schedules | connections | secrets`) with counts & hazard badges
// - `Models & Endpoints` key ledgers with inline disclosure facts & `Change…` (`?peek=change:<key>`) drawer
// - `Capabilities & Policy` table (declared/granted, refused hazard, placement policy)
// - `Schedules` table (`Pause` / `Resume` + `EntityRef` to Deployments `?ingress=`)
// - `Connections` cards & `Secrets` vault tab
// - real API fixture (`view-settings-care.json`) rendering cleanly.
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { fireEvent, render, screen, within } from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { Router } from 'wouter';
import { memoryLocation } from 'wouter/memory-location';
import {
  AppSettings, AppSettingsBody, documentOf, driftLine, grantWords, groupOf,
  putLine, refusedLine, scheduleRoute, tabOf, treeOf,
} from '../Settings';
import { appSettingsView, resetLiveSettingsMock } from '../../../data/mock/settings';
import type { AppSettingsView } from '../../../data/settingsViews';
import careSettings from '../../../data/api/__fixtures__/view-settings-care.json';

const BASE = '/apps/support/settings';

function renderAt(search: string) {
  const { hook, searchHook } = memoryLocation({ path: `${BASE}${search}` });
  window.history.replaceState(null, '', `${BASE}${search}`);
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(
    <QueryClientProvider client={qc}>
      <Router hook={hook} searchHook={searchHook}><AppSettings name="support" /></Router>
    </QueryClientProvider>,
  );
}

function renderView(view: AppSettingsView, search = '') {
  const { hook, searchHook, history } = memoryLocation({ path: `${BASE}${search}`, record: true });
  window.history.replaceState(null, '', `${BASE}${search}`);
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  const r = render(
    <QueryClientProvider client={qc}>
      <Router hook={hook} searchHook={searchHook}><AppSettingsBody view={view} /></Router>
    </QueryClientProvider>,
  );
  return { ...r, history };
}

const group = (name: string) => document.querySelector(`[data-group="${name}"]`) as HTMLElement;

describe('the app Settings 5-Tab Workbench on the mock', () => {
  beforeEach(() => {
    resetLiveSettingsMock();
    try { window.localStorage.removeItem('arbor.source'); } catch { /* storage off */ }
  });
  afterEach(() => vi.restoreAllMocks());

  it('the head, full-width drift ribbon, 5 tabs, and Environment JSON… drawer', async () => {
    renderAt('?source=mock');
    const title = await screen.findByRole('heading', { level: 1, name: 'support' });
    const header = title.closest('header')!;
    expect(title.closest('div')!.firstElementChild!.textContent).toBe('App · Settings');
    expect(within(header).getByText('Serving')).toBeTruthy();
    expect(header.textContent).toContain('ingress latest → r2');
    expect(header.textContent).toContain('20 keys, version 7');
    expect(within(header).getByRole('button', { name: 'Environment JSON…' })).toBeTruthy();
    expect(within(header).getByRole('note').textContent).toMatch(/^What local supplies support whatever revision runs: .*A change here is live and makes no revision/);

    const drift = screen.getByRole('status');
    expect(drift.textContent).toContain('2 keys changed since r2 was published; the next publish pins them');
    expect(drift.textContent).toContain('all 4 declared modules granted');

    const tabs = screen.getAllByRole('tab').map((t) => t.firstElementChild!.textContent);
    expect(tabs).toEqual([
      'Models & Endpoints',
      'Capabilities & Policy',
      'Schedules',
      'Connections',
      'Secrets',
    ]);

    fireEvent.click(within(header).getByRole('button', { name: 'Environment JSON…' }));
    const docDialog = await screen.findByRole('dialog', { name: 'support.environment.json' });
    expect(docDialog.textContent).toContain('arbor settings replace support.environment.json --kind environment --env local');
  });

  it('Tab 1 (Models & Endpoints): Models and Endpoints cards with drifted keys and what r2 pinned', () => {
    renderView(appSettingsView());
    expect(Array.from(document.querySelectorAll('[data-group]'), (g) => g.getAttribute('data-group'))).toEqual(['models', 'endpoints']);
    const models = group('models');
    expect(within(models).getByText('7 keys')).toBeTruthy();
    expect(within(models).getByText('1 changed since r2')).toBeTruthy();
    const drifted = models.querySelector('[data-drift]')!;
    expect(within(drifted as HTMLElement).getByRole('button', { name: 'model.smart.provider' })).toBeTruthy();
    expect(drifted.textContent).toContain('anthropic');
    expect(drifted.textContent).toContain('r2 pinned cf');
    // Endpoints strip the redundant `http.` prefix
    expect(within(group('endpoints')).getByText('orders.url')).toBeTruthy();
    expect(within(group('endpoints')).getByText('${CARRIER_TOKEN}')).toBeTruthy();
  });

  it('a key\'s chevron opens its inline detail facts: the value, r2\'s, who set it', () => {
    renderView(appSettingsView());
    fireEvent.click(screen.getByRole('button', { name: 'http.carrier.url' }));
    const detail = document.getElementById('key-http.carrier.url')!;
    expect(detail.textContent).toContain('"https://track.example/v2"');
    expect(detail.textContent).toContain('"https://track.example/v1"');
    expect(detail.textContent).toContain("an operator's put");
  });

  it('Tab 2 (Capabilities & Policy): declared modules, unused grants, refused capability hazard, and placement policy', () => {
    renderView(appSettingsView(), '?tab=capabilities');
    const table = screen.getByRole('table', { name: 'Capabilities' });
    const rows = Array.from(table.querySelectorAll('tbody tr'));
    expect(rows.map((r) => r.querySelector('td')!.firstElementChild!.firstElementChild!.textContent)).toEqual([
      'arbor:http', 'artifacts', 'memory', 'schedules', 'arbor:node',
    ]);
    expect(rows[0]!.textContent).toContain('hosts orders.example, track.example');
    expect(rows[4]!.textContent).toContain('not declared: unused');
    expect(within(group('policy')).getByText(/store-east/)).toBeTruthy();
  });

  it('a refused capability: the status ribbon in bad ink and the row says sessions cannot open', () => {
    const v = appSettingsView();
    const refused: AppSettingsView = {
      ...v,
      capabilities: v.capabilities!.map((c) => (c.module === 'arbor:http' ? { ...c, granted: false } : c)),
    };
    renderView(refused, '?tab=capabilities');
    expect(screen.getByRole('status').textContent).toContain('1 declared module refused: sessions cannot open');
    const row = screen.getByRole('table', { name: 'Capabilities' }).querySelector('[data-refused]')!;
    expect(row.textContent).toContain('refused');
    expect(row.textContent).toContain('sessions cannot open');
  });

  it('Change… opens the drawer by ?peek=: the whole document as a file, the put, never settings set', () => {
    const { history } = renderView(appSettingsView());
    fireEvent.click(screen.getByRole('button', { name: 'Change model.smart.provider' }));
    expect(history.join(' ')).toMatch(/peek=change%3Amodel\.smart\.provider/);
  });

  it('the Change… drawer itself, deep-linked', () => {
    renderView(appSettingsView(), '?peek=change%3Amodel.smart.provider');
    const dialog = screen.getByRole('dialog', { name: 'Change model.smart.provider' });
    const prompt = within(dialog).getByRole('group', { name: 'Ask your coding agent' });
    expect(prompt.querySelector('p')!.textContent).toMatch(/^In the Arbor app support, change model\.smart\.provider in what the local environment supplies it, live/);
    expect(prompt.querySelector('details code')!.textContent).toBe('arbor settings replace support.environment.json --kind environment --env local');
    expect(within(dialog).getAllByText('arbor settings replace support.environment.json --kind environment --env local')).toHaveLength(2);
    expect(dialog.textContent).toContain('no revision is made');
    expect(dialog.textContent).toContain('support.environment.json');
  });

  it('Tab 3 (Schedules): Pause logs its route and the row reads paused; Resume undoes it; ingress links to Deployments', () => {
    const info = vi.spyOn(console, 'info').mockImplementation(() => {});
    const v = appSettingsView();
    renderView(v, '?tab=schedules');
    const table = screen.getByRole('table', { name: 'Schedules' });
    const rows = Array.from(table.querySelectorAll<HTMLElement>('tbody tr'));
    const digest = rows[0]!;
    fireEvent.click(within(digest).getByRole('button', { name: 'Pause' }));
    expect(info).toHaveBeenCalledWith('[console] pause the schedule → POST /v1/admin/apps/support/schedules/daily-digest/pause', { app: 'support', name: 'daily-digest' });
    expect(digest.hasAttribute('data-paused')).toBe(true);
    expect(digest.textContent).toContain('paused (asked)');
    fireEvent.click(within(digest).getByRole('button', { name: 'Resume' }));
    expect(info).toHaveBeenLastCalledWith('[console] resume the schedule → POST /v1/admin/apps/support/schedules/daily-digest/resume', { app: 'support', name: 'daily-digest' });
    expect(digest.hasAttribute('data-paused')).toBe(false);

    const stale = rows[1]!;
    expect(stale.textContent).toMatch(/failed its last \d+ ticks/);

    const ref = digest.querySelector('a[data-kind="ingress"]')!;
    expect(ref.textContent).toBe(v.schedules[0]!.ingress);
    expect(ref.getAttribute('href')).toMatch(new RegExp(`/deployments\\?ingress=${v.schedules[0]!.ingress}$`));
  });

  it('Tab 4 (Connections) and Tab 5 (Secrets) render cleanly via ?tab=', async () => {
    renderAt('?source=mock&tab=connections');
    expect(await screen.findByRole('list', { name: 'Connections' })).toBeTruthy();

    fireEvent.click(screen.getByRole('tab', { name: /^Secrets/ }));
    expect(await screen.findByRole('list', { name: 'Secrets' })).toBeTruthy();
  });

  it('helpers', () => {
    const v = appSettingsView();
    expect(['model.fast.model', 'app.model.provider', 'actor.triage.model.reasoning', 'http.orders.url', 'capability.arbor:http.hosts', 'schedule.x.spec', 'app.tools.mock'].map(groupOf))
      .toEqual(['models', 'models', 'models', 'endpoints', 'capabilities', 'schedules', 'policy']);
    expect([tabOf(null), tabOf('endpoints'), tabOf('policy'), tabOf('schedules'), tabOf('connections'), tabOf('secrets')])
      .toEqual(['models', 'models', 'capabilities', 'schedules', 'connections', 'secrets']);
    expect(driftLine({ ...v, keys: v.keys.map((k) => ({ ...k, pinned: k.value })) })).toBe('Every key is as r2 pinned it');
    expect(driftLine({ ...v, keys: v.keys.slice(0, 1).map((k) => ({ ...k, pinned: 'x' })) })).toBe('1 key changed since r2 was published; the next publish pins it');
    expect(refusedLine([])).toBe('all 0 declared modules granted');
    expect(grantWords({ module: 'memory', kind: 'resource', declared: true, granted: true })).toBe('no capability key: granted');
    expect(scheduleRoute('POST /v1/admin/apps/{app}/schedules/{name}/pause', 'support', 'a b')).toBe('POST /v1/admin/apps/support/schedules/a%20b/pause');
    expect(putLine('support', 'local')).toBe('arbor settings replace support.environment.json --kind environment --env local');
    const doc = JSON.parse(documentOf(v)) as Record<string, unknown>;
    expect(doc.name).toBe('support');
    expect(doc['http.orders.credential']).toBe('secret:orders-token');
    expect(Object.keys(doc)).toHaveLength(v.keys.length + 1);
    const { items } = treeOf(v.keys.filter((k) => k.key.startsWith('http.')));
    expect(items.map((i) => i.label)).toEqual(['orders', 'carrier']);
  });
});

describe('the app Settings on the API source', () => {
  afterEach(() => vi.restoreAllMocks());

  it('reads the node\'s view/settings and draws the page on it: the environment\'s name, the keys by their setter, the put recipe on --env', async () => {
    const fetchSpy = vi.spyOn(globalThis, 'fetch').mockImplementation(async () => new Response(JSON.stringify(careSettings), { status: 200, headers: { 'Content-Type': 'application/json' } }));
    renderAt('?source=api');
    expect(await screen.findByText('Every key is as r3 pinned it')).toBeTruthy();
    expect(screen.queryByRole('alert')).toBeNull();
    expect(document.querySelectorAll('[data-group]').length).toBeGreaterThan(0);
    expect(screen.getAllByText('arbor-node').length).toBeGreaterThan(0);
    expect(new URL(String(fetchSpy.mock.calls[0]![0]), 'http://console.test').pathname).toBe(`/v1/admin/apps/${'support'}/view/settings`);
    fireEvent.click(screen.getByRole('button', { name: 'Change app.model.model' }));
    expect((await screen.findAllByText('arbor settings replace care.environment.json --kind environment --env local')).length).toBeGreaterThan(0);
  });

  it('an app with no environment document says so in the fact line, with no version or last put', async () => {
    const { document: _, ...bare } = careSettings;
    vi.spyOn(globalThis, 'fetch').mockImplementation(async () => new Response(JSON.stringify(bare), { status: 200, headers: { 'Content-Type': 'application/json' } }));
    renderAt('?source=api');
    expect(await screen.findByText('no environment document yet')).toBeTruthy();
    expect(screen.queryByText(/last put/)).toBeNull();
  });
});
