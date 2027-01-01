/*
 * The environment's Settings (docs/2026-11-07-design-console-pages.md §3.6): Administer the
 * environment. Consolidated 5-Tab Workbench:
 *
 *   1. Models & Pricing (`models`, also answering `providers` & `prices`):
 *      2-column Model Provider cards (click to inspect models, headers, and CLI
 *      commands in a drawer) above the filterable single-line Prices table.
 *   2. Connections (`connections`, also answering `recipes`):
 *      Slim 1-line Callback URL bar + top-right `+ Add recipe` + 2-column
 *      Connector cards opening the Recipe drawer (with Delete in the drawer's
 *      quiet danger footer).
 *   3. Secrets (`secrets`):
 *      Single-line Vault Ledger with copyable `secret:<name>` references,
 *      inline Rotate/Delete, and top-right `+ Add secret` drawer.
 *   4. Access (`access`):
 *      Single-line Audiences table + 2-column People | Pending invites split.
 *   5. Runtime (`runtime`, also answering `tunables`, `modules`, `reference`):
 *      Single-line Tunables table (`All | Modified` filter + click-to-peek
 *      Tunable drawer with node drift and CLI commands) above Modules &
 *      Runtime feature flags.
 */
import { useEffect, useMemo, useState, type FormEvent, type ReactNode } from 'react';
import { useParams } from 'wouter';
import {
  Button, ChangeGuide, CodeList, Command, CopyButton, Cyanotype,
  Drawer, DrawerBody, DrawerFact, DrawerFacts, DrawerFoot, DrawerForm, DrawerHead, DrawerSection,
  Field, Icon, Label, PageHead, PageIntro, Segmented, Status, TabPanel, Tabs, Tag, Text, TextInput, Time, Title,
  type StatusTone, type TabItem,
} from '../..';
import { Copy, Plus, Rotate, Search, Secret, Trash } from '../../icons';
import { formatDuration, formatRelative } from '../../values/format';
import { useQueryState } from '../../console/query';
import { useView } from '../../data/useView';
import { useSource } from '../../data/source';
import { envSettingsLoaders } from '../../data/settings';
import { planeWrites, recipesLoaders, secretsLoaders } from '../../data/plane';
import { ENV_SCOPE, mayRegister, recipeState, SECRET_NAME, type Recipe, type RecipesView, type SecretRecord, type SecretsView } from '../../data/planeViews';
import type { EnvPriceRow, EnvProvider, EnvSettingsView, EnvTunable } from '../../data/settingsViews';
import { ViewFailed, ViewLoading } from '../../console/ViewState';
import { RecipeForm, callbackLine } from '../settings/Recipes';
import { putRefusal } from '../settings/Secrets';
import { Confirmed, refusalOf, useRefresh } from '../settings/common';
import s from './Settings.module.css';

export function EnvSettings() {
  const q = useView(['env.settings'], envSettingsLoaders);
  const recipesQ = useView(['plane.recipes'], recipesLoaders);
  const secretsQ = useView(['plane.secrets', ENV_SCOPE, false], secretsLoaders(ENV_SCOPE, false));
  const { '*': child } = useParams<{ '*'?: string }>();
  if (q.isPending) return <ViewLoading what="the settings" />;
  if (q.isError) return <ViewFailed what="The environment's settings" error={q.error} source={q.source} />;
  return (
    <EnvSettingsBody
      view={q.data}
      child={child}
      recipes={recipesQ.data}
      recipesPending={recipesQ.isPending}
      recipesError={recipesQ.isError ? { error: recipesQ.error, source: recipesQ.source } : undefined}
      secrets={secretsQ.data}
      secretsPending={secretsQ.isPending}
      secretsError={secretsQ.isError ? { error: secretsQ.error, source: secretsQ.source } : undefined}
    />
  );
}

/** The five workbench tabs, in order, each the canonical `?tab=` value. */
export const TABS = ['models', 'connections', 'secrets', 'access', 'runtime'] as const;
export type TabName = (typeof TABS)[number];

const TAB_LABEL: Record<TabName, string> = {
  models: 'Models & Pricing',
  connections: 'Connections',
  secrets: 'Secrets',
  access: 'Access',
  runtime: 'Runtime',
};

/** Legacy & deep-link section names mapped onto the 5 workbench tabs. */
const PATH_TAB: Record<string, { tab: TabName; kind?: 'provider' | 'tunable' }> = {
  models: { tab: 'models' },
  providers: { tab: 'models', kind: 'provider' },
  prices: { tab: 'models' },
  connections: { tab: 'connections' },
  recipes: { tab: 'connections' },
  secrets: { tab: 'secrets' },
  access: { tab: 'access' },
  runtime: { tab: 'runtime' },
  tunables: { tab: 'runtime', kind: 'tunable' },
  modules: { tab: 'runtime' },
  reference: { tab: 'runtime' },
};

/** A path under /settings (`providers/anthropic`, `tunables/runtime.lease_ttl`, `reference`) as the tab and row it names. */
export function targetOf(child: string | undefined): { tab?: TabName; kind?: 'provider' | 'tunable'; row?: string } {
  const [first, second] = (child ?? '').split('/').filter(Boolean).map(decodeURIComponent);
  const hit = first ? PATH_TAB[first] : undefined;
  if (!hit) return {};
  return {
    tab: hit.tab,
    ...(hit.kind ? { kind: hit.kind } : {}),
    ...(second ? { row: second } : {}),
  };
}

/** The tab by the query (including deep-link aliases like `?tab=prices` or `?tab=tunables`), else the path's, else `models`. */
export function tabOf(query: string | null, child: string | undefined): TabName {
  if (query && PATH_TAB[query]) return PATH_TAB[query]!.tab;
  return targetOf(child).tab ?? 'models';
}

/** The search: every word of the box in the row's text, case aside. */
export function matcher(find: string): (...parts: (string | undefined)[]) => boolean {
  const words = find.toLowerCase().split(/\s+/).filter(Boolean);
  return (...parts) => {
    if (words.length === 0) return true;
    const hay = parts.filter(Boolean).join(' ').toLowerCase();
    return words.every((w) => hay.includes(w));
  };
}
type Match = ReturnType<typeof matcher>;

const PEEK = 'peek';
const SOON_MS = 24 * 60 * 60 * 1000;
const plural = (n: number, one: string, many: string = `${one}s`) => `${n} ${n === 1 ? one : many}`;

/** A counter that names what it counts and matches what is listed: `3 model providers`, `2 of 4 model providers`. */
export function counterWords(shown: number, total: number, one: string, many: string = `${one}s`): string {
  return shown === total ? plural(total, one, many) : `${shown} of ${plural(total, one, many)}`;
}

/** A price per million tokens: `$3`, `$0.10`, `free`. */
export const perMillion = (v: number) => (v === 0 ? 'free' : `$${v < 1 ? v.toFixed(2) : String(Math.round(v * 100) / 100)}`);

const FROM_WORD: Record<EnvPriceRow['from'], string> = {
  sheet: 'sheet',
  'built-in': 'built-in',
  provider: 'provider',
  unpriced: 'unpriced',
};

const API_WORD: Record<EnvProvider['api'], string> = {
  responses: 'responses',
  chat: 'chat',
  anthropic: 'anthropic',
};

const FROM_ROW: Record<EnvSettingsView['access']['audiences'][number]['from'], string> = {
  default: 'defaults',
  flag: '--audience-scopes',
  reserved: 'reserved',
};

const RECIPE_STATE: Record<ReturnType<typeof recipeState>, { tone: StatusTone; word: string }> = {
  ready: { tone: 'ok', word: 'Ready' },
  'shipped template': { tone: 'warn', word: 'Shipped template' },
  incomplete: { tone: 'warn', word: 'Incomplete' },
};

