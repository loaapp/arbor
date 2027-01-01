// The app's Deployments (Surface Blueprint + Single-Line Ingress Ledger +
// URL-addressable `?peek=ingress:<name>` and `?peek=cli` drawers):
// - unified PageHead with `CLI recipes…` drawer trigger
// - 4-lane `Deployment routing blueprint` (`Callers & triggers → Ingresses → Target revisions → Roots & webhooks`)
// - single-line `Ingresses` ledger table showing protocol/access, target revisions, exposed roots, webhook/schedule health, and live traffic
// - `?peek=ingress:<name>` tabbed inspector drawer (copyable HTTP/A2A endpoints, `<node>` origin placeholder when absent, private notice, exposed roots & role admits, split weights/observed/drift, outbound dead letters, schedules, and CLI operations)
// - `?peek=cli` CLI & Agent Guide drawer with per-ingress selector and coding-agent prompts
// - real API fixture (`view-app-deployments-care.json`) rendering cleanly.
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import care from '../../../data/api/__fixtures__/view-app-deployments-care.json';
import { fireEvent, render, screen, within } from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { Router } from 'wouter';
import { memoryLocation } from 'wouter/memory-location';
import {
  AppDeployments, AppDeploymentsBody, INTRO, NODE, addressLine, addressesOf,
  admitWords, drifts, operationsOf, recipeOf, specWords, whoMayEnter,
} from '../Deployments';
import { resetLiveAppMocks } from '../../../data/mock/app';
import { resetLiveSessionsMocks } from '../../../data/mock/sessions';
import { appDeploymentsView } from '../../../data/mock/deployments';
import type { DeploymentsView } from '../../../data/deploymentsViews';

function renderAt(search: string, name = 'support') {
  const path = `/apps/${name}/deployments${search}`;
  const { hook, searchHook } = memoryLocation({ path });
  window.history.replaceState(null, '', path);
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(
    <QueryClientProvider client={qc}>
      <Router hook={hook} searchHook={searchHook}><AppDeployments name={name} /></Router>
    </QueryClientProvider>,
  );
}

function renderBody(view: DeploymentsView, search = '') {
  const path = `/apps/support/deployments${search}`;
  const { hook, searchHook } = memoryLocation({ path });
  window.history.replaceState(null, '', path);
  return render(<Router hook={hook} searchHook={searchHook}><AppDeploymentsBody view={view} /></Router>);
}

