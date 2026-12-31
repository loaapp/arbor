// The app's Overview as an operator meets it: the introduction band (the name, its state, the fact line, the app's own
// summary, its one verb), the operations bar under it and its link to Operations, the framed README / Runbook on the
// left, and the compact App specification rail on the right (Ingresses, Actors, Participants, Guardrails & Config),
// with URL-addressable ?peek= drawers for actors, roles, guardrails setup, and Open a session, plus ?help= reference
// drawers; on the API source, the page on a body a real node sent. Also covers the preserved AppBlueprint diagram.
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import labels from '../../../data/api/__fixtures__/app-overview-seed-labels.json';
import { fireEvent, render, screen, within } from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { Router, useSearch } from 'wouter';
import { memoryLocation } from 'wouter/memory-location';
import { AppOverview, AppOverviewBody, INTRO } from '../Overview';
import { AppBlueprint } from '../AppBlueprint';
import { actorLine, useAboutParts } from '../aboutParts';
import { parseBundle } from '../bundleSpec';
import { appOverviewView, resetLiveAppMocks } from '../../../data/mock/app';
import type { AppOverviewView } from '../../../data/appViews';

// a source an earlier test stored would be written into the address (data/source.ts), over this file's memory location: each test starts with none
beforeEach(() => { try { window.localStorage.removeItem('arbor.source'); } catch { /* storage off */ } });

function renderAt(search: string, name = 'support') {
  const { hook, searchHook } = memoryLocation({ path: `/apps/${name}${search}` });
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(
    <QueryClientProvider client={qc}>
      <Router hook={hook} searchHook={searchHook}><AppOverview name={name} /></Router>
    </QueryClientProvider>,
  );
}

function renderView(view: AppOverviewView, search = '') {
  const { hook, searchHook } = memoryLocation({ path: `/apps/${view.head.name}${search}` });
  return render(<QueryClientProvider client={new QueryClient()}><Router hook={hook} searchHook={searchHook}><AppOverviewBody view={view} /></Router></QueryClientProvider>);
}

/** The address's query string, drawn so a test can read what a click wrote into it. */
function Search() { return <output aria-label="address query">{useSearch()}</output>; }

const part = (name: string | RegExp) => screen.getByRole('group', { name });