const providerRows = (v: EnvSettingsView, m: Match) =>
  v.providers.filter((p) => m(p.name, p.api, p.host, p.baseRef, p.credential, p.note, ...p.models.map((x) => x.id)));
const priceRows = (v: EnvSettingsView, m: Match) =>
  v.prices.rows.filter((r) => m(r.provider, r.model, FROM_WORD[r.from]));
const audienceRows = (v: EnvSettingsView, m: Match) =>
  v.access.audiences.filter((x) => m(x.audience, ...x.scopes, x.operator ? 'operator' : ''));
const identityRows = (v: EnvSettingsView, m: Match) =>
  v.access.identities.filter((i) => m(i.subject, i.name, i.audience, ...Object.entries(i.attributes ?? {}).flat()));
const inviteRows = (v: EnvSettingsView, m: Match) =>
  v.access.invites.filter((i) => m(i.subject, i.name, i.audience, 'invite pending'));
const tunableRows = (v: EnvSettingsView, m: Match) =>
  v.tunables.rows.filter((t) => m(t.key, t.value, t.description, t.set ? 'set' : ''));
const moduleRows = (v: EnvSettingsView, m: Match) =>
  v.reference.modules.filter((x) => m(x.name, x.what, x.kind));

/** How many items match in each of the 5 workbench tabs. */
export function countsOf(
  v: EnvSettingsView,
  m: Match,
  recipes?: RecipesView,
  secrets?: SecretsView,
): Partial<Record<TabName, number>> {
  return {
    models: providerRows(v, m).length + priceRows(v, m).length,
    ...(recipes ? { connections: recipes.recipes.filter((r) => m(r.name, r.kind, r.note, r.url, r.clientId, ...r.scopes)).length } : {}),
    ...(secrets ? { secrets: secrets.secrets.filter((r) => m(r.name, r.scope, r.createdBy, r.rotatedBy)).length } : {}),
    access: audienceRows(v, m).length + (v.access.issuer.builtIn ? identityRows(v, m).length + inviteRows(v, m).length : 0),
    runtime: tunableRows(v, m).length + moduleRows(v, m).length,
  };
}

/** Each workbench tab's idle count and hazard warning, if any. */
export function contentsOf(
  view: EnvSettingsView,
  recipes?: RecipesView,
  secrets?: SecretsView,
): Record<TabName, { count?: number; hazard?: string }> {
  const now = Date.parse(view.asOf);
  const open = view.providers.filter((p) => p.breaker.state === 'open');
  const unpriced = view.prices.rows.filter((r) => r.from === 'unpriced').length;
  const lapsing = view.access.invites.filter((i) => i.expiresAt !== undefined && Date.parse(i.expiresAt) - now < SOON_MS).length;
  const drifting = view.tunables.rows.filter((t) => t.drift.length > 0).length;
  const modelHazards = [
    ...(open.length > 0 ? [`${open.map((p) => p.name).join(', ')}: calls failing (circuit open)`] : []),
    ...(unpriced > 0 ? [`${plural(unpriced, 'model')} with no price`] : []),
  ];
  return {
    models: {
      count: view.providers.length,
      ...(modelHazards.length > 0 ? { hazard: modelHazards.join(' · ') } : {}),
    },
    connections: recipes ? { count: recipes.recipes.length } : {},
    secrets: secrets ? { count: secrets.secrets.length } : {},
    access: {
      count: view.access.audiences.length,
      ...(lapsing > 0 ? { hazard: `${plural(lapsing, 'invite')} lapsing within a day` } : {}),
    },
    runtime: {
      count: view.tunables.rows.filter((t) => t.set).length,
      ...(drifting > 0 ? { hazard: `${plural(drifting, 'tunable')} not yet on every node` } : {}),
    },
  };
}

/** The page's intro (docs/2026-11-07-design-console-pages.md §2). */
export const INTRO = 'How this environment is set up across models, connections, secrets, access and runtime; a tab with the warning mark holds something to fix.';

/** Where the configuration came from, in a sentence: the settings file the nodes started from, or their flags and environment. */
export function bootWords(src: EnvSettingsView['source'], now: Date): string {
  const files = bootFiles(src);
  const when = src.bootedAt ? ` ${formatRelative(new Date(src.bootedAt), now)}` : '';
  if (files.length === 0) return `The nodes started${when} from their command-line flags and environment variables, with no settings file.`;
  return `The nodes started${when} from the settings ${files.length === 1 ? 'file' : 'files'} ${files.join(', ')} and their flags.`;
}

const bootFiles = (src: EnvSettingsView['source']): string[] => src.files ?? (src.file ? [src.file] : []);

export function EnvSettingsBody({
  view,
  child,
  recipes,
  recipesPending = false,
  recipesError,
  secrets,
  secretsPending = false,
  secretsError,
}: {
  view: EnvSettingsView;
  child?: string;
  recipes?: RecipesView;
  recipesPending?: boolean;
  recipesError?: { error: unknown; source: 'mock' | 'api' };
  secrets?: SecretsView;
  secretsPending?: boolean;
  secretsError?: { error: unknown; source: 'mock' | 'api' };
}) {
  const q = useQueryState();
  const [find, setFind] = useState('');
  const target = targetOf(child);
  const tab = tabOf(q.get('tab'), child);
  const match = useMemo(() => matcher(find), [find]);
  const counts = useMemo(() => countsOf(view, match, recipes, secrets), [view, match, recipes, secrets]);
  const heads = contentsOf(view, recipes, secrets);
  const choose = (t: string) => q.set({ tab: t }, { replace: true });

  useEffect(() => {
    if (!target.row) return;
    document.querySelector('[data-mark]')?.scrollIntoView?.({ block: 'center' });
  }, [target.row]);

  const searching = find.trim() !== '';
  const items: TabItem[] = TABS.map((t) => ({
    value: t,
    label: TAB_LABEL[t],
    ...(searching
      ? counts[t] !== undefined ? { count: counts[t] } : {}
      : heads[t].count !== undefined ? { count: heads[t].count } : {}),
    ...(heads[t].hazard ? { hazard: heads[t].hazard } : {}),
  }));

  const elsewhere = searching && counts[tab] === 0 ? TABS.filter((t) => (counts[t] ?? 0) > 0) : [];

  return (
    <div className={s.page}>
      <Head view={view} />
      <div className={s.tabbed}>
        <div className={s.navBar}>
          <div className={s.navTabs}>
            <Tabs label="Settings" id="settings" items={items} value={tab} onChange={choose} />
          </div>
          <div className={s.navSearch}>
            <TextInput
              size="sm"
              icon={Search}
              value={find}
              onChange={(e) => setFind(e.target.value)}
              placeholder="Filter providers, models, keys, secrets…"
              aria-label="Find a setting"
            />
          </div>
        </div>
        <TabPanel id="settings" value={tab}>
          {elsewhere.length > 0 && (
            <p className={s.elsewhere}>
              <Text size="sm" tone="secondary">Nothing here matches. Matches in</Text>
              {elsewhere.map((t) => (
                <Button key={t} size="sm" variant="tertiary" onClick={() => choose(t)}>
                  {`${TAB_LABEL[t]} (${counts[t]})`}
                </Button>
              ))}
            </p>
          )}
          {tab === 'models' && (
            <ModelsAndPricingWorkbench
              view={view}
              match={match}
              mark={target.kind === 'provider' ? target.row : undefined}
            />
          )}
          {tab === 'connections' && (
            recipesError ? (
              <ViewFailed what="The recipes" error={recipesError.error} source={recipesError.source} />
            ) : (
              <ConnectionsCardsPanel view={recipes} pending={recipesPending} asOf={view.asOf} match={match} />
            )
          )}
          {tab === 'secrets' && (
            secretsError ? (
              <ViewFailed what="The secrets" error={secretsError.error} source={secretsError.source} />
            ) : (
              <SecretsVaultPanel view={secrets} pending={secretsPending} asOf={view.asOf} match={match} />
            )
          )}
          {tab === 'access' && <AccessSplitPanel view={view} match={match} />}
          {tab === 'runtime' && (
            <div className={s.panel}>
              <TunablesTablePanel
                view={view}
                match={match}
                mark={target.kind === 'tunable' ? target.row : undefined}
                searching={searching}
              />
              <div className={s.dividerBlock}>
                <ModulesTablePanel view={view} match={match} />
              </div>
            </div>
          )}
        </TabPanel>
      </div>
    </div>
  );
}