describe('the app Deployments on the mock', () => {
  beforeEach(() => { resetLiveAppMocks(); resetLiveSessionsMocks(); });

  it('the head: eyebrow, app name and steady state, fact line, intro, and CLI recipes drawer button', async () => {
    renderAt('?source=mock');
    const title = await screen.findByRole('heading', { level: 1, name: 'support' });
    const header = title.closest('header')!;
    expect(title.parentElement!.previousElementSibling!.textContent).toBe('App · Deployments');
    expect(within(header).getByText('Serving').closest('[data-pulse]')).toBeNull();
    expect(within(header).getByRole('note').textContent).toBe(INTRO);
    expect(INTRO).toMatch(/^An ingress is a named, fixed way into the app/);
    expect(Array.from(header.querySelectorAll('[data-slot="parts"] > span'), (p) => p.textContent?.replace(/\s+/g, ' ').trim()))
      .toEqual(['environment local', 'ingress latest → r2', '3 ingresses', '2 revisions']);
    expect(within(header).getByRole('button', { name: 'CLI recipes…' })).toBeTruthy();
  });

  it('the surface & routing blueprint: draws callers/schedules, all 3 ingresses with health & draft tags, target revisions, and roots/webhooks', async () => {
    renderAt('?source=mock');
    const bp = await screen.findByRole('region', { name: 'Deployment routing blueprint' });
    expect(within(bp).getByText('Surface & routing blueprint')).toBeTruthy();

    // Col 1: Callers & triggers
    expect(within(bp).getByText('customer')).toBeTruthy();
    expect(within(bp).getByText('employee')).toBeTruthy();
    expect(within(bp).getByText('carrier')).toBeTruthy();
    expect(within(bp).getByText('2 schedules')).toBeTruthy();
    expect(within(bp).getByText('1 failing')).toBeTruthy();

    // Col 2: Ingresses with traffic, draft move, undelivered webhooks, failing schedule
    expect(within(bp).getByRole('button', { name: /latest.*http.*public/i })).toBeTruthy();
    expect(within(bp).getByRole('button', { name: /canary.*http.*private.*draft → r3/i })).toBeTruthy();
    expect(within(bp).getByRole('button', { name: /partners.*A2A.*public/i })).toBeTruthy();
    expect(within(bp).getByText('3 undelivered')).toBeTruthy();
    expect(within(bp).getByText('schedule failing')).toBeTruthy();

    // Col 3: Target revisions
    expect(within(bp).getByRole('link', { name: 'r2' }).getAttribute('href')).toMatch(/\/apps\/support\/revisions\/r2$/);
    expect(within(bp).getByRole('link', { name: 'r1' }).getAttribute('href')).toMatch(/\/apps\/support\/revisions\/r1$/);

    // Col 4: Exposed roots & outbound webhooks
    expect(within(bp).getByText('front')).toBeTruthy();
    expect(within(bp).getByText('archivist')).toBeTruthy();
    expect(within(bp).getByText('billing-hook')).toBeTruthy();
    expect(within(bp).getByText('3 dead')).toBeTruthy();
  });

  it('the single-line ingresses ledger: one row per ingress in order with protocol, access, target, roots, health, and traffic', async () => {
    renderAt('?source=mock');
    const ledger = await screen.findByRole('region', { name: 'Ingresses' });
    const rows = Array.from(ledger.querySelectorAll('tbody tr'));
    expect(rows).toHaveLength(3);

    expect(rows[0]!.textContent).toContain('latest');
    expect(rows[0]!.textContent).toContain('http');
    expect(rows[0]!.textContent).toContain('public');
    expect(rows[0]!.textContent).toContain('system');
    expect(rows[0]!.textContent).toContain('latest → r2');
    expect(rows[0]!.textContent).toContain('front, archivist');
    expect(rows[0]!.textContent).toContain('3 undelivered');
    expect(rows[0]!.textContent).toContain('1 failing sched');

    expect(rows[1]!.textContent).toContain('canary');
    expect(rows[1]!.textContent).toContain('draft → r3');
    expect(rows[1]!.textContent).toContain('private');
    expect(rows[1]!.textContent).toContain('fixed r2');

    expect(rows[2]!.textContent).toContain('partners');
    expect(rows[2]!.textContent).toContain('A2A');
    expect(rows[2]!.textContent).toContain('fixed r1');
  });

  it('clicking an ingress opens ?peek=ingress:<name> with copyable HTTP / A2A endpoints, roots & roles, hooks & schedules, and CLI tabs', async () => {
    renderAt('?source=mock');
    const ledger = await screen.findByRole('region', { name: 'Ingresses' });
    const ORIGIN = appDeploymentsView().origin!;

    // Inspect latest (HTTP + outbound webhook + schedules)
    fireEvent.click(within(ledger).getAllByRole('button', { name: 'Endpoints →' })[0]!);
    const dialog = await screen.findByRole('dialog');
    expect(within(dialog).getByRole('heading', { name: 'latest' })).toBeTruthy();
    expect(within(dialog).getByText('The public web chat, on the newest revision.')).toBeTruthy();
    expect(within(dialog).getByText(/^This ingress points at the revision labelled/).textContent)
      .toBe('This ingress points at the revision labelled latest, currently r2 (release 0.1.0-dev.1).');

    const latestEndpoints = Array.from(within(dialog).getByRole('list', { name: 'How to reach latest' }).querySelectorAll('code'), (c) => c.textContent);
    expect(latestEndpoints).toEqual([
      `POST ${ORIGIN}/v1/apps/support/ingress/latest/sessions {"root": "front"}`,
      `POST ${ORIGIN}/v1/apps/support/ingress/latest/roots/front/instances {"session": "<session>", "key": "<key>"}`,
    ]);
    expect(dialog.textContent).not.toContain(NODE);
    expect(within(dialog).getByText(/schedules & services only/)).toBeTruthy();
    expect(dialog.textContent).toMatch(/r1 → r2 3d ago by richard/);

    // Switch to Hooks & schedules tab
    fireEvent.click(within(dialog).getByRole('radio', { name: /Hooks & schedules/ }));
    expect(within(dialog).getByText('billing-hook')).toBeTruthy();
    expect(within(dialog).getByText(/3 deliveries dead-lettered/)).toBeTruthy();
    const schedList = within(dialog).getByRole('list', { name: 'Schedules' });
    expect(schedList.textContent).toContain('daily-digest');
    expect(schedList.textContent).toContain('stale-check');
    expect(schedList.textContent).toContain('unavailable.model');
    expect(within(dialog).getByRole('link', { name: 'Settings' }).getAttribute('href')).toMatch(/\/apps\/support\/settings$/);

    // Inspect canary (private + staged draft) via URL
    fireEvent.click(within(ledger).getAllByRole('button', { name: 'Endpoints →' })[1]!);
    expect(await within(dialog).findByRole('heading', { name: 'canary' })).toBeTruthy();
    expect(within(dialog).getByText(/Private: only operators and services may open sessions here/)).toBeTruthy();
    expect(within(dialog).getByRole('link', { name: 'Moves to r3 →' }).getAttribute('href')).toMatch(/\/apps\/support\/revisions$/);

    // Inspect partners (A2A endpoints)
    fireEvent.click(within(ledger).getAllByRole('button', { name: 'Endpoints →' })[2]!);
    expect(await within(dialog).findByRole('heading', { name: 'partners' })).toBeTruthy();
    const partnerEndpoints = Array.from(within(dialog).getByRole('list', { name: 'How to reach partners' }).querySelectorAll('code'), (c) => c.textContent);
    expect(partnerEndpoints).toEqual([
      `GET ${ORIGIN}/v1/apps/support/ingress/partners/roots/front/agent-card.json`,
      `POST ${ORIGIN}/v1/apps/support/ingress/partners/roots/front/a2a`,
    ]);
  });

  it('the CLI recipes… header button opens ?peek=cli with per-ingress tabs and coding-agent prompts', async () => {
    renderAt('?source=mock');
    const title = await screen.findByRole('heading', { level: 1, name: 'support' });
    fireEvent.click(within(title.closest('header')!).getByRole('button', { name: 'CLI recipes…' }));

    const dialog = await screen.findByRole('dialog');
    expect(within(dialog).getByRole('heading', { name: 'Manage ingresses' })).toBeTruthy();

    // latest is a system ingress: 5 operations, never removed
    expect(within(dialog).getAllByRole('group', { name: 'Ask your coding agent' })).toHaveLength(5);
    expect(within(dialog).queryByText('Remove it')).toBeNull();
    expect(dialog.querySelector('details code')!.textContent).toBe('arbor ingress set latest --env local --revision 1');

    // Switch to canary: non-system ingress includes Remove it with --yes
    fireEvent.click(within(dialog).getByRole('radio', { name: 'canary' }));
    expect(within(dialog).getAllByRole('group', { name: 'Ask your coding agent' })).toHaveLength(6);
    expect(within(dialog).getByText('Remove it')).toBeTruthy();
    expect(within(dialog).getAllByText('arbor ingress rm canary --env local --yes').length).toBeGreaterThan(0);
  });
});