describe('the app Overview on the mock', () => {
  beforeEach(() => resetLiveAppMocks());

  it('the introduction: the name and its steady state, the fact line in words, the app\'s own summary, its one verb, no money', async () => {
    renderAt('?source=mock');
    const band = await screen.findByRole('region', { name: 'Introduction' });
    const title = within(band).getByRole('heading', { level: 1, name: 'support' });
    // serving is the healthy steady state: a steady dot, no pulse
    expect(within(band).getByText('Serving').closest('[data-pulse]')).toBeNull();
    // an app is named, not numbered: no id tag in the title row
    expect(title.closest('span[class*="title"]')!.querySelector('button')).toBeNull();
    const line = band.querySelector('p')!;
    expect(Array.from(line.querySelectorAll(':scope > span > span > span'), (p) => p.textContent))
      .toEqual(['environment local', 'ingress latest → r2', 'published 3d ago by richard', '2 revisions', '3 releases', expect.stringMatching(/^since [A-Z][a-z]{2} \d+$/)]);
    expect(line.querySelector('[class*="mono"]')).toBeNull();
    // the card's one verb; Deploy, Publish and Pause are not here
    expect(within(band).getAllByRole('button').map((b) => b.textContent)).toEqual(['Open a session']);
    // what the app is: the summary the node serves (head.summary: here the README's first sentence), not generic copy
    expect(within(band).getByText('Support answers a store\'s customers about their orders: where a parcel is, a refund, a changed address.')).toBeTruthy();
    expect(band.textContent).not.toContain('$0.');
  });

  it('with no summary served the band says the generic sentence', () => {
    const view = appOverviewView();
    const { summary: _s, ...head } = view.head;
    renderView({ ...view, head });
    expect(within(screen.getByRole('region', { name: 'Introduction' })).getByText(INTRO)).toBeTruthy();
  });

  it('the bar sits under the band: needs you with the oldest named, spend today with its hours, sessions, steps and errors, and its link to Operations', async () => {
    renderAt('?source=mock');
    const band = await screen.findByRole('region', { name: 'Introduction' });
    const bar = screen.getByRole('link', { name: 'Operations' });
    expect(band.compareDocumentPosition(bar) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
    expect(bar.getAttribute('href')).toMatch(/\/apps\/support\/operations$/);
    const text = bar.textContent!;
    expect(text).toContain('3 need you');
    expect(text).toContain('oldest: parked in billing-dispute, 58m ago');
    expect(within(bar).getByText('Spend today')).toBeTruthy();
    expect(text).toContain('$0.1536');
    // only spend has a graph: the view serves no series for sessions or steps
    const graphs = within(bar).getAllByRole('img');
    expect(graphs).toHaveLength(1);
    expect(graphs[0]!.getAttribute('aria-labelledby')).toBeTruthy();
    expect(graphs[0]!.querySelector('title')!.textContent).toBe('spend by the hour today');
    expect(graphs[0]!.querySelectorAll('rect')).toHaveLength(17);
    expect(graphs[0]!.querySelectorAll('rect[data-now]')).toHaveLength(1);
    expect(text).toContain('12 live · 23 opened today');
    expect(text).toMatch(/1\.8\/s · 1\.5% errors/);
    expect(text).toContain('Operations →');
  });

  it('the bar with nothing waiting says so and names no oldest', () => {
    renderView({ ...appOverviewView(), needsMe: [] });
    const bar = screen.getByRole('link', { name: 'Operations' });
    expect(bar.textContent).toContain('Nothing needs you');
    expect(bar.textContent).not.toContain('oldest');
  });

  it('the README opens the left column inside the About card, without repeating the intro sentence or duplicate app title', async () => {
    renderAt('?source=mock');
    await screen.findByRole('region', { name: 'Introduction' });
    expect(screen.queryByText(/Capability sheet/)).toBeNull();
    const about = screen.getByRole('region', { name: 'About' });
    expect(within(about).getByText('front', { selector: 'strong' })).toBeTruthy();
    expect(within(about).getByRole('columnheader', { name: 'Who approves' })).toBeTruthy();
    expect(within(about).getByRole('link', { name: 'the support runbook' }).getAttribute('rel')).toBe('noopener noreferrer');
    expect(within(about).queryByText(/^Support answers a store/)).toBeNull();
    expect(within(about).getByText('A person approves anything that changes an order.')).toBeTruthy();
  });

  it('the right specification rail follows the About column with Ingresses, Actors, Participants, and Guardrails & Config', () => {
    renderView(appOverviewView());
    const about = screen.getByRole('region', { name: 'About' });
    const rail = screen.getByRole('complementary', { name: 'App specification' });
    expect(about.compareDocumentPosition(rail) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();

    // Ingresses block with link to Deployments
    const ingresses = within(rail).getByRole('group', { name: 'Ingresses' });
    expect(within(ingresses).getByRole('link', { name: /Deployments/ }).getAttribute('href')).toMatch(/\/apps\/support\/deployments$/);
    expect(within(ingresses).getByRole('link', { name: 'latest' })).toBeTruthy();
    expect(within(ingresses).getByRole('link', { name: 'canary' })).toBeTruthy();
    expect(within(ingresses).getByRole('link', { name: 'partners' })).toBeTruthy();

    // Actors block: every actor chip carries its KindMark SVG and name
    const actors = within(rail).getByRole('group', { name: 'Actors' });
    const chips = within(actors).getAllByRole('button').filter((b) => !b.getAttribute('aria-label')?.startsWith('About'));
    expect(chips.map((c) => c.textContent)).toEqual(['front', 'archivist', 'triage', 'lookup-order', 'draft-reply']);
    for (const c of chips) expect(c.querySelector('svg')).not.toBeNull();

    // Participants block
    const participants = within(rail).getByRole('group', { name: 'Participants' });
    expect(within(participants).getByText('customer')).toBeTruthy();
    expect(within(participants).getByText('employee')).toBeTruthy();

    // Guardrails & Config summary
    const guardrails = within(rail).getByRole('group', { name: 'Guardrails and configuration' });
    expect(guardrails.textContent).toContain('$0.10 / session');
    expect(guardrails.textContent).toContain('Unpartitioned');
    expect(guardrails.textContent).toContain('All met');
    expect(guardrails.textContent).toContain('2 keys · 1 prompt');
  });

  it('clicking an actor chip opens ?peek=actor:<name> with placement, spawn traversal, human approval gates and bound prompts', () => {
    const { hook, searchHook } = memoryLocation({ path: '/apps/support?source=mock' });
    render(<QueryClientProvider client={new QueryClient()}><Router hook={hook} searchHook={searchHook}><AppOverviewBody view={appOverviewView()} /><Search /></Router></QueryClientProvider>);
    fireEvent.click(within(part('Actors')).getByRole('button', { name: /triage/ }));
    expect(new URLSearchParams(screen.getByLabelText('address query').textContent!).get('peek')).toBe('actor:triage');
    const drawer = screen.getByRole('dialog', { name: 'triage' });
    expect(within(drawer).getByText('Looks the order up and drafts the reply a person approves.')).toBeTruthy();
    expect(within(drawer).getByText('template, spawned by front')).toBeTruthy();
    expect(within(drawer).getByText(/approves lookup_order, issue_refund/)).toBeTruthy();
    expect(within(drawer).getByText('triage.instructions')).toBeTruthy();
    expect(within(drawer).getByText('from the store, version 3')).toBeTruthy();
    // traversing up to parent actor updates ?peek=actor:front
    fireEvent.click(within(drawer).getByRole('button', { name: /front/ }));
    expect(new URLSearchParams(screen.getByLabelText('address query').textContent!).get('peek')).toBe('actor:front');
    expect(screen.getByRole('dialog', { name: 'front' })).toBeTruthy();
  });

  it('clicking a participant role opens ?peek=role:<name> with join and approval rules', () => {
    const { hook, searchHook } = memoryLocation({ path: '/apps/support?source=mock' });
    render(<QueryClientProvider client={new QueryClient()}><Router hook={hook} searchHook={searchHook}><AppOverviewBody view={appOverviewView()} /><Search /></Router></QueryClientProvider>);
    fireEvent.click(within(part('Participants')).getByRole('button', { name: /employee/ }));
    expect(new URLSearchParams(screen.getByLabelText('address query').textContent!).get('peek')).toBe('role:employee');
    const drawer = screen.getByRole('dialog', { name: 'employee' });
    expect(within(drawer).getByText('Joins existing session at triage')).toBeTruthy();
    expect(within(drawer).getByText('lookup_order, issue_refund')).toBeTruthy();
  });

  it('Inspect… on Guardrails & Config opens ?peek=setup with session policy, requirements, config overrides and store prompts', () => {
    const { hook, searchHook } = memoryLocation({ path: '/apps/support?source=mock' });
    render(<QueryClientProvider client={new QueryClient()}><Router hook={hook} searchHook={searchHook}><AppOverviewBody view={appOverviewView()} /><Search /></Router></QueryClientProvider>);
    fireEvent.click(within(part('Guardrails and configuration')).getByRole('button', { name: 'Inspect…' }));
    expect(new URLSearchParams(screen.getByLabelText('address query').textContent!).get('peek')).toBe('setup');
    const drawer = screen.getByRole('dialog', { name: 'Guardrails, config & prompts' });
    expect(within(drawer).getByText(/Nothing to provide/)).toBeTruthy();
    expect(within(drawer).getByText('role.customer')).toBeTruthy();
    expect(within(drawer).getByText('app.budget.session_micros')).toBeTruthy();
    expect(within(drawer).getByText('triage.instructions')).toBeTruthy();
  });

  it('no release line: the release and revision the sheet reads are not on the Overview', () => {
    renderView(appOverviewView());
    expect(screen.queryByRole('link', { name: '0.1.0-dev.1' })).toBeNull();
    expect(screen.queryByText('Release')).toBeNull();
  });

  it('an app\'s markup is text, never HTML; an app with nothing published says so', () => {
    const view = appOverviewView();
    const markdown = '# Capability sheet: x\n\n## About\n\nHello <img src=x onerror=alert(1)> **there**\n\nMore <script>alert(1)</script> text.\n';
    const { container, unmount } = renderView({ ...view, head: { ...view.head, summary: 'Hello <img src=x onerror=alert(1)> there' }, sheet: { markdown, release: '1' } });
    expect(Array.from(container.querySelectorAll('img, script'))).toEqual([]);
    expect(within(screen.getByRole('region', { name: 'Introduction' })).getByText(/<img src=x onerror=alert\(1\)>/)).toBeTruthy();
    expect(screen.getByText(/<script>alert\(1\)<\/script>/)).toBeTruthy();
    unmount();
    renderView({ ...view, sheet: undefined });
    expect(screen.getByText('Nothing is published yet, so there is nothing to describe.')).toBeTruthy();
  });

  it('a sheet the node could not read draws no columns, but the band and the bar stay', () => {
    renderView({ ...appOverviewView(), sheetUnread: true });
    expect(screen.getByRole('region', { name: 'Introduction' })).toBeTruthy();
    expect(screen.getByRole('link', { name: 'Operations' })).toBeTruthy();
    expect(screen.queryByRole('complementary', { name: 'App specification' })).toBeNull();
  });

  it('an actor\'s line drops the kind its mark shows', () => {
    expect(actorLine({ label: 'front', text: 'agent · exposed root', cells: [{ key: 'kind', value: 'agent' }] })).toBe('exposed root');
    expect(actorLine({ label: 'x', text: 'template', cells: [] })).toBe('template');
  });

  it('a section\'s help button opens its reference in a drawer by ?help=, and closing it clears the key', () => {
    const { hook, searchHook } = memoryLocation({ path: '/apps/support?source=mock' });
    render(<QueryClientProvider client={new QueryClient()}><Router hook={hook} searchHook={searchHook}><AppOverviewBody view={appOverviewView()} /><Search /></Router></QueryClientProvider>);
    expect(screen.queryByRole('dialog')).toBeNull();
    fireEvent.click(within(part('Actors')).getByRole('button', { name: 'About Actors' }));
    const drawer = screen.getByRole('dialog', { name: 'Actors' });
    expect(within(drawer).getByText(/An actor is the app's basic unit/)).toBeTruthy();
    expect(within(drawer).getByText('instanced')).toBeTruthy();
    expect(new URLSearchParams(screen.getByLabelText('address query').textContent!).get('help')).toBe('actors');
    fireEvent.click(within(drawer).getByRole('button', { name: /close/i }));
    expect(screen.queryByRole('dialog')).toBeNull();
    expect(new URLSearchParams(screen.getByLabelText('address query').textContent!).get('help')).toBeNull();
  });

  it('?help= in the address opens that topic', () => {
    renderView(appOverviewView(), '?help=deployments');
    expect(screen.getByRole('dialog', { name: 'Recent deployments' })).toBeTruthy();
  });

  it('?help=nothing opens no drawer', () => {
    renderView(appOverviewView(), '?help=nothing');
    expect(screen.queryByRole('dialog')).toBeNull();
  });

  it('?peek=open opens the Open a session form: an ingress and a root, then the verb logs its route', () => {
    const info = vi.spyOn(console, 'info').mockImplementation(() => {});
    renderView(appOverviewView(), '?peek=open');
    const drawer = screen.getByRole('dialog', { name: 'Open a session in support' });
    const ingress = within(drawer).getByRole('radiogroup', { name: 'Ingress' });
    expect(within(ingress).getAllByRole('radio').map((r) => r.textContent)).toEqual(['latest', 'canary', 'partners']);
    expect(within(ingress).getByRole('radio', { name: 'latest' }).getAttribute('aria-checked')).toBe('true');
    fireEvent.click(within(ingress).getByRole('radio', { name: 'partners' }));
    expect(within(drawer).getByText('a2a · private · → r2')).toBeTruthy();
    fireEvent.click(within(drawer).getByRole('button', { name: 'Open session' }));
    expect(info).toHaveBeenCalledWith('[console] open a session → sessions.open', { app: 'support', ingress: 'partners', root: 'front' });
    info.mockRestore();
  });

  it('any name renders the mock app under it', async () => {
    renderAt('?source=mock', 'cairn');
    expect(await screen.findByRole('heading', { level: 1, name: 'cairn' })).toBeTruthy();
  });
});

describe('the preserved AppBlueprint schematic component', () => {
  it('renders ingresses, participant roles, root and spawned actors, and dispatches actor click callbacks', () => {
    const view = appOverviewView();
    const onActor = vi.fn();
    function Harness() {
      const parts = useAboutParts(view)!;
      const bundle = parseBundle(view, parts);
      return <AppBlueprint appName={view.head.name} ingresses={view.ingresses} bundle={bundle} onActor={onActor} />;
    }
    const { hook, searchHook } = memoryLocation({ path: '/apps/support' });
    render(<Router hook={hook} searchHook={searchHook}><Harness /></Router>);
    const deck = screen.getByRole('region', { name: 'App architecture blueprint' });
    expect(within(deck).getByText('employee gate (2)')).toBeTruthy();
    fireEvent.click(within(deck).getByRole('button', { name: /lookup-order/ }));
    expect(onActor).toHaveBeenCalledWith('lookup-order');
  });
});

describe('the app Overview on the API source', () => {
  afterEach(() => vi.restoreAllMocks());

  it('reads the node\'s view/overview and draws the Spec Rail on it: the README\'s first sentence the intro, the actors in the specification rail', async () => {
    const fetchSpy = vi.spyOn(globalThis, 'fetch').mockImplementation(async () => new Response(JSON.stringify(labels), { status: 200, headers: { 'Content-Type': 'application/json' } }));
    renderAt('?source=api', 'seed-labels');
    const band = await screen.findByRole('region', { name: 'Introduction' });
    expect(screen.queryByRole('alert')).toBeNull();
    expect(within(band).getByText('The first agent, and a label.')).toBeTruthy();
    expect(within(screen.getByRole('complementary', { name: 'App specification' })).getByRole('group', { name: 'Actors' })).toBeTruthy();
    expect(screen.queryByText(/Capability sheet/)).toBeNull();
    expect(new URL(String(fetchSpy.mock.calls[0]![0]), 'http://console.test').pathname).toBe(`/v1/admin/apps/${'seed-labels'}/view/overview`);
  });
});