/* ============================================================================
 * HEADER
 * ============================================================================ */
function Head({ view }: { view: EnvSettingsView }) {
  const now = new Date(view.asOf);
  const src = view.source;
  const files = bootFiles(src);
  return (
    <PageHead
      banner={<Cyanotype page="env.settings" />}
      eyebrow="Environment"
      title="Settings"
      facts={(
        <Text as="p" tone="secondary">
          <span className={s.parts}>
            <span className={s.partsIn} data-slot="parts">
              <span>
                {files.length > 0
                  ? <>started from <Fact>{files.join(', ')}</Fact></>
                  : <>started from its flags and environment variables (no settings file)</>}
                {src.bootedAt ? ` ${formatRelative(new Date(src.bootedAt), now)}` : ''}
              </span>
              {src.changed && (
                <span>
                  last changed <Fact>{formatRelative(new Date(src.changed.at), now)}</Fact>
                  {src.changed.by && <> by <Fact>{src.changed.by}</Fact></>}: {src.changed.what}
                </span>
              )}
              {src.publicUrl && <span>public URL <Fact>{src.publicUrl}</Fact></span>}
              <span>version <Fact>{view.head.version}</Fact></span>
            </span>
          </span>
        </Text>
      )}
      intro={<PageIntro>{INTRO}</PageIntro>}
    />
  );
}

function Fact({ children }: { children: ReactNode }) {
  return <Text tone="secondary" weight="medium">{children}</Text>;
}

/* ============================================================================
 * TAB 1 · MODELS & PRICING (2-COL PROVIDER CARDS + FILTERABLE PRICES TABLE)
 * ============================================================================ */
function ModelsAndPricingWorkbench({ view, match, mark }: { view: EnvSettingsView; match: Match; mark?: string }) {
  const q = useQueryState();
  const peek = q.get(PEEK) ?? '';
  const inspectingName = peek.startsWith('provider:') ? peek.slice('provider:'.length) : undefined;
  const inspecting = inspectingName ? view.providers.find((p) => p.name === inspectingName) : undefined;
  const [providerFilter, setProviderFilter] = useState<string>('all');
  const [onlyUnpriced, setOnlyUnpriced] = useState(false);

  const providers = providerRows(view, match);
  const allPrices = priceRows(view, match);
  const unpricedTotal = view.prices.rows.filter((r) => r.from === 'unpriced').length;
  const pricedTotal = view.prices.rows.length - unpricedTotal;
  const filteredPrices = allPrices.filter(
    (r) => (providerFilter === 'all' || r.provider === providerFilter) && (!onlyUnpriced || r.from === 'unpriced'),
  );
  const first = view.providers[0];

  return (
    <section className={s.panel} aria-label="Models & Pricing">
      <div className={s.toolbar}>
        <span className={s.toolbarStart}>
          <Text size="sm" weight="medium" tnum>
            {counterWords(providers.length, view.providers.length, 'provider')} · {plural(pricedTotal, 'model')} priced
          </Text>
          {unpricedTotal > 0 && <Tag tone="warn">{unpricedTotal} unpriced</Tag>}
          <Text size="xs" tone="tertiary">Click a provider card to inspect models, credentials, and CLI commands.</Text>
        </span>
        <span className={s.toolbarEnd}>
          <ChangeGuide
            label="Providers CLI"
            title="Change the model providers"
            how="A model provider is added or changed with the Arbor CLI, its key given as a reference (secret:<name> or ${NAME}) and never as the key itself."
            steps={[
              {
                what: `Add a model provider, or change one:`,
                command: `arbor admin provider set ${first?.name ?? '<name>'} --api ${first?.api ?? 'responses'}${first?.baseRef ? ` --base-url '${first.baseRef}'` : ''}${first?.credential && first.credential !== '[redacted]' ? ` --api-key '${first.credential}'` : ''}`,
              },
              {
                what: 'Ask it for its models again, after the provider adds or drops one:',
                command: `arbor admin provider refresh ${first?.name ?? '<name>'}`,
              },
            ]}
            open={peek === 'change:providers'}
            onOpen={() => q.set({ [PEEK]: 'change:providers' })}
            onClose={() => q.close(PEEK)}
          />
          <ChangeGuide
            label="Price sheet CLI"
            title="Change the prices"
            how="The price sheet is one document in dollars per million tokens, read and put back with the Arbor CLI with no restart."
            steps={[
              { what: 'Read the sheet into a file:', command: 'arbor admin price get > prices.yaml' },
              { what: 'Put the updated sheet back:', command: 'arbor admin price set prices.yaml' },
            ]}
            open={peek === 'change:prices'}
            onOpen={() => q.set({ [PEEK]: 'change:prices' })}
            onClose={() => q.close(PEEK)}
          />
        </span>
      </div>

      {providers.length > 0 && (
        <ul className={s.cardGrid} aria-label="Model providers">
          {providers.map((p) => (
            <ProviderCard
              key={p.name}
              p={p}
              view={view}
              marked={p.name === mark}
              onInspect={() => q.set({ [PEEK]: `provider:${p.name}` })}
            />
          ))}
        </ul>
      )}

      <div className={s.dividerBlock}>
        <div className={s.filterRow}>
          <span className={s.pills} role="group" aria-label="Filter models by provider">
            <button
              type="button"
              className={s.pill}
              data-active={providerFilter === 'all' || undefined}
              onClick={() => setProviderFilter('all')}
            >
              All providers ({allPrices.length})
            </button>
            {view.providers.map((p) => {
              const cnt = allPrices.filter((r) => r.provider === p.name).length;
              return (
                <button
                  key={p.name}
                  type="button"
                  className={s.pill}
                  data-active={providerFilter === p.name || undefined}
                  onClick={() => setProviderFilter(providerFilter === p.name ? 'all' : p.name)}
                >
                  {p.name} ({cnt})
                </button>
              );
            })}
          </span>
          {unpricedTotal > 0 && (
            <Segmented
              size="sm"
              label="Price filter"
              value={onlyUnpriced ? 'unpriced' : 'all'}
              onChange={(v) => setOnlyUnpriced(v === 'unpriced')}
              options={[
                { value: 'all', label: 'All models' },
                { value: 'unpriced', label: `Unpriced (${unpricedTotal})` },
              ]}
            />
          )}
        </div>

        <PricesTable rows={filteredPrices} asOf={view.asOf} />
      </div>

      <ProviderPeekDrawer provider={inspecting} view={view} onClose={() => q.close(PEEK)} />
    </section>
  );
}