describe('a split, drawn', () => {
  it('marks split drift in the blueprint, ledger row, and inspector drawer', async () => {
    const base = appDeploymentsView();
    const canary = base.ingresses[1]!;
    const view: DeploymentsView = {
      ...base,
      ingresses: [{
        ...canary,
        target: { kind: 'split', routes: [
          { revision: 'r2', release: '0.1.0-dev.1', weight: 0.5, observed: 0.69 },
          { via: 'stable', revision: 'r1', release: '0.1.0-dev.0', weight: 0.5, observed: 0.31 },
        ] },
      }],
    };
    renderBody(view, '?peek=ingress:canary');

    const bp = screen.getByRole('region', { name: 'Deployment routing blueprint' });
    expect(within(bp).getByText('split drift')).toBeTruthy();

    const ledger = screen.getByRole('region', { name: 'Ingresses' });
    expect(ledger.querySelector('[data-drift]')).not.toBeNull();
    expect(ledger.textContent).toContain('50% (69% obs)');
    expect(ledger.textContent).toContain('50% (31% obs)');

    const dialog = await screen.findByRole('dialog');
    expect(within(dialog).getByText(/^This ingress splits new sessions/).textContent)
      .toBe('This ingress splits new sessions: 50 % to r2 (release 0.1.0-dev.1) and 50 % to the label stable, now r1 (release 0.1.0-dev.0).');
    expect(within(dialog).getAllByText('observed share off weight').length).toBeGreaterThan(0);

    fireEvent.click(within(dialog).getByRole('radio', { name: 'CLI recipes' }));
    expect(within(dialog).getByText(/arbor ingress set canary --env \S+ --split r2=50,stable=50 --public/)).toBeTruthy();
  });
});

