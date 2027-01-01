// The app's Operations as an operator meets it: the head (App eyebrow, Operations title, steady state, live ingress and
// staged draft facts), the 4-cell Aggregate Operational Telemetry Deck (Intraday pulse, Fleet load, Throughput,
// Reliability), and the single-line 6-column Needs me Triage Ledger (urgency-ordered, filterable by kind and keyword,
// with click-to-peek Triage Inspector Drawer); an empty app quiet; on the API source, the page on a body a real node sent.
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import labels from '../../../data/api/__fixtures__/app-overview-seed-labels.json';
import { fireEvent, render, screen, within } from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { Router, useSearch } from 'wouter';
import { memoryLocation } from 'wouter/memory-location';
import { AppOperations, AppOperationsBody, quietOf, sessionsInOrder } from '../Operations';
import { EMPTY_APP, appOverviewView, resetLiveAppMocks } from '../../../data/mock/app';
import { SESSION } from '../../../story/pages/session-fixture';
import type { AppOverviewView } from '../../../data/appViews';

// a source an earlier test stored would be written into the address (data/source.ts), over this file's memory location: each test starts with none
beforeEach(() => { try { window.localStorage.removeItem('arbor.source'); } catch { /* storage off */ } });

function renderAt(search: string, name = 'support') {
  const path = `/apps/${name}/operations${search}`;
  const { hook, searchHook } = memoryLocation({ path });
  window.history.replaceState(null, '', path);
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(
    <QueryClientProvider client={qc}>
      <Router hook={hook} searchHook={searchHook}><AppOperations name={name} /></Router>
    </QueryClientProvider>,
  );
}

function renderView(view: AppOverviewView, search = '') {
  const path = `/apps/${view.head.name}/operations${search}`;
  const { hook, searchHook } = memoryLocation({ path });
  window.history.replaceState(null, '', path);
  return render(
    <QueryClientProvider client={new QueryClient()}>
      <Router hook={hook} searchHook={searchHook}><AppOperationsBody view={view} /></Router>
    </QueryClientProvider>,
  );
}

function SearchOut() { return <output aria-label="address query">{useSearch()}</output>; }