function ProviderCard({
  p,
  view,
  marked,
  onInspect,
}: {
  p: EnvProvider;
  view: EnvSettingsView;
  marked?: boolean;
  onInspect: () => void;
}) {
  const now = new Date(view.asOf);
  const offered = p.models.filter((m) => m.offered);
  const unpricedCount = offered.filter((m) => {
    const row = view.prices.rows.find((r) => r.provider === p.name && r.model === m.id);
    return row?.from === 'unpriced';
  }).length;
  const failing = p.breaker.state === 'open';
  const literalKey = p.credential === '[redacted]';

  return (
    <li
      className={s.card}
      data-slot="setting-card"
      data-clickable
      data-mark={marked || undefined}
      onClick={onInspect}
    >
      <div className={s.cardTop}>
        <span className={s.cardTitle}>
          <Text weight="heavy">{p.name}</Text>
          <Tag mono>{API_WORD[p.api] ?? p.api}</Tag>
        </span>
        {failing ? (
          <Status tone="bad" size="sm" pulse>Calls failing</Status>
        ) : literalKey ? (
          <Status tone="warn" size="sm">Literal key</Status>
        ) : unpricedCount > 0 ? (
          <Status tone="warn" size="sm">{unpricedCount} unpriced</Status>
        ) : (
          <Status tone="ok" size="sm">Healthy</Status>
        )}
      </div>

      <div className={s.cardBody}>
        <div className={s.cardFacts}>
          <Text size="xs" tone="secondary" mono truncate>{p.baseRef ?? p.host ?? 'default endpoint'}</Text>
          <span className={s.dot}>·</span>
          <Text size="xs" tone={literalKey ? 'warn' : 'tertiary'} mono>
            {literalKey ? 'literal key [redacted]' : p.credential ?? 'no key'}
          </Text>
        </div>
        <Text size="sm" truncate>{offered.map((m) => m.id).join(', ') || 'no models offered'}</Text>
      </div>

      <div className={s.cardFoot}>
        <Text size="xs" tone="tertiary">
          {plural(offered.length, 'model')} offered{p.models.length > offered.length ? ` of ${p.models.length}` : ''}
          {p.listedAt ? ` · listed ${formatRelative(new Date(p.listedAt), now)}` : p.listing === 'unavailable' ? ' · manual list' : ''}
        </Text>
        <span className={s.cardVerbs}>
          <Button size="sm" variant="tertiary" onClick={(e) => { e.stopPropagation(); onInspect(); }}>Inspect…</Button>
        </span>
      </div>
    </li>
  );
}

function ProviderPeekDrawer({ provider: p, view, onClose }: { provider: EnvProvider | undefined; view: EnvSettingsView; onClose: () => void }) {
  const now = new Date(view.asOf);
  return (
    <Drawer open={p !== undefined} onClose={onClose}>
      {p && (
        <>
          <DrawerHead
            kind="Model provider"
            title={p.name}
            state={p.breaker.state === 'open' ? <Status tone="bad" pulse>Calls failing</Status> : <Status tone="ok">Healthy</Status>}
          />
          <DrawerBody>
            <DrawerSection>
              <DrawerFacts>
                <DrawerFact name="Wire API"><Tag mono>{API_WORD[p.api] ?? p.api}</Tag></DrawerFact>
                <DrawerFact name="Endpoint">
                  <Text size="sm" mono>{p.baseRef ?? p.host ?? "provider's default endpoint"}</Text>
                  {p.baseRef && p.host && <Text size="xs" tone="tertiary" mono> · {p.host}</Text>}
                </DrawerFact>
                <DrawerFact name="Credential">
                  <Text size="sm" tone={p.credential === '[redacted]' ? 'warn' : 'secondary'} mono>{p.credential ?? 'none'}</Text>
                </DrawerFact>
                {p.headers.length > 0 && (
                  <DrawerFact name="Headers"><Text size="xs" tone="secondary" mono>{p.headers.join(', ')}</Text></DrawerFact>
                )}
                {p.note && (
                  <DrawerFact name="Note"><Text size="sm" tone="secondary">{p.note}</Text></DrawerFact>
                )}
                <DrawerFact name="Catalog">
                  <Text size="sm" tone="secondary">
                    {p.listing === 'unavailable'
                      ? 'Manual model list (provider has no list endpoint)'
                      : p.listedAt
                        ? `Listed ${formatRelative(new Date(p.listedAt), now)}`
                        : 'Never listed'}
                  </Text>
                </DrawerFact>
              </DrawerFacts>
            </DrawerSection>

            <DrawerSection title="Models & token pricing" aside={<Text size="xs" tone="tertiary">per 1M tokens</Text>}>
              <div>
                {p.models.map((m) => {
                  const price = view.prices.rows.find((r) => r.provider === p.name && r.model === m.id);
                  return (
                    <div key={m.id} className={s.drawerRow}>
                      <span className={s.cellInline}>
                        <Text size="sm" mono weight={m.offered ? 'medium' : 'normal'} tone={m.offered ? 'primary' : 'tertiary'}>{m.id}</Text>
                        {!m.offered && <Tag>not offered</Tag>}
                      </span>
                      {price?.price ? (
                        <Text size="xs" tone="secondary" tnum>
                          in {perMillion(price.price.input)} · out {perMillion(price.price.output)}
                        </Text>
                      ) : (
                        <Tag tone="warn">unpriced</Tag>
                      )}
                    </div>
                  );
                })}
              </div>
            </DrawerSection>

            <DrawerSection title="CLI commands">
              <div className={s.drawerStack}>
                <Command
                  wrap
                  text={`arbor admin provider set ${p.name} --api ${p.api}${p.baseRef ? ` --base-url '${p.baseRef}'` : ''}${p.credential && p.credential !== '[redacted]' ? ` --api-key '${p.credential}'` : ''}`}
                />
                <Command wrap text={`arbor admin provider refresh ${p.name}`} />
              </div>
            </DrawerSection>
          </DrawerBody>
        </>
      )}
    </Drawer>
  );
}

function PricesTable({ rows, asOf }: { rows: readonly EnvPriceRow[]; asOf: string }) {
  if (rows.length === 0) return <Text size="sm" tone="tertiary">No models match the active filter.</Text>;
  return (
    <table className={s.table} aria-label="Prices">
      <thead>
        <tr>
          <th scope="col"><Label>Provider · Model</Label></th>
          <th className={s.num} scope="col"><Label>Input / 1M</Label></th>
          <th className={s.num} scope="col"><Label>Output / 1M</Label></th>
          <th className={s.num} scope="col"><Label>Cached / 1M</Label></th>
          <th scope="col"><Label>Source</Label></th>
          <th className={s.num} scope="col"><Label>Updated</Label></th>
        </tr>
      </thead>
      <tbody>
        {rows.map((r) => (
          <tr key={`${r.provider}/${r.model}`} data-from={r.from}>
            <td>
              <Text size="sm" tone="tertiary">{r.provider} · </Text>
              <Text size="sm" mono weight="medium">{r.model}</Text>
            </td>
            <td className={s.num}><Text size="sm" tone={r.price ? 'primary' : 'tertiary'} tnum>{r.price ? perMillion(r.price.input) : '—'}</Text></td>
            <td className={s.num}><Text size="sm" tone={r.price ? 'primary' : 'tertiary'} tnum>{r.price ? perMillion(r.price.output) : '—'}</Text></td>
            <td className={s.num}><Text size="sm" tone="tertiary" tnum>{r.price ? perMillion(r.price.cacheRead ?? r.price.input) : '—'}</Text></td>
            <td>
              {r.from === 'unpriced' ? (
                <Tag tone="warn">unpriced</Tag>
              ) : (
                <Text size="xs" tone="secondary">{FROM_WORD[r.from]}</Text>
              )}
            </td>
            <td className={s.num}>{r.since ? <Time form="relative" at={r.since} now={asOf} size="xs" /> : <Text size="xs" tone="tertiary">—</Text>}</td>
          </tr>
        ))}
      </tbody>
    </table>
  );
}

/* ============================================================================
 * TAB 2 · CONNECTIONS (SLIM CALLBACK BAR + 2-COL INTEGRATION CARDS + DRAWER)
 * ============================================================================ */
function ConnectionsCardsPanel({
  view,
  pending,
  asOf,
  match,
}: {
  view: RecipesView | undefined;
  pending: boolean;
  asOf: string;
  match: Match;
}) {
  if (pending) return <Text size="sm" tone="tertiary">Reading connection recipes…</Text>;
  if (!view) return <Text size="sm" tone="tertiary">The recipes are read on their own route.</Text>;
  return <ConnectionsCardsBody view={view} asOf={asOf} match={match} />;
}