describe('the words', () => {
  it('a role\'s admits, who may enter, a spec, the drift rule, the recipe', () => {
    expect(admitWords({ role: 'carrier', admits: [{ audience: 'partner', attrs: { org: 'carrier' } }] })).toBe('the partner audience with org carrier');
    expect(admitWords({ role: 'x', admits: [{ audience: 'customer' }, { attrs: { team: 'ops' } }] })).toBe('the customer audience, or anyone with team ops');
    expect(admitWords(undefined)).toBe('admits no one');
    const v = appDeploymentsView();
    expect(whoMayEnter(v.ingresses[0]!)).toEqual([{ role: 'customer', root: 'front' }, { role: 'employee', root: 'front' }]);
    expect(specWords({ cron: '0 6 * * *' })).toBe('0 6 * * * UTC');
    expect(specWords({ every: '15m' })).toBe('every 15m');
    expect(drifts({ revision: 'r2', release: 'x', weight: 0.5, observed: 0.58 })).toBe(false);
    expect(drifts({ revision: 'r2', release: 'x', weight: 0.5, observed: 0.62 })).toBe(true);
    expect(drifts({ revision: 'r2', release: 'x' })).toBe(false);
    expect(recipeOf(v.ingresses[2]!, 'prod')).toBe('arbor ingress set partners --env prod --revision 1');
  });

  it('the addresses, as the route table has them', () => {
    const http = { name: 'web chat', kind: 'http' as const, entrances: { all: true, roots: [{ root: 'desk', kind: 'agent' as const }] } };
    expect(addressesOf('my app', http).map((a) => addressLine(a))).toEqual([`POST ${NODE}/v1/apps/my%20app/ingress/web%20chat/sessions {"root": "desk"}`]);
    expect(addressesOf('my app', http).map((a) => addressLine(a, 'https://node.example'))).toEqual([`POST https://node.example/v1/apps/my%20app/ingress/web%20chat/sessions {"root": "desk"}`]);
    expect(addressesOf('a', { ...http, kind: 'a2a' }).map((x) => `${x.method} ${x.path}`)).toEqual(['GET /v1/apps/a/ingress/web%20chat/roots/desk/agent-card.json', 'POST /v1/apps/a/ingress/web%20chat/roots/desk/a2a']);
  });

  it('every operation\'s prompt names the app, the ingress and the environment, and points at the CLI and its docs', () => {
    const v = appDeploymentsView();
    for (const ing of v.ingresses) {
      for (const o of operationsOf('support', 'local', ing, 2)) {
        expect(o.prompt).toMatch(/Arbor app support/);
        expect(o.prompt).toMatch(/the local environment/);
        expect(o.prompt).toMatch(/arbor docs/);
        if (o.title !== 'Add an ingress') expect(o.prompt).toContain(`ingress ${ing.name}`);
      }
    }
  });
});

describe('the app Deployments on the API source', () => {
  afterEach(() => vi.restoreAllMocks());

  it('reads the node\'s view/deployments, renders the blueprint + ledger, and shows <node> placeholder in the inspector when origin is absent', async () => {
    const fetchSpy = vi.spyOn(globalThis, 'fetch').mockImplementation(async () => new Response(JSON.stringify(care), { status: 200, headers: { 'Content-Type': 'application/json' } }));
    renderAt('?source=api&peek=ingress:latest', 'care');

    const bp = await screen.findByRole('region', { name: 'Deployment routing blueprint' });
    expect(screen.queryByRole('alert')).toBeNull();
    expect(within(bp).getByText('front')).toBeTruthy();

    const dialog = await screen.findByRole('dialog');
    expect(within(dialog).getByText(/^This ingress points at the revision labelled/).textContent).toMatch(/labelled latest, currently r3 \(release 0\.1\.0-dev\.2\)\.$/);
    const roots = within(dialog).getByRole('list', { name: 'Roots reached through latest' });
    expect(roots.textContent).toMatch(/front.*admits user/);
    expect(within(dialog).queryByText(/^Who may take part, by the app's roles/)).toBeNull();
    expect(within(dialog).getByText(/<node> is your node's address/)).toBeTruthy();

    fireEvent.click(within(dialog).getByRole('radio', { name: 'CLI recipes' }));
    expect(within(dialog).getByText('arbor ingress set latest --env local --label latest --private')).toBeTruthy();
    const careApp = 'care';
    expect(new URL(String(fetchSpy.mock.calls[0]![0]), 'http://console.test').pathname).toBe(`/v1/admin/apps/${careApp}/view/deployments`);
  });
});