describe('the app Operations on the mock', () => {
  beforeEach(() => resetLiveAppMocks());

  it('the head: the eyebrow, the title Operations, the app\'s name, steady state, live ingress and staged draft chip', async () => {
    renderAt('?source=mock');
    const title = await screen.findByRole('heading', { level: 1, name: 'Operations' });
    expect(title.parentElement!.previousElementSibling!.textContent).toBe('App');
    const header = title.closest('header')!;
    expect(header.textContent).toContain('support');
    expect(within(header).getByText('Serving').closest('[data-pulse]')).toBeNull();
    expect(within(header).getByRole('link', { name: '3 staged' }).getAttribute('href')).toMatch(/\/apps\/support\/revisions\/draft$/);
  });

  it('the 4-cell aggregate telemetry deck shows Intraday pulse, Fleet load, Throughput, and Reliability without duplicate nav lists', async () => {
    renderAt('?source=mock');
    const deck = await screen.findByRole('region', { name: 'App telemetry' });
    expect(within(deck).getAllByRole('region').map((r) => r.getAttribute('aria-label')))
      .toEqual(['Intraday pulse', 'Fleet load', 'Throughput', 'Reliability']);

    const pulse = within(deck).getByRole('region', { name: 'Intraday pulse' });
    expect(within(pulse).getByText('$0.1536')).toBeTruthy();
    expect(pulse.textContent).toContain('-5.2% vs yesterday');
    const chart = within(pulse).getByRole('img', { name: /spend by the hour, 17 hours so far/ });
    expect(chart.querySelectorAll('rect')).toHaveLength(17);
    expect(chart.querySelectorAll('rect[data-now]')).toHaveLength(1);

    const fleet = within(deck).getByRole('region', { name: 'Fleet load' });
    expect(within(fleet).getByText('12')).toBeTruthy();
    expect(within(fleet).getByText('23 opened today')).toBeTruthy();
    expect(fleet.textContent).toContain('4 run');

    const throughput = within(deck).getByRole('region', { name: 'Throughput' });
    expect(throughput.textContent).toContain('1.8/s');
    expect(throughput.textContent).toContain('7.0 steps / turn');
    expect(throughput.textContent).toMatch(/2.?875 steps committed today/);

    const reliability = within(deck).getByRole('region', { name: 'Reliability' });
    expect(reliability.textContent).toContain('98.5%');
    expect(reliability.textContent).toContain('1.5% errors');
    expect(reliability.textContent).toContain('6 failed of 412 turns today');

    // Duplicate sample lists belonging to Sessions and Deployments are gone
    expect(screen.queryByRole('region', { name: 'Recent deployments' })).toBeNull();
  });

  it('the sessions\' order helper: waiting first, each group in the view\'s order', () => {
    const rows = appOverviewView().sessions.rows;
    const reversed = [...rows].reverse();
    const ordered = sessionsInOrder(reversed);
    expect(ordered.slice(0, 2).map((r) => r.label)).toEqual(['billing-dispute', 'support-main']);
    expect(ordered.slice(2).map((r) => r.label)).toEqual(reversed.filter((r) => r.waiting === 0).map((r) => r.label));
  });

  it('needs me: a 6-column single-line ledger ordered by urgency, with primary Approve on the urgent held call', async () => {
    renderAt('?source=mock');
    const needs = await screen.findByRole('region', { name: 'Needs me' });
    expect(needs.hasAttribute('data-waiting')).toBe(true);

    const table = within(needs).getByRole('table');
    expect(within(table).getAllByRole('columnheader').map((c) => c.textContent))
      .toEqual(['Type', 'Session', 'Actor', 'Detail', 'Waiting', 'Actions']);

    const rows = within(table).getAllByRole('row').slice(1);
    expect(rows).toHaveLength(3);

    // Urgency ordering: expiring approval first, then failed turn, then parked session
    expect(rows[0]!.children[0]!.textContent).toBe('Approval');
    expect(within(rows[0]!).getByRole('link', { name: 'support-main' }).getAttribute('href')).toMatch(new RegExp(`/apps/${SESSION.app}/sessions/${SESSION.id}$`));
    expect(rows[0]!.children[2]!.textContent).toBe('lookup-order');
    expect(rows[0]!.children[3]!.textContent).toContain('lookup_order');
    expect(rows[0]!.children[3]!.textContent).toContain('Order A-20481 is past its delivery date; may I ask the carrier for a trace?');
    expect(rows[0]!.children[4]!.textContent).toMatch(/^expires in \dm$/);
    expect(within(rows[0]!).getByRole('button', { name: 'Approve' }).className).toMatch(/primary/);
    expect(within(rows[0]!).getByRole('button', { name: 'Deny' })).toBeTruthy();

    expect(rows[1]!.children[0]!.textContent).toBe('Failed');
    expect(rows[1]!.children[2]!.textContent).toBe('draft-reply');
    expect(rows[1]!.children[3]!.textContent).toContain('model returned no tool call');
    expect(within(rows[1]!).getByRole('button', { name: 'Step 32' })).toBeTruthy();

    expect(rows[2]!.children[0]!.textContent).toBe('Parked');
    expect(rows[2]!.children[1]!.textContent).toBe('billing-dispute');
    expect(rows[2]!.children[2]!.textContent).toBe('triage');
    expect(within(rows[2]!).getByRole('button', { name: 'Unpark' })).toBeTruthy();
    expect(within(rows[2]!).getByRole('button', { name: 'Raise cap' })).toBeTruthy();
  });

  it('filters needs me by kind and keyword search', () => {
    renderView(appOverviewView());
    const needs = screen.getByRole('region', { name: 'Needs me' });
    const kindGroup = within(needs).getByRole('radiogroup', { name: 'Filter needs me by kind' });
    fireEvent.click(within(kindGroup).getByRole('radio', { name: /Parked 1/ }));
    expect(within(needs).getAllByRole('row').slice(1)).toHaveLength(1);
    expect(within(needs).getByText('billing-dispute')).toBeTruthy();

    fireEvent.click(within(kindGroup).getByRole('radio', { name: /All 3/ }));
    const input = within(needs).getByRole('textbox', { name: 'Filter triage queue' });
    fireEvent.change(input, { target: { value: 'no tool call' } });
    expect(within(needs).getAllByRole('row').slice(1)).toHaveLength(1);
    expect(within(needs).getByText('draft-reply')).toBeTruthy();
  });

  it('clicking a row opens the ?peek=need:<key> Triage Inspector Drawer with full prompt, arguments, context links and Answer with note…', () => {
    const path = '/apps/support/operations?source=mock';
    const { hook, searchHook } = memoryLocation({ path });
    window.history.replaceState(null, '', path);
    render(
      <QueryClientProvider client={new QueryClient()}>
        <Router hook={hook} searchHook={searchHook}>
          <AppOperationsBody view={appOverviewView()} />
          <SearchOut />
        </Router>
      </QueryClientProvider>,
    );
    fireEvent.click(within(screen.getByRole('region', { name: 'Needs me' })).getByText('lookup_order'));
    expect(new URLSearchParams(screen.getByLabelText('address query').textContent!).get('peek')).toBe('need:held:call_7f3a20');

    const drawer = screen.getByRole('dialog', { name: 'lookup_order' });
    expect(within(drawer).getByText('Order A-20481 is past its delivery date; may I ask the carrier for a trace?')).toBeTruthy();
    expect(within(drawer).getByText('A-20481')).toBeTruthy();
    expect(within(drawer).getByText('the operators')).toBeTruthy();
    expect(within(drawer).getByRole('button', { name: 'Answer with note…' })).toBeTruthy();
  });

  it('needs me with nothing waiting shows the calm Clear status without data-waiting', () => {
    renderView({ ...appOverviewView(), needsMe: [] });
    const needs = screen.getByRole('region', { name: 'Needs me' });
    expect(needs.hasAttribute('data-waiting')).toBe(false);
    expect(within(needs).getByText('Clear')).toBeTruthy();
  });

  it('an empty app is quiet: no telemetry deck, no needs me, one quiet line', () => {
    const view = appOverviewView(EMPTY_APP);
    expect(quietOf(view)).toBe(true);
    expect(quietOf(appOverviewView())).toBe(false);
    renderView(view);
    expect(screen.queryByRole('region', { name: 'App telemetry' })).toBeNull();
    expect(screen.queryByRole('region', { name: 'Needs me' })).toBeNull();
    expect(screen.getByText('No sessions today, so nothing spent.')).toBeTruthy();
  });
});

describe('the app Operations on the API source', () => {
  afterEach(() => vi.restoreAllMocks());

  it('reads the node\'s view/overview and draws the page on it: the parked session in the triage ledger', async () => {
    const fetchSpy = vi.spyOn(globalThis, 'fetch').mockImplementation(async () => new Response(JSON.stringify(labels), { status: 200, headers: { 'Content-Type': 'application/json' } }));
    renderAt('?source=api', 'seed-labels');
    expect((await screen.findAllByText(/cap reached: the session cap on steps was reached/)).length).toBeGreaterThan(0);
    expect(screen.queryByRole('alert')).toBeNull();
    expect(new URL(String(fetchSpy.mock.calls[0]![0]), 'http://console.test').pathname).toBe(`/v1/admin/apps/${'seed-labels'}/view/overview`);
  });
});