function ConnectionsCardsBody({
  view,
  asOf,
  match,
}: {
  view: RecipesView;
  asOf: string;
  match: Match;
}) {
  const q = useQueryState();
  const [source] = useSource();
  const refresh = useRefresh(['plane.recipes']);
  const [deleteError, setDeleteError] = useState<string>();
  const peek = q.get(PEEK) ?? '';
  const editing = peek.startsWith('recipe:') ? peek.slice('recipe:'.length) : undefined;
  const recipe = editing && editing !== 'new' ? view.recipes.find((r) => r.name === editing) : undefined;
  const clipboard = typeof navigator !== 'undefined' ? navigator.clipboard : undefined;

  const cb = callbackLine(view.callback);
  const filtered = view.recipes.filter((r) => match(r.name, r.kind, r.note, r.url, r.clientId, ...r.scopes));

  return (
    <section className={s.panel} aria-label="Connections">
      <div className={s.toolbar}>
        <span className={s.toolbarStart}>
          <Text size="sm" weight="medium" tnum>{counterWords(filtered.length, view.recipes.length, 'recipe')}</Text>
          <Text size="xs" tone="tertiary">A connection recipe tells Arbor how an outside service authorizes OAuth 2.0 or remote MCP sign-ins.</Text>
        </span>
        <span className={s.toolbarEnd}>
          <Button size="sm" icon={Plus} onClick={() => q.set({ [PEEK]: 'recipe:new' })}>Add recipe</Button>
        </span>
      </div>

      <div className={s.callbackBar} role="group" aria-label="Callback URL">
        <span className={s.callbackStart}>
          <Label>Callback URL</Label>
          <span className={s.callbackCode}><Text size="xs" mono weight="medium">{cb.line}</Text></span>
          <Text size="xs" tone="tertiary" truncate>
            {cb.note ?? "Register this environment's own callback address as the redirect URL at each OAuth provider."}
          </Text>
        </span>
        {clipboard && (
          <Button size="sm" variant="secondary" icon={Copy} onClick={() => { void clipboard.writeText(cb.line).catch(() => {}); }}>
            Copy
          </Button>
        )}
      </div>

      {filtered.length === 0 ? (
        <Text size="sm" tone="tertiary">No connection recipes match.</Text>
      ) : (
        <ul className={s.cardGrid} aria-label="Recipes">
          {filtered.map((r) => (
            <ConnectorCard
              key={r.name}
              r={r}
              asOf={asOf}
              onEdit={() => { setDeleteError(undefined); q.set({ [PEEK]: `recipe:${r.name}` }); }}
            />
          ))}
        </ul>
      )}

      <Drawer open={editing !== undefined} onClose={() => q.close(PEEK)}>
        <DrawerHead
          kind="Connection recipe"
          title={editing === 'new' ? 'Add recipe' : `Edit ${editing ?? ''}`}
          state={recipe ? <Status tone={RECIPE_STATE[recipeState(recipe)].tone}>{RECIPE_STATE[recipeState(recipe)].word}</Status> : undefined}
        />
        {editing !== undefined && (editing === 'new' || recipe ? (
          <RecipeForm
            key={editing}
            recipe={recipe}
            onDone={() => q.close(PEEK)}
            footerStart={recipe ? (
              <Confirmed
                label="Delete recipe"
                icon={Trash}
                question={`Delete ${recipe.name}?`}
                verb="Delete"
                onError={setDeleteError}
                run={async () => {
                  await planeWrites[source].deleteRecipe(recipe.name);
                  await refresh();
                  q.close(PEEK);
                }}
              />
            ) : undefined}
          />
        ) : (
          <DrawerBody>
            <Text tone="tertiary">There is no recipe {editing}.</Text>
            {deleteError && <Text size="xs" tone="bad">{deleteError}</Text>}
          </DrawerBody>
        ))}
      </Drawer>
    </section>
  );
}

function ConnectorCard({ r, asOf, onEdit }: { r: Recipe; asOf: string; onEdit: () => void }) {
  const [source] = useSource();
  const refresh = useRefresh(['plane.recipes']);
  const [registering, setRegistering] = useState(false);
  const [clientId, setClientId] = useState('');
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string>();
  const stateKey = recipeState(r);
  const st = RECIPE_STATE[stateKey];

  const register = async (e: FormEvent) => {
    e.preventDefault();
    setBusy(true);
    setError(undefined);
    try {
      await planeWrites[source].registerRecipe(r.name, clientId.trim() || undefined);
      setRegistering(false);
      await refresh();
    } catch (err) {
      setError(refusalOf(err));
    } finally {
      setBusy(false);
    }
  };

  const clientSummary = r.client
    ? `registered ${r.client.clientId}`
    : r.clientId
      ? `client ${r.clientId}`
      : 'no client configured';

  const scopesSummary = r.scopes.length > 0
    ? (r.scopes.length <= 3 ? r.scopes.join(', ') : `${r.scopes.slice(0, 2).join(', ')} +${r.scopes.length - 2} more`)
    : r.kind === 'mcp'
      ? 'scopes negotiated by MCP server'
      : 'any scope';

  return (
    <li className={s.card} data-slot="setting-card" data-recipe={r.name} data-clickable onClick={onEdit}>
      <div className={s.cardTop}>
        <span className={s.cardTitle}>
          <Text weight="heavy" mono>{r.name}</Text>
          <Tag mono>{r.kind}</Tag>
        </span>
        <Status tone={st.tone} size="sm">{st.word}</Status>
      </div>

      <div className={s.cardBody}>
        <Text size="xs" tone="secondary" truncate>
          {r.url ?? r.note ?? 'OAuth 2.0 connection recipe'}
        </Text>
        <div className={s.cardFacts}>
          <Text size="xs" tone={r.client || r.clientId ? 'secondary' : 'tertiary'} mono>{clientSummary}</Text>
          {r.clientSecret && (
            <>
              <span className={s.dot}>·</span>
              <Text size="xs" tone="secondary" mono>{r.clientSecret}</Text>
            </>
          )}
          <span className={s.dot}>·</span>
          <Text size="xs" tone="tertiary" mono truncate>{scopesSummary}</Text>
        </div>
      </div>

      <div className={s.cardFoot} onClick={(e) => e.stopPropagation()}>
        <Text size="xs" tone="tertiary">
          {r.updatedAt
            ? <>put <Time form="relative" at={r.updatedAt} now={asOf} size="xs" />{r.updatedBy ? ` by ${r.updatedBy}` : ''}</>
            : 'shipped template'}
        </Text>
        <span className={s.cardVerbs}>
          {registering ? (
            <form className={s.cardVerbs} aria-label={`Register ${r.name}`} onSubmit={(e) => { void register(e); }}>
              <TextInput size="sm" mono placeholder="client id or auto" aria-label="Client id" value={clientId} onChange={(e) => setClientId(e.target.value)} />
              <Button size="sm" type="submit" disabled={busy}>Register</Button>
              <Button size="sm" variant="tertiary" onClick={() => setRegistering(false)}>Cancel</Button>
            </form>
          ) : (
            <>
              {mayRegister(r) && <Button size="sm" onClick={() => setRegistering(true)}>Register</Button>}
              <Button size="sm" variant={stateKey === 'shipped template' ? 'secondary' : 'tertiary'} onClick={onEdit}>
                {stateKey === 'shipped template' ? 'Configure…' : 'Edit…'}
              </Button>
            </>
          )}
        </span>
      </div>
      {error && <span role="alert"><Text size="xs" tone="bad">{error}</Text></span>}
    </li>
  );
}

/* ============================================================================
 * TAB 3 · SECRETS (SINGLE-LINE VAULT LEDGER + ADD DRAWER)
 * ============================================================================ */
