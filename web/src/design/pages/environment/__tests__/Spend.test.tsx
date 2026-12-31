// The environment's Spend as an operator meets it: on the mock, the head (the
// page's name, the intro, no verbs, no figure), the 3-card burn-rate & window
// summary strip (replacing the redundant 5-window cards), the Spend over time
// chart by app with its ghost and window switch, and the full-width two-column
// breakdown panels (By app | By model provider and model); on the API source,
// the node's views/spend.
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import envSpend from '../../../data/api/__fixtures__/views-spend.json';
import { fireEvent, render, screen, within } from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { Router } from 'wouter';
import { memoryLocation } from 'wouter/memory-location';
import { EnvSpend, EnvSpendBody, INTRO, windowOf } from '../Spend';
import { envHomeView, resetLiveEnvMock } from '../../../data/mock/env';
import { envSpendView } from '../../../data/mock/spend';
import { formatMoney } from '../../../values/format';
import type { SpendWindow } from '../../../data/spendViews';

function renderAt(search: string) {
  const loc = memoryLocation({ path: `/spend${search}`, record: true });
  window.history.replaceState(null, '', `/spend${search}`);
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  const out = render(
    <QueryClientProvider client={qc}>
      <Router hook={loc.hook} searchHook={loc.searchHook}><EnvSpend /></Router>
    </QueryClientProvider>,
  );
  return { ...out, history: loc.history! };
}

function renderView(window: SpendWindow) {
  const chosen: SpendWindow[] = [];
  const loc = memoryLocation({ path: '/spend' });
  const out = render(<Router hook={loc.hook} searchHook={loc.searchHook}><EnvSpendBody view={envSpendView(envHomeView(), window)} onWindow={(w) => chosen.push(w)} /></Router>);
  return { ...out, chosen };
}