function SecretsVaultPanel({
  view,
  pending,
  asOf,
  match,
}: {
  view: SecretsView | undefined;
  pending: boolean;
  asOf: string;
  match: Match;
}) {
  const q = useQueryState();
  const adding = q.get(PEEK) === 'secret:new';

  if (pending) return <Text size="sm" tone="tertiary">Reading secrets…</Text>;
  if (!view) return <Text size="sm" tone="tertiary">The secrets are read on their own route.</Text>;

  const filtered = view.secrets.filter((r) => match(r.name, r.scope, r.createdBy, r.rotatedBy));

  return (
    <section className={s.panel} aria-label="Secrets">
      <div className={s.toolbar}>
        <span className={s.toolbarStart}>
          <Text size="sm" weight="medium" tnum>{counterWords(filtered.length, view.secrets.length, 'secret')}</Text>
          <Text size="xs" tone="tertiary">at env · values are write-only and never returned over the API</Text>
        </span>
        <span className={s.toolbarEnd}>
          <Button size="sm" icon={Plus} onClick={() => q.set({ [PEEK]: 'secret:new' })}>Add secret</Button>
        </span>
      </div>

      {filtered.length === 0 ? (
        <Text size="sm" tone="tertiary">No secrets match.</Text>
      ) : (
        <table className={s.table} aria-label="Secrets">
          <thead>
            <tr>
              <th scope="col"><Label>Secret</Label></th>
              <th scope="col"><Label>Config reference</Label></th>
              <th scope="col"><Label>Version</Label></th>
              <th scope="col"><Label>Last updated</Label></th>
              <th className={s.num} scope="col"><Label>Actions</Label></th>
            </tr>
          </thead>
          <tbody>
            {filtered.map((r) => <SecretVaultRow key={`${r.scope}/${r.name}`} view={view} r={r} asOf={asOf} />)}
          </tbody>
        </table>
      )}

      <Drawer open={adding} onClose={() => q.close(PEEK)}>
        <DrawerHead kind="Secret vault" title="Add environment secret" />
        {adding && <AddSecretDrawerForm view={view} onDone={() => q.close(PEEK)} />}
      </Drawer>
    </section>
  );
}

function SecretVaultRow({ view, r, asOf }: { view: SecretsView; r: SecretRecord; asOf: string }) {
  const [source] = useSource();
  const refresh = useRefresh(['plane.secrets', view.scope, view.under]);
  const [rotating, setRotating] = useState(false);
  const [value, setValue] = useState('');
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string>();
  const refText = `secret:${r.name}`;
  const previousLive = r.previousVersion !== undefined && r.previousUntil !== undefined && Date.parse(r.previousUntil) > Date.parse(asOf);

  const rotate = async (e: FormEvent) => {
    e.preventDefault();
    if (!value) return;
    setBusy(true);
    setError(undefined);
    try {
      await planeWrites[source].rotateSecret(r.scope, r.name, value);
      setRotating(false);
      await refresh();
    } catch (err) {
      setError(refusalOf(err));
    } finally {
      setValue('');
      setBusy(false);
    }
  };

  return (
    <tr data-secret={`${r.scope}/${r.name}`}>
      <td>
        <span className={s.cellInline}>
          <Icon icon={Secret} size="xs" />
          <Text size="sm" weight="medium" mono>{r.name}</Text>
        </span>
      </td>
      <td>
        <span className={s.refChip}>
          <Text size="xs" tone="secondary" mono>{refText}</Text>
          <CopyButton text={refText} label={`Copy ${refText}`} />
        </span>
      </td>
      <td>
        <span className={s.cellInline}>
          <Text size="sm" tone="secondary" tnum>v{r.version}</Text>
          {previousLive && <Tag tone="warn">v{r.previousVersion} active</Tag>}
        </span>
      </td>
      <td>
        <Text size="xs" tone="tertiary">
          {r.rotatedAt ? (
            <>rotated <Time form="relative" at={r.rotatedAt} now={asOf} size="xs" />{r.rotatedBy ? ` by ${r.rotatedBy}` : ''}</>
          ) : (
            <>created <Time form="relative" at={r.createdAt} now={asOf} size="xs" />{r.createdBy ? ` by ${r.createdBy}` : ''}</>
          )}
        </Text>
      </td>
      <td className={s.num}>
        {rotating ? (
          <form className={s.rowVerbs} aria-label={`Rotate ${r.name}`} onSubmit={(e) => { void rotate(e); }}>
            <TextInput size="sm" type="password" autoComplete="new-password" placeholder="new secret value" aria-label={`The new value of ${r.name}`} value={value} onChange={(e) => setValue(e.target.value)} />
            <Button size="sm" type="submit" disabled={!value || busy}>Rotate</Button>
            <Button size="sm" variant="tertiary" onClick={() => { setValue(''); setRotating(false); }}>Cancel</Button>
          </form>
        ) : (
          <span className={s.rowVerbs}>
            <Button size="sm" variant="secondary" icon={Rotate} onClick={() => { setError(undefined); setRotating(true); }}>Rotate</Button>
            <Confirmed
              label="Delete"
              icon={Trash}
              question={`Delete ${r.name}?`}
              verb="Delete"
              onError={setError}
              run={async () => { await planeWrites[source].deleteSecret(r.scope, r.name); await refresh(); }}
            />
          </span>
        )}
        {error && <div role="alert"><Text size="xs" tone="bad">{error}</Text></div>}
      </td>
    </tr>
  );
}

function AddSecretDrawerForm({ view, onDone }: { view: SecretsView; onDone: () => void }) {
  const [source] = useSource();
  const refresh = useRefresh(['plane.secrets', view.scope, view.under]);
  const [name, setName] = useState('');
  const [value, setValue] = useState('');
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string>();
  const why = putRefusal(view.scope, view.scope, false, name, value);
  const badName = name !== '' && !SECRET_NAME.test(name);

  const submit = async (e: FormEvent) => {
    e.preventDefault();
    if (why) return;
    setBusy(true);
    setError(undefined);
    try {
      await planeWrites[source].putSecret(view.scope, name, value);
      await refresh();
      onDone();
    } catch (err) {
      setError(refusalOf(err));
    } finally {
      setValue('');
      setBusy(false);
    }
  };

  return (
    <DrawerForm label="Put a secret" onSubmit={(e) => { void submit(e); }}>
      <DrawerBody>
        <DrawerSection>
          <div className={s.drawerStack}>
            <Field label="Name" hint="Referenced in configs as secret:<name>" error={badName ? 'letters, digits, _ . and -' : undefined}>
              <TextInput mono value={name} onChange={(e) => setName(e.target.value)} placeholder="carrier-api-key" />
            </Field>
            <Field label="Secret value" hint="Stored write-only; never shown again after saving">
              <TextInput type="password" autoComplete="new-password" value={value} onChange={(e) => setValue(e.target.value)} placeholder="never shown again" />
            </Field>
          </div>
        </DrawerSection>
        {error && <DrawerSection><span role="alert"><Text size="sm" tone="bad">{error}</Text></span></DrawerSection>}
      </DrawerBody>
      <DrawerFoot label="Secret actions">
        <Button type="submit" variant="primary" disabled={!!why || busy}>Save secret</Button>
      </DrawerFoot>
    </DrawerForm>
  );
}

/* ============================================================================
 * TAB 4 · ACCESS (SINGLE-LINE AUDIENCES + 2-COL PEOPLE / PENDING INVITES)
 * ============================================================================ */