describe('the environment Spend on the mock', () => {
  beforeEach(() => resetLiveEnvMock());

  it('the head: the page\'s name, the fact line, the intro; no verbs, no figure', async () => {
    renderAt('?source=mock');
    const title = await screen.findByRole('heading', { level: 1, name: 'Spend' });
    const header = title.closest('header')!;
    expect(title.parentElement!.previousElementSibling!.textContent).toBe('Environment');
    expect(within(header).getByRole('note').textContent).toBe(INTRO);
    expect(within(header).queryByRole('img')).toBeNull();
    const parts = Array.from(header.querySelectorAll('p > span > span > span'), (p) => p.textContent);
    expect(parts[0]).toBe('2 apps');
    expect(parts[1]).toMatch(/^this month so far \$\d/);
    expect(parts[2]).toMatch(/^last month \$\d/);
    expect(header.querySelectorAll('button')).toHaveLength(0);
  });

  it('the summary strip: burn rate, month projected, and selected window total without redundant per-window cards', () => {
    renderView('7d');
    const v = envSpendView(envHomeView(), '7d');
    const summary = screen.getByRole('region', { name: 'Burn rate and projection' });
    expect(within(summary).getAllByRole('region').map((r) => r.getAttribute('aria-label')))
      .toEqual(['Burn rate', 'Month projected', 'Window total (7 days)']);
    // no duplicate window buttons in the summary strip
    expect(summary.querySelectorAll('button')).toHaveLength(0);

    const rate = within(summary).getByRole('region', { name: 'Burn rate' });
    expect(rate.textContent).toContain(formatMoney(v.rate.perHour));
    expect(rate.textContent).toContain('an hour now');

    const proj = within(summary).getByRole('region', { name: 'Month projected' });
    expect(proj.textContent).toContain(formatMoney(v.rate.monthProjected));
    expect(proj.textContent).toContain(`last month ${formatMoney(v.rate.lastMonth)}`);

    const t = v.strip.find((x) => x.window === '7d')!;
    const win = within(summary).getByRole('region', { name: 'Window total (7 days)' });
    expect(within(win).getByText(formatMoney(t.spent))).toBeTruthy();
    expect(win.textContent).toContain(`on ${formatMoney(t.prior)}`);
  });

  it('the chart: a line and a ghost per app, the legend naming each with its money, each app to its Spend; the unpriced calls said', () => {
    renderView('7d');
    const fig = screen.getByRole('figure', { name: 'spend by app over the last 7 days' });
    const svg = within(fig).getByRole('img', { name: /spend by app, 2 lines, 28 6-hour spans/ });
    expect(svg.querySelectorAll('path[data-lane]')).toHaveLength(4);
    const legend = within(fig).getByRole('list', { name: 'Legend' });
    expect(within(legend).getByRole('link', { name: 'support' }).getAttribute('href')).toMatch(/\/apps\/support\/spend$/);
    expect(within(legend).getByText('the 7 days before')).toBeTruthy();
    expect(Array.from(svg.querySelectorAll('text'), (t) => t.textContent)).toEqual(expect.arrayContaining(['support', 'rpg']));
    expect(screen.getByText(/calls? unpriced/)).toBeTruthy();
  });

  it('hover and the arrow keys move the readout over a bucket; Escape clears it', () => {
    renderView('24h');
    const canvas = screen.getByRole('group', { name: /the chart; arrow keys/ });
    fireEvent.keyDown(canvas, { key: 'ArrowLeft' });
    expect(screen.getByText(/\(filling\)$/)).toBeTruthy();
    fireEvent.keyDown(canvas, { key: 'ArrowLeft' });
    expect(screen.queryByText(/\(filling\)$/)).toBeNull();
    expect(screen.getAllByText(/^was \$/)).toHaveLength(2);
    fireEvent.keyDown(canvas, { key: 'Escape' });
    expect(screen.queryAllByText(/^was \$/)).toHaveLength(0);
  });

  it('the window switch asks for the window; the query picks it, 7 days when none', async () => {
    const { chosen } = renderView('7d');
    const sw = screen.getAllByRole('radiogroup', { name: 'Window' })[0]!;
    fireEvent.click(within(sw).getByRole('radio', { name: '1 month' }));
    expect(chosen).toEqual(['1m']);
    expect(windowOf(null)).toBe('7d');
    expect(windowOf('14d')).toBe('14d');
    expect(windowOf('3y')).toBe('7d');
  });

  it('the page reads the window from the query and writes it back', async () => {
    const { history } = renderAt('?source=mock&window=24h');
    const fig = await screen.findByRole('figure', { name: 'spend by app over the last 1 day' });
    expect(within(fig).getByRole('img', { name: /24 hours/ })).toBeTruthy();
    fireEvent.click(within(screen.getAllByRole('radiogroup', { name: 'Window' })[0]!).getByRole('radio', { name: '14 days' }));
    expect(await screen.findByRole('figure', { name: 'spend by app over the last 14 days' })).toBeTruthy();
    expect(history.at(-1)).toMatch(/window=14d/);
  });

  it('two-column breakdown: By app and By model provider and model side-by-side across the full width', () => {
    renderView('7d');
    const v = envSpendView(envHomeView(), '7d');
    const apps = screen.getByRole('list', { name: 'Spend by app' });
    expect(apps.className).toMatch(/tEnvApps/);
    const rows = within(apps).getAllByRole('listitem');
    expect(rows.map((r) => r.getAttribute('data-app'))).toEqual(['support', 'rpg']);
    const support = v.apps.find((a) => a.name === 'support')!;
    expect(within(rows[0]!).getByRole('link', { name: 'support' }).getAttribute('href')).toMatch(/\/apps\/support\/spend$/);
    expect(within(rows[0]!).getByText(formatMoney(support.spent))).toBeTruthy();
    expect(within(rows[0]!).getByRole('img', { name: /of the environment's spend/ })).toBeTruthy();
    expect(within(rows[0]!).getByRole('img', { name: "support's spend over the window" })).toBeTruthy();
    const models = screen.getByRole('list', { name: 'Spend by model provider and model' });
    expect(models.className).toMatch(/tEnvModels/);
    expect(within(models).getAllByRole('listitem').map((r) => r.textContent?.split('$')[0])).toEqual(['cf·qwen3-30b', 'cf·claude-sonnet-5', 'anthropic·claude-sonnet-5']);
    expect(screen.getByText(/on tool calls, which no model provider is paid for/)).toBeTruthy();
  });
});

describe('the environment Spend on the API source', () => {
  afterEach(() => vi.restoreAllMocks());

  it('reads the node\'s views/spend and draws the page on it: the environment\'s name, the apps, the models', async () => {
    const fetchSpy = vi.spyOn(globalThis, 'fetch').mockImplementation(async () => new Response(JSON.stringify(envSpend), { status: 200, headers: { 'Content-Type': 'application/json' } }));
    renderAt('?source=api&window=24h');
    expect(await screen.findByRole('heading', { level: 1, name: 'Spend' })).toBeTruthy();
    expect(screen.queryByRole('alert')).toBeNull();
    const models = screen.getByRole('list', { name: 'Spend by model provider and model' });
    expect(within(models).getByText('@cf/qwen/qwen3-30b-a3b-fp8')).toBeTruthy();
    expect(within(models).queryByText('chat')).toBeNull();
    const url = new URL(String(fetchSpy.mock.calls[0]![0]), 'http://console.test');
    expect(url.pathname).toBe('/v1/admin/views/spend');
    expect(url.searchParams.get('window')).toBe('24h');
  });
});