function AccessSplitPanel({ view, match }: { view: EnvSettingsView; match: Match }) {
  const q = useQueryState();
  const peek = q.get(PEEK) ?? '';
  const a = view.access;
  const now = Date.parse(view.asOf);
  const audiences = audienceRows(view, match);
  const identities = identityRows(view, match);
  const invites = inviteRows(view, match);
  const flagRows = a.audiences.filter((x) => x.from === 'flag').map((x) => `${x.audience}=${x.scopes.join('+')}`).join(',');

  return (
    <section className={s.panel} aria-label="Access">
      <div className={s.toolbar}>
        <span className={s.toolbarStart}>
          <Text size="sm" weight="medium" tnum>
            {[
              counterWords(audiences.length, a.audiences.length, 'audience'),
              ...(a.issuer.builtIn
                ? [
                    counterWords(identities.length, a.identities.length, 'person', 'people'),
                    counterWords(invites.length, a.invites.length, 'invite'),
                  ]
                : []),
            ].join(' · ')}
          </Text>
          <Tag>sign-in: {a.issuer.chain.join(' → ')}</Tag>
        </span>
        <span className={s.toolbarEnd}>
          <ChangeGuide
            title="Change who may sign in"
            how="The audiences and their scopes are the nodes' start-up flags, so a change is a flag and a restart of every node."
            steps={[
              {
                what: 'Edit these flags to say which audiences are operators and what each may do, then restart every node with them:',
                command: `--operator-audiences ${a.operatorAudiences.join(',')}${flagRows ? ` --audience-scopes ${flagRows}` : ''}`,
              },
              ...(a.issuer.builtIn
                ? [{ what: 'Invite someone to an audience:', command: 'arbor admin identity invite --audience employee --name "<name>"' }]
                : []),
            ]}
            open={peek === 'change:access'}
            onOpen={() => q.set({ [PEEK]: 'change:access' })}
            onClose={() => q.close(PEEK)}
          />
        </span>
      </div>

      {audiences.length > 0 && (
        <table className={s.table} aria-label="Audiences">
          <thead>
            <tr>
              <th scope="col"><Label>Audience</Label></th>
              <th className={s.cWrap} scope="col"><Label>Scopes</Label></th>
              <th className={s.num} scope="col"><Label>Source</Label></th>
            </tr>
          </thead>
          <tbody>
            {audiences.map((x) => (
              <tr key={x.audience}>
                <td>
                  <span className={s.cellInline}>
                    <Text size="sm" weight="medium">{x.audience}</Text>
                    {x.operator && <Tag tone="accent">operator</Tag>}
                  </span>
                </td>
                <td className={s.cWrap}><CodeList items={x.scopes} label={`${x.audience}'s scopes`} size="xs" /></td>
                <td className={s.num}><Text size="xs" tone="tertiary" mono={x.from === 'flag'}>{FROM_ROW[x.from]}</Text></td>
              </tr>
            ))}
          </tbody>
        </table>
      )}

      {a.issuer.builtIn && (identities.length > 0 || invites.length > 0) && (
        <div className={s.subSplit}>
          <div className={s.subBlock}>
            <span className={s.subHead}>
              <Title level="section">People</Title>
              <Text size="xs" tone="tertiary">{plural(identities.length, 'person', 'people')} registered</Text>
            </span>
            <table className={s.table} aria-label="People">
              <thead>
                <tr>
                  <th scope="col"><Label>Person</Label></th>
                  <th scope="col"><Label>Audience</Label></th>
                  <th className={s.num} scope="col"><Label>Status</Label></th>
                </tr>
              </thead>
              <tbody>
                {identities.map((i) => (
                  <tr key={i.subject}>
                    <td>
                      <span className={s.cellInline}>
                        <Text size="sm" weight="medium" tone={i.revokedAt ? 'tertiary' : 'primary'}>{i.name ?? i.subject}</Text>
                        <Text size="xs" tone="tertiary" mono>{i.subject}</Text>
                      </span>
                    </td>
                    <td><Tag>{i.audience}</Tag></td>
                    <td className={s.num}>
                      {i.revokedAt ? (
                        <Tag tone="bad">revoked</Tag>
                      ) : i.redeemedAt ? (
                        <Text size="xs" tone="tertiary">active · <Time form="relative" at={i.redeemedAt} now={view.asOf} size="xs" /></Text>
                      ) : (
                        <Text size="xs" tone="tertiary">never signed in</Text>
                      )}
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>

          <div className={s.subBlock}>
            <span className={s.subHead}>
              <Title level="section">Pending invites</Title>
              <Text size="xs" tone="tertiary">soonest to lapse first</Text>
            </span>
            <table className={s.table} aria-label="Pending invites">
              <thead>
                <tr>
                  <th scope="col"><Label>Invitee</Label></th>
                  <th scope="col"><Label>Audience</Label></th>
                  <th className={s.num} scope="col"><Label>Expires</Label></th>
                </tr>
              </thead>
              <tbody>
                {invites.map((i) => {
                  const left = i.expiresAt !== undefined ? Date.parse(i.expiresAt) - now : undefined;
                  const urgent = left !== undefined && left < SOON_MS;
                  return (
                    <tr key={i.subject}>
                      <td>
                        <span className={s.cellInline}>
                          <Text size="sm" weight="medium">{i.name ?? i.subject}</Text>
                          <Text size="xs" tone="tertiary" mono>{i.subject}</Text>
                        </span>
                      </td>
                      <td><Tag>{i.audience}</Tag></td>
                      <td className={s.num}>
                        {left !== undefined ? (
                          <Text size="xs" tone={urgent ? 'warn' : 'tertiary'} weight={urgent ? 'medium' : 'normal'}>
                            {left > 0 ? `in ${formatDuration(left) ?? 'a moment'}` : 'lapsed'}
                          </Text>
                        ) : (
                          <Text size="xs" tone="tertiary">—</Text>
                        )}
                      </td>
                    </tr>
                  );
                })}
              </tbody>
            </table>
          </div>
        </div>
      )}
    </section>
  );
}

/* ============================================================================
 * TAB 5 · RUNTIME (SINGLE-LINE TUNABLES + PEEK DRAWER · MODULES & FLAGS)
 * ============================================================================ */
function TunablesTablePanel({
  view,
  match,
  mark,
  searching,
}: {
  view: EnvSettingsView;
  match: Match;
  mark?: string;
  searching: boolean;
}) {
  const q = useQueryState();
  const peek = q.get(PEEK) ?? '';
  const inspectingKey = peek.startsWith('tunable:') ? peek.slice('tunable:'.length) : undefined;
  const inspecting = inspectingKey ? view.tunables.rows.find((t) => t.key === inspectingKey) : undefined;

  const modifiedTotal = view.tunables.rows.filter((t) => t.set || t.drift.length > 0).length;
  const [filter, setFilter] = useState<'all' | 'modified'>('all');
  const matched = tunableRows(view, match);
  const shown = !searching && filter === 'modified' ? matched.filter((t) => t.set || t.drift.length > 0) : matched;
  const example = view.tunables.rows.find((t) => t.set) ?? view.tunables.rows[0];

  return (
    <section className={s.panel} aria-label="Tunables">
      <div className={s.toolbar}>
        <span className={s.toolbarStart}>
          <Text size="sm" weight="medium" tnum>{plural(view.tunables.rows.length, 'tunable')} · {modifiedTotal} modified</Text>
          <Text size="xs" tone="tertiary">Click a tunable row for full description, node drift, and CLI commands.</Text>
        </span>
        <span className={s.toolbarEnd}>
          {modifiedTotal > 0 && (
            <Segmented
              size="sm"
              label="Tunables filter"
              value={filter}
              onChange={(v) => setFilter(v as 'all' | 'modified')}
              options={[
                { value: 'all', label: `All (${matched.length})` },
                { value: 'modified', label: `Modified (${modifiedTotal})` },
              ]}
            />
          )}
          <ChangeGuide
            label="Tunables CLI"
            title="Set a tunable"
            how={
              view.tunables.writable
                ? 'A tunable is set for every node with the Arbor CLI.'
                : 'Nodes run with static tunables; pass --tunables fleet to change them while running.'
            }
            steps={
              view.tunables.writable && example
                ? [
                    { what: 'Set a tunable across the fleet:', command: `arbor admin tunable set ${example.key} ${example.value}` },
                    { what: 'Hand it back to each node\'s boot configuration:', command: `arbor admin tunable unset ${example.key}` },
                  ]
                : [{ what: 'Start nodes with live fleet tunables:', command: '--tunables fleet' }]
            }
            open={peek === 'change:tunables'}
            onOpen={() => q.set({ [PEEK]: 'change:tunables' })}
            onClose={() => q.close(PEEK)}
          />
        </span>
      </div>

      {shown.length === 0 ? (
        <Text size="sm" tone="tertiary">No tunables match.</Text>
      ) : (
        <table className={s.table} aria-label="Tunables">
          <thead>
            <tr>
              <th scope="col"><Label>Key</Label></th>
              <th scope="col"><Label>Effective</Label></th>
              <th scope="col"><Label>Default</Label></th>
              <th className={s.cFlex} scope="col"><Label>What it tunes</Label></th>
              <th className={s.num} scope="col"><Label>Source</Label></th>
            </tr>
          </thead>
          <tbody>
            {shown.map((t) => (
              <tr
                key={t.key}
                className={s.clickRow}
                data-mark={t.key === mark || undefined}
                onClick={() => q.set({ [PEEK]: `tunable:${t.key}` })}
              >
                <td>
                  <span className={s.cellInline}>
                    <Text size="sm" mono weight={t.set ? 'medium' : 'normal'}>{t.key}</Text>
                    {!t.live && <Tag>boot</Tag>}
                    {t.drift.length > 0 && <Tag tone="warn">{t.drift.length} drifted</Tag>}
                  </span>
                </td>
                <td><Text size="sm" mono weight={t.set ? 'heavy' : 'normal'} tone={t.set ? 'primary' : 'secondary'}>{t.value}</Text></td>
                <td><Text size="xs" mono tone="tertiary">{t.default}</Text></td>
                <td className={s.cFlex}><Text size="sm" tone="secondary" truncate>{t.description}</Text></td>
                <td className={s.num}>
                  {t.set ? (
                    <Text size="xs" tone="secondary">
                      {t.set.at ? <Time form="relative" at={t.set.at} now={view.asOf} size="xs" /> : 'set'}
                      {t.set.by ? ` · ${t.set.by}` : ''}
                    </Text>
                  ) : (
                    <Text size="xs" tone="tertiary">default</Text>
                  )}
                </td>
              </tr>
            ))}
          </tbody>
        </table>
      )}

      <TunablePeekDrawer tunable={inspecting} view={view} onClose={() => q.close(PEEK)} />
    </section>
  );
}

function TunablePeekDrawer({ tunable: t, view, onClose }: { tunable: EnvTunable | undefined; view: EnvSettingsView; onClose: () => void }) {
  return (
    <Drawer open={t !== undefined} onClose={onClose}>
      {t && (
        <>
          <DrawerHead
            kind="Tunable"
            title={t.key}
            state={t.drift.length > 0 ? <Status tone="warn">{t.drift.length} drifted</Status> : t.set ? <Tag tone="accent">modified</Tag> : <Tag>default</Tag>}
          />
          <DrawerBody>
            <DrawerSection>
              <Text as="p" size="sm" tone="secondary">{t.description}</Text>
            </DrawerSection>
            <DrawerSection>
              <DrawerFacts>
                <DrawerFact name="Effective"><Text size="sm" mono weight="heavy">{t.value}</Text></DrawerFact>
                <DrawerFact name="Default"><Text size="sm" mono tone="secondary">{t.default}</Text></DrawerFact>
                <DrawerFact name="Applies"><Text size="sm" tone="secondary">{t.live ? 'Live while nodes run' : 'At node boot only (requires restart)'}</Text></DrawerFact>
                <DrawerFact name="Set by">
                  {t.set ? (
                    <Text size="sm" tone="secondary">
                      {t.set.by ?? 'operator'}{t.set.at ? <> · <Time form="relative" at={t.set.at} now={view.asOf} size="xs" /></> : null}
                    </Text>
                  ) : (
                    <Text size="sm" tone="tertiary">Using built-in default</Text>
                  )}
                </DrawerFact>
              </DrawerFacts>
            </DrawerSection>
            {t.drift.length > 0 && (
              <DrawerSection title="Node drift">
                <div>
                  {t.drift.map((d) => (
                    <div key={d.node} className={s.drawerRow}>
                      <Text size="sm" weight="medium">{d.node}</Text>
                      <Text size="xs" tone="warn" mono>still running {d.value} ({t.live ? 'pending sync' : 'restart needed'})</Text>
                    </div>
                  ))}
                </div>
              </DrawerSection>
            )}
            <DrawerSection title="CLI commands">
              <div className={s.drawerStack}>
                <Command wrap text={`arbor admin tunable set ${t.key} ${t.value}`} />
                {t.set && <Command wrap text={`arbor admin tunable unset ${t.key}`} />}
              </div>
            </DrawerSection>
          </DrawerBody>
        </>
      )}
    </Drawer>
  );
}

function ModulesTablePanel({ view, match }: { view: EnvSettingsView; match: Match }) {
  const q = useQueryState();
  const peek = q.get(PEEK) ?? '';
  const r = view.reference;
  const modules = moduleRows(view, match);

  return (
    <section className={s.panel} aria-label="Modules">
      <div className={s.toolbar}>
        <span className={s.toolbarStart}>
          <Title level="section">Modules &amp; feature flags</Title>
          <Text size="sm" tone="tertiary" tnum>{counterWords(modules.length, r.modules.length, 'module')} · {r.schemaKeys} schema keys</Text>
        </span>
        <span className={s.toolbarEnd}>
          <ChangeGuide
            label="Modules CLI"
            title="Change the modules"
            how="Modules are compiled into the nodes; outbound HTTP private allow-lists are configured via node flags."
            steps={[
              { what: 'List every configuration key an app may set:', command: `arbor settings schema --env ${view.head.name}` },
              { what: 'Allow arbor:http to reach private CIDRs or hosts:', command: `--http-allow ${r.httpAllow.join(',') || '<cidr or host:port>'}` },
            ]}
            open={peek === 'change:modules'}
            onOpen={() => q.set({ [PEEK]: 'change:modules' })}
            onClose={() => q.close(PEEK)}
          />
        </span>
      </div>

      {modules.length > 0 && (
        <table className={s.table} aria-label="Modules">
          <thead>
            <tr>
              <th scope="col"><Label>Module</Label></th>
              <th scope="col"><Label>Kind</Label></th>
              <th className={s.cFlex} scope="col"><Label>Capability</Label></th>
            </tr>
          </thead>
          <tbody>
            {modules.map((m) => (
              <tr key={m.name}>
                <td>
                  <span className={s.cellInline}>
                    <Text size="sm" weight="medium" mono>{m.name}</Text>
                    {m.operator && <Tag tone="accent">operators only</Tag>}
                  </span>
                </td>
                <td><Tag>{m.kind === 'host' ? 'host' : 'resource'}</Tag></td>
                <td className={s.cFlex}>
                  <Text size="sm" tone="secondary" truncate>
                    {m.what ?? '—'}
                    {m.name === 'arbor:http' && r.httpAllow.length > 0 ? ` · private allow: ${r.httpAllow.join(', ')}` : ''}
                  </Text>
                </td>
              </tr>
            ))}
          </tbody>
        </table>
      )}

      {r.features.length > 0 && (
        <div className={s.subBlock}>
          <Label>Runtime feature flags</Label>
          <div className={s.featureGrid}>
            {r.features.map((f) => (
              <span key={f.name} className={s.featureChip}>
                <Status tone={f.on ? 'ok' : 'neutral'} size="sm">{f.name}{f.on ? '' : ' (off)'}</Status>
              </span>
            ))}
          </div>
        </div>
      )}
    </section>
  );
}
