/*
 * An app's Settings (docs/2026-11-07-design-console-pages.md §3.7.7): what this
 * environment supplies the app, aligned with `Environment › Settings`'s 5-Tab
 * Workbench:
 *
 *   head        PageHead (`App · Settings`), app name + steady state, fact
 *               chips (`environment · ingress → rN · K keys, version V · last
 *               put`), `Environment JSON…` drawer button (`?peek=document`),
 *               and intro.
 *   status bar  Full-width 1-line drift & capability grant ribbon (`driftLine`
 *               on the left, `refusedLine` on the right).
 *   5 tabs      URL-addressable (`?tab=models | capabilities | schedules |
 *               connections | secrets`), each carrying its count and a hazard
 *               mark when keys drifted, a module is refused, a schedule fails,
 *               or a connection expired:
 *                 1. Models & Endpoints (`models`, also `endpoints`)
 *                 2. Capabilities & Policy (`capabilities`, also `policy`)
 *                 3. Schedules (`schedules`)
 *                 4. Connections (`connections`)
 *                 5. Secrets (`secrets`)
 *   drawers     `?peek=change:<key>` (coding-agent prompt + document + put)
 *               and `?peek=document` (whole `<app>.environment.json` & put).
 */
import { Fragment, useEffect, useMemo, useState, type ReactNode } from 'react';
import {
  AgentPrompt, Button, CodeList, Cyanotype, Drawer, DrawerBody, DrawerDocument,
  DrawerFact, DrawerFacts, DrawerFoot, DrawerHead, DrawerSection, EntityRef,
  Icon, Label, PageHead as KitPageHead, PageIntro, Segmented, Status, TabPanel,
  Tabs, Tag, Text, TextInput, Time, Tooltip,
  type StatusTone, type TabItem,
} from '../..';
import {
  Alert, ChevronDown, ChevronRight, Connect, Copy, Pause, Play, Revoke, Search,
} from '../../icons';
import { formatRelative } from '../../values/format';
import { useQueryState } from '../../console/query';
import { useView } from '../../data/useView';
import { useSource } from '../../data/source';
import { appSettingsLoaders } from '../../data/settings';
import { connectionsLoaders, planeWrites, secretsLoaders } from '../../data/plane';
import {
  appScope, connectionState, type Connection, type ConnectionsView,
} from '../../data/planeViews';
import type { ConfigKey } from '../../data/revisionsViews';
import {
  driftOf, refusedOf,
  type AppCapability, type AppSchedule, type AppSettingsKey, type AppSettingsPage,
  type ServedSchedule, type SettingsSetBy,
} from '../../data/settingsViews';
import { routes } from '../../console/paths';
import { ViewFailed, ViewLoading } from '../../console/ViewState';
import { groupsOf, jsonOf, shortValue, type TreeItem } from './configTree';
import { Fact, PEEK, Parts, RouteLink, VIA_CLI, would } from './RevisionsCommon';
import { SecretsBody } from '../settings/Secrets';
import { Confirmed, refusalOf, useRefresh } from '../settings/common';
import s from './Settings.module.css';

export function AppSettings({ name }: { name: string }) {
  const q = useView(['app.settings', name], appSettingsLoaders(name));
  if (q.isPending) return <ViewLoading what="the settings" />;
  if (q.isError) return <ViewFailed what="The app's settings" error={q.error} source={q.source} />;
  return <AppSettingsBody view={q.data} />;
}

/** The card's five logical key groups, preserved for callers & tests. */
export const GROUPS = ['models', 'endpoints', 'capabilities', 'schedules', 'policy'] as const;
export type GroupName = (typeof GROUPS)[number];

/** The five workbench tabs, in order, each the canonical `?tab=` value. */
export const TABS = ['models', 'capabilities', 'schedules', 'connections', 'secrets'] as const;
export type TabName = (typeof TABS)[number];

const TAB_ALIAS: Record<string, TabName> = {
  models: 'models',
  endpoints: 'models',
  capabilities: 'capabilities',
  policy: 'capabilities',
  schedules: 'schedules',
  connections: 'connections',
  secrets: 'secrets',
};

export function tabOf(query: string | null): TabName {
  return (query ? TAB_ALIAS[query] : undefined) ?? 'models';
}

/** The group a key belongs to: models, endpoints, capabilities, schedules, or policy. */
export function groupOf(key: string): GroupName {
  if (/^(model\.|app\.model\.|actor\.[^.]+\.model\.)/.test(key)) return 'models';
  if (key.startsWith('http.')) return 'endpoints';
  if (key.startsWith('capability.')) return 'capabilities';
  if (key.startsWith('schedule.')) return 'schedules';
  return 'policy';
}

const same = (a: unknown, b: unknown) => JSON.stringify(a) === JSON.stringify(b);

/** The drift line: `2 keys changed since r2 was published; the next publish pins them`, or that nothing differs. */
export function driftLine(view: Pick<AppSettingsPage, 'keys' | 'latest'>): string {
  if (!view.latest) return 'Nothing is published yet: no revision pins these keys';
  const n = driftOf(view.keys).length;
  if (n === 0) return `Every key is as ${view.latest.revision} pinned it`;
  return `${n} ${n === 1 ? 'key' : 'keys'} changed since ${view.latest.revision} was published; the next publish pins ${n === 1 ? 'it' : 'them'}`;
}

/** The refused tally: `all 4 declared modules granted`, or `1 declared module refused: sessions cannot open`. */
export function refusedLine(caps: readonly AppCapability[]): string {
  const declared = caps.filter((c) => c.declared).length;
  const refused = refusedOf(caps).length;
  if (refused === 0) return `all ${declared} declared ${declared === 1 ? 'module' : 'modules'} granted`;
  return `${refused} declared ${refused === 1 ? 'module' : 'modules'} refused: sessions cannot open`;
}

/** The file `arbor settings replace --kind environment` takes: the app's name and the document's keys, flat, a credential as its reference. */
export function documentOf(view: Pick<AppSettingsPage, 'head' | 'keys'>): string {
  const doc: Record<string, unknown> = { name: view.head.name };
  for (const k of view.keys) doc[k.key] = k.value;
  return JSON.stringify(doc, null, 2);
}

/** The file's name and the put that writes it. */
export const fileOf = (app: string) => `${app}.environment.json`;
export const putLine = (app: string, env: string) => `arbor settings replace ${fileOf(app)} --kind environment --env ${env}`;

const PEEK_CHANGE = 'change:';
const PEEK_DOC = 'document';

/** The keys that differ from what latest pinned; none while nothing is published. */
const driftIn = (view: Pick<AppSettingsPage, 'latest'>, keys: readonly AppSettingsKey[]) =>
  (view.latest ? driftOf(keys) : []);

/** The revision latest names, for the words that read a key against it. */
const pinOf = (view: Pick<AppSettingsPage, 'latest'>) => view.latest?.revision ?? '';

const APP_STATE: Record<AppSettingsPage['head']['state'], { tone: StatusTone; word: string }> = {
  serving: { tone: 'ok', word: 'Serving' },
  paused: { tone: 'warn', word: 'Paused' },
  unpublished: { tone: 'neutral', word: 'Unpublished' },
};

/** A group's keys as the Revision page's tree: configTree over the keys, under one root so the group's first segments branch. */
export function treeOf(keys: readonly AppSettingsKey[]): { items: TreeItem[]; byKey: Map<string, AppSettingsKey> } {
  const byKey = new Map(keys.map((k) => [`g.${k.key}`, k]));
  const config: ConfigKey[] = keys.map((k) => ({
    key: `g.${k.key}`, type: k.type, home: 'environment', origin: 'environment', effective: k.value,
    ...(same(k.value, k.pinned) ? {} : { change: 'changed' as const, before: k.pinned }),
    ...(k.description ? { description: k.description } : {}),
  }));
  const items = groupsOf(config)[0]?.items ?? [];
  const only = items.length === 1 ? items[0] : undefined;
  return { items: only && only.kind === 'node' ? only.children : items, byKey };
}

const SET_BY: Record<SettingsSetBy, { word: string; long: string }> = {
  boot: { word: 'boot', long: "the node's --settings, at boot" },
  put: { word: 'put', long: "an operator's put" },
  pause: { word: 'pause', long: "a schedule's pause" },
};

/** A key's setter in words: what set it, else who put the document last (an override's replaces it). */
export function setterOf(k: AppSettingsKey): { word: string; long: string } {
  if (k.setBy) return SET_BY[k.setBy];
  if (k.origin === 'override') return { word: 'override', long: `an override${k.by ? ` put by ${k.by}` : ''}` };
  return { word: k.by ?? 'put', long: k.by ? `the document's last put, by ${k.by}` : "the document's last put" };
}

/** What a grant permits, in words: `hosts orders.example, track.example`, `scopes sessions:read`. */
export function grantWords(c: AppCapability): string {
  const parts = [
    c.hosts && `hosts ${c.hosts.join(', ')}`,
    c.scopes && `scopes ${c.scopes.join(', ')}`,
    c.apps && `on ${c.apps.join(', ')}`,
  ].filter(Boolean);
  if (parts.length > 0) return parts.join(' · ');
  return c.kind === 'resource' ? 'no capability key: granted' : 'nothing granted';
}

/** A spec in words: `0 6 * * * UTC`, `every 15m`. */
export const specWords = (spec: AppSchedule['spec']) => ('cron' in spec ? `${spec.cron} UTC` : `every ${spec.every}`);

/** A schedule's route for a verb, its app and name filled in. */
export const scheduleRoute = (template: string, app: string, name: string) =>
  template.replace('{app}', encodeURIComponent(app)).replace('{name}', encodeURIComponent(name));

export function AppSettingsBody({ view }: { view: AppSettingsPage }) {
  const q = useQueryState();
  const tab = tabOf(q.get('tab'));
  const peek = q.get(PEEK) ?? '';
  const changing = peek.startsWith(PEEK_CHANGE) ? peek.slice(PEEK_CHANGE.length) : undefined;
  const docOpen = peek === PEEK_DOC;
  const key = changing ? view.keys.find((k) => k.key === changing) : undefined;
  const onChange = (k: string) => q.set({ [PEEK]: `${PEEK_CHANGE}${k}` });

  const h = view.head;
  const scope = appScope(h.name);
  const connsQ = useView(['plane.connections', h.name], connectionsLoaders(h.name));
  const secretsQ = useView(['plane.secrets', scope, true], secretsLoaders(scope, true));

  const { refetch: refetchConns } = connsQ;
  useEffect(() => {
    const again = () => { void refetchConns(); };
    window.addEventListener('focus', again);
    return () => window.removeEventListener('focus', again);
  }, [refetchConns]);

  const byGroup = useMemo(() => {
    const out: Record<GroupName, AppSettingsKey[]> = {
      models: [], endpoints: [], capabilities: [], schedules: [], policy: [],
    };
    for (const k of view.keys) out[groupOf(k.key)].push(k);
    return out;
  }, [view.keys]);

  const drifted = driftIn(view, view.keys).length;
  const refused = refusedOf(view.capabilities ?? []).length;

  const modelEndKeys = [...byGroup.models, ...byGroup.endpoints];
  const modelEndDrift = driftIn(view, modelEndKeys).length;
  const capPolDrift = driftIn(view, [...byGroup.capabilities, ...byGroup.policy]).length;
  const schedFail = view.schedules.filter((sc) => sc.failing > 0).length;
  const schedDrift = driftIn(view, byGroup.schedules).length;
  const expiredConns = (connsQ.data?.connections ?? []).filter((c) => connectionState(c) === 'expired').length;

  const tabItems: TabItem[] = [
    {
      value: 'models',
      label: 'Models & Endpoints',
      count: modelEndKeys.length,
      ...(modelEndDrift > 0 ? { hazard: `${modelEndDrift} drifted since ${pinOf(view)}` } : {}),
    },
    {
      value: 'capabilities',
      label: 'Capabilities & Policy',
      count: (view.capabilities?.length ?? 0) + byGroup.policy.length,
      ...(refused > 0
        ? { hazard: `${refused} declared module refused` }
        : capPolDrift > 0
          ? { hazard: `${capPolDrift} drifted since ${pinOf(view)}` }
          : {}),
    },
    {
      value: 'schedules',
      label: 'Schedules',
      count: view.schedules.length,
      ...(schedFail > 0
        ? { hazard: `${schedFail} failing schedule` }
        : schedDrift > 0
          ? { hazard: `${schedDrift} drifted since ${pinOf(view)}` }
          : {}),
    },
    {
      value: 'connections',
      label: 'Connections',
      ...(connsQ.data ? { count: connsQ.data.connections.length } : {}),
      ...(expiredConns > 0 ? { hazard: `${expiredConns} expired connection` } : {}),
    },
    {
      value: 'secrets',
      label: 'Secrets',
      ...(secretsQ.data ? { count: secretsQ.data.secrets.length } : {}),
    },
  ];

  return (
    <div className={s.page}>
      <KitPageHead
        banner={<Cyanotype page="app.settings" />}
        eyebrow="App · Settings"
        title={h.name}
        state={<Status tone={APP_STATE[h.state].tone}>{APP_STATE[h.state].word}</Status>}
        actions={(
          <span className={s.headActions}>
            <Button size="sm" onClick={() => q.set({ [PEEK]: PEEK_DOC })}>
              Environment JSON…
            </Button>
          </span>
        )}
        facts={(
          <Text as="p" tone="secondary">
            <Parts>
              <span>environment <Fact>{h.environment}</Fact></span>
              {h.live ? (
                <span>
                  ingress <EntityRef kind="ingress" app={h.name} id={h.live.ingress} weight="medium" /> →{' '}
                  <EntityRef kind="revision" app={h.name} id={h.live.revision} weight="medium" />
                </span>
              ) : (
                <span>nothing published</span>
              )}
              {view.document ? (
                <>
                  <span><Fact>{view.keys.length}</Fact> keys, version <Fact>{view.document.version}</Fact></span>
                  <span>
                    last put <Fact>{formatRelative(new Date(view.document.updatedAt), new Date(view.asOf))}</Fact>
                    {view.document.updatedBy && <> by <Fact>{view.document.updatedBy}</Fact></>}
                  </span>
                </>
              ) : (
                <span>no environment document yet</span>
              )}
            </Parts>
          </Text>
        )}
        intro={(
          <PageIntro>
            What {h.environment} supplies {h.name} whatever revision runs: models, endpoints, credentials, capabilities and schedules. A change here is live and makes no revision; the keys that change by revision are on{' '}
            <RouteLink to={routes.appPage(h.name, 'revisions')}>Revisions</RouteLink>.
          </PageIntro>
        )}
      />

      {/* Full-width 1-line drift & capability grant ribbon */}
      <div
        className={s.statusRibbon}
        role="status"
        data-drift={drifted > 0 || undefined}
        data-refused={refused > 0 || undefined}
      >
        <span className={s.statusStart}>
          {drifted > 0 && <span className={s.warnGlyph}><Icon icon={Alert} size="sm" /></span>}
          <Text size="sm" weight="medium" tone={drifted > 0 ? 'warn' : 'secondary'}>
            {driftLine(view)}
          </Text>
          {drifted > 0 && view.latest && (
            <Text size="xs" tone="tertiary">
              ({view.latest.revision} published {formatRelative(new Date(view.latest.publishedAt), new Date(view.asOf))}
              {view.latest.publishedBy ? ` by ${view.latest.publishedBy}` : ''})
            </Text>
          )}
        </span>

        {view.capabilities && (
          <span className={s.statusEnd}>
            <Status tone={refused > 0 ? 'bad' : 'ok'} size="sm">
              {refusedLine(view.capabilities)}
            </Status>
          </span>
        )}
      </div>

      <Tabs
        id="app-settings"
        label="App settings sections"
        items={tabItems}
        value={tab}
        onChange={(next) => q.set({ tab: next === 'models' ? null : next }, { replace: true })}
      />

      <TabPanel id="app-settings" value={tab}>
        <div className={s.tabStack}>
          {tab === 'models' && (
            <ModelsAndEndpointsTab
              models={byGroup.models}
              endpoints={byGroup.endpoints}
              view={view}
              onChange={onChange}
            />
          )}

          {tab === 'capabilities' && (
            <CapabilitiesAndPolicyTab
              policy={byGroup.policy}
              view={view}
              onChange={onChange}
            />
          )}

          {tab === 'schedules' && (
            <SchedulesTab view={view} onChange={onChange} />
          )}

          {tab === 'connections' && (
            <ConnectionsTab
              app={h.name}
              asOf={view.asOf}
              view={connsQ.data}
              pending={connsQ.isPending}
              error={connsQ.isError ? { error: connsQ.error, source: connsQ.source } : undefined}
            />
          )}

          {tab === 'secrets' && (
            <SecretsTab
              app={h.name}
              scope={scope}
              asOf={view.asOf}
              view={secretsQ.data}
              pending={secretsQ.isPending}
              error={secretsQ.isError ? { error: secretsQ.error, source: secretsQ.source } : undefined}
            />
          )}
        </div>
      </TabPanel>

      {/* Single-key Change… drawer */}
      <Drawer open={changing !== undefined} onClose={() => q.close(PEEK)}>
        <DrawerHead kind="Setting" title={changing ? `Change ${changing}` : 'Change'} />
        {changing && (
          key ? (
            <ChangeBody view={view} k={key} />
          ) : (
            <DrawerBody>
              <Text tone="tertiary">{h.name} has no key {changing} in what {h.environment} supplies it.</Text>
            </DrawerBody>
          )
        )}
      </Drawer>

      {/* Whole-document Environment JSON drawer */}
      <Drawer open={docOpen} onClose={() => q.close(PEEK)}>
        <DrawerHead kind="Environment Document" title={fileOf(h.name)} />
        {docOpen && <DocumentDrawerBody view={view} />}
      </Drawer>
    </div>
  );
}

/* ============================================================================
 * TAB 1: MODELS & ENDPOINTS (Search + All | Drifted filter + Framed Key Tables)
 * ============================================================================ */
function ModelsAndEndpointsTab({
  models,
  endpoints,
  view,
  onChange,
}: {
  models: AppSettingsKey[];
  endpoints: AppSettingsKey[];
  view: AppSettingsPage;
  onChange: (key: string) => void;
}) {
  const [find, setFind] = useState('');
  const [filter, setFilter] = useState<'all' | 'drifted'>('all');
  const pin = pinOf(view);
  const totalDrift = driftIn(view, [...models, ...endpoints]).length;

  const filterKeys = (keys: AppSettingsKey[]) => {
    const q = find.trim().toLowerCase();
    return keys.filter((k) => {
      if (filter === 'drifted' && (!view.latest || same(k.value, k.pinned))) return false;
      if (!q) return true;
      return `${k.key} ${shortValue(k.value)} ${k.description ?? ''}`.toLowerCase().includes(q);
    });
  };

  const shownModels = filterKeys(models);
  const shownEndpoints = filterKeys(endpoints);

  return (
    <>
      <div className={s.toolbar}>
        <div className={s.searchBox}>
          <TextInput
            size="sm"
            icon={Search}
            mono
            placeholder="Filter model or endpoint keys…"
            aria-label="Filter model or endpoint keys"
            value={find}
            onChange={(e) => setFind(e.target.value)}
          />
        </div>
        {totalDrift > 0 && (
          <Segmented
            size="sm"
            label="Filter drifted keys"
            value={filter}
            onChange={(v) => setFilter(v as 'all' | 'drifted')}
            options={[
              { value: 'all', label: `All (${models.length + endpoints.length})` },
              { value: 'drifted', label: `Changed since ${pin} (${totalDrift})` },
            ]}
          />
        )}
      </div>

      <KeyTableCard
        group="models"
        title="Models"
        totalCount={models.length}
        keys={shownModels}
        drifted={driftIn(view, models).length}
        view={view}
        onChange={onChange}
      />

      <KeyTableCard
        group="endpoints"
        title="Endpoints"
        stripPrefix="http."
        totalCount={endpoints.length}
        keys={shownEndpoints}
        drifted={driftIn(view, endpoints).length}
        view={view}
        onChange={onChange}
      />
    </>
  );
}

function KeyTableCard({
  group,
  title,
  stripPrefix,
  totalCount,
  keys,
  drifted,
  view,
  onChange,
  footer,
}: {
  group: GroupName;
  title: string;
  stripPrefix?: string;
  totalCount: number;
  keys: AppSettingsKey[];
  drifted: number;
  view: AppSettingsPage;
  onChange: (key: string) => void;
  footer?: ReactNode;
}) {
  const pin = pinOf(view);

  return (
    <section className={s.card} data-slot="setting-card" data-group={group} aria-label={title}>
      <div className={s.cardHead}>
        <span className={s.cluster}>
          <Label>{title}</Label>
          <Text size="xs" tone="tertiary" tnum>{totalCount} {totalCount === 1 ? 'key' : 'keys'}</Text>
          {drifted > 0 && (
            <Tag tone="warn">{drifted} changed since {pin}</Tag>
          )}
        </span>
      </div>

      {keys.length === 0 ? (
        <div className={s.cardPad}>
          <Text size="xs" tone="tertiary">
            {totalCount === 0
              ? `${view.head.environment} sets nothing here for ${view.head.name}.`
              : 'No keys match this filter.'}
          </Text>
        </div>
      ) : (
        <div className={s.tableWrap}>
          <table className={s.table}>
            <thead>
              <tr>
                <th scope="col"><Label>Key</Label></th>
                <th scope="col"><Label>Effective value</Label></th>
                {view.latest && <th scope="col"><Label>In {pin}</Label></th>}
                <th scope="col"><Label>Set by</Label></th>
                <th className={s.end} scope="col"><Label>Action</Label></th>
              </tr>
            </thead>
            <tbody>
              {keys.map((k) => (
                <KeyLedgerRow
                  key={k.key}
                  k={k}
                  displayKey={stripPrefix && k.key.startsWith(stripPrefix) ? k.key.slice(stripPrefix.length) : k.key}
                  view={view}
                  onChange={onChange}
                />
              ))}
            </tbody>
          </table>
        </div>
      )}

      {footer && <div className={s.cardFoot}>{footer}</div>}
    </section>
  );
}

function KeyLedgerRow({
  k,
  displayKey,
  view,
  onChange,
}: {
  k: AppSettingsKey;
  displayKey: string;
  view: AppSettingsPage;
  onChange: (key: string) => void;
}) {
  const [open, setOpen] = useState(false);
  const drifted = !!view.latest && !same(k.value, k.pinned);
  const pin = pinOf(view);
  const detailId = `key-${k.key}`;
  const by = setterOf(k);
  const colSpan = view.latest ? 5 : 4;

  return (
    <Fragment>
      <tr className={s.clickRow} data-drift={drifted || undefined} onClick={() => setOpen((o) => !o)}>
        <td>
          <button
            type="button"
            className={s.keyBtn}
            aria-expanded={open}
            aria-controls={open ? detailId : undefined}
            aria-label={k.key}
            title={k.description}
            onClick={(e) => {
              e.stopPropagation();
              setOpen((o) => !o);
            }}
          >
            <Icon icon={open ? ChevronDown : ChevronRight} size="xs" />
            <Text size="xs" mono weight="medium">{displayKey}</Text>
          </button>
        </td>
        <td className={s.valCell}>
          <Text size="xs" mono tone={k.type === 'secret' ? 'secondary' : 'primary'} truncate>
            {shortValue(k.value)}
          </Text>
        </td>
        {view.latest && (
          <td>
            {drifted ? (
              <span className={s.cluster}>
                <Tag tone="warn">changed</Tag>
                <Text size="2xs" mono tone="tertiary">
                  {k.pinned === undefined ? 'not pinned' : `${pin} pinned ${shortValue(k.pinned)}`}
                </Text>
              </span>
            ) : (
              <Text size="2xs" tone="tertiary">matches {pin}</Text>
            )}
          </td>
        )}
        <td onClick={(e) => e.stopPropagation()}>
          <Tooltip label={`set by ${by.long}, ${formatRelative(new Date(k.since), new Date(view.asOf))}`}>
            <span tabIndex={0}><Tag>{by.word}</Tag></span>
          </Tooltip>
        </td>
        <td className={s.end} onClick={(e) => e.stopPropagation()}>
          <Button size="sm" variant="tertiary" aria-label={`Change ${k.key}`} onClick={() => onChange(k.key)}>
            Change…
          </Button>
        </td>
      </tr>

      {open && (
        <tr className={s.detailRow}>
          <td colSpan={colSpan}>
            <div id={detailId} className={s.keyDetailBox}>
              <div className={s.detailTop}>
                <Text mono size="xs" weight="medium">{k.key}</Text>
                {k.description && <Text size="xs" tone="tertiary">{k.description}</Text>}
              </div>
              <dl className={s.detailGrid}>
                <dt><Label>Value</Label></dt>
                <dd><Text mono size="xs">{jsonOf(k.value)}</Text></dd>
                {view.latest && (
                  <>
                    <dt><Label>In {pin}</Label></dt>
                    <dd><Text mono size="xs" tone="tertiary">{k.pinned === undefined ? 'not pinned' : jsonOf(k.pinned)}</Text></dd>
                  </>
                )}
                {k.default !== undefined && (
                  <>
                    <dt><Label>Default</Label></dt>
                    <dd><Text mono size="xs" tone="tertiary">{jsonOf(k.default)}</Text></dd>
                  </>
                )}
                <dt><Label>Set by</Label></dt>
                <dd><Text size="xs" tone="tertiary">{by.long}, {formatRelative(new Date(k.since), new Date(view.asOf))}</Text></dd>
                {k.type && (
                  <>
                    <dt><Label>Type</Label></dt>
                    <dd><Text size="xs" tone="tertiary">{k.type}</Text></dd>
                  </>
                )}
              </dl>
            </div>
          </td>
        </tr>
      )}
    </Fragment>
  );
}

/* ============================================================================
 * TAB 2: CAPABILITIES & POLICY
 * ============================================================================ */
function CapabilitiesAndPolicyTab({
  policy,
  view,
  onChange,
}: {
  policy: AppSettingsKey[];
  view: AppSettingsPage;
  onChange: (key: string) => void;
}) {
  const caps = view.capabilities;
  const pin = pinOf(view);
  const keyOf = (c: AppCapability) => view.keys.find((k) => k.key.startsWith(`capability.${c.module}.`))?.key;

  return (
    <>
      {caps && (
        <section className={s.card} data-slot="setting-card" data-group="capabilities" aria-label="Capabilities">
          <div className={s.cardHead}>
            <span className={s.cluster}>
              <Label>Capabilities</Label>
              <Text size="xs" tone="tertiary" tnum>{caps.length} modules</Text>
              {driftIn(view, view.keys.filter((k) => k.key.startsWith('capability.'))).length > 0 && (
                <Tag tone="warn">changed since {pin}</Tag>
              )}
            </span>
          </div>

          <div className={s.tableWrap}>
            <table className={s.table} aria-label="Capabilities">
              <thead>
                <tr>
                  <th scope="col"><Label>Module</Label></th>
                  <th scope="col"><Label>Grant &amp; declaration</Label></th>
                  <th className={s.wideCol} scope="col"><Label>Permitted scope</Label></th>
                  <th className={s.end} scope="col"><Label>Action</Label></th>
                </tr>
              </thead>
              <tbody>
                {caps.map((c) => {
                  const bad = c.declared && !c.granted;
                  const capKey = keyOf(c);
                  return (
                    <tr key={c.module} data-refused={bad || undefined}>
                      <td>
                        <span className={s.cluster}>
                          <Text size="xs" weight="medium" mono>{c.module}</Text>
                          {c.kind && <Text size="2xs" tone="tertiary">{c.kind}</Text>}
                        </span>
                      </td>
                      <td>
                        <span className={s.cluster}>
                          {c.granted ? <Tag>granted</Tag> : <Tag tone="bad">refused</Tag>}
                          <Text size="2xs" tone={c.declared ? 'secondary' : 'tertiary'}>
                            {c.declared ? `declared by ${pin ? `${pin}'s` : 'the'} release` : 'not declared: unused'}
                          </Text>
                        </span>
                      </td>
                      <td className={s.wideCol}>
                        {bad ? (
                          <Text size="xs" tone="bad" weight="medium">
                            {c.detail
                              ? `${c.detail}: sessions cannot open`
                              : `the release declares it and ${view.head.environment} refuses it: sessions cannot open`}
                          </Text>
                        ) : (
                          <Text size="xs" tone="secondary">{grantWords(c)}</Text>
                        )}
                      </td>
                      <td className={s.end}>
                        {capKey ? (
                          <Button size="sm" variant="tertiary" aria-label={`Change ${capKey}`} onClick={() => onChange(capKey)}>
                            Change…
                          </Button>
                        ) : (
                          <Text size="2xs" tone="tertiary">—</Text>
                        )}
                      </td>
                    </tr>
                  );
                })}
              </tbody>
            </table>
          </div>
        </section>
      )}

      <KeyTableCard
        group="policy"
        title="Policy & placement"
        totalCount={policy.length}
        keys={policy}
        drifted={driftIn(view, policy).length}
        view={view}
        onChange={onChange}
        footer={view.placement ? (
          <Text size="xs" tone="tertiary">
            Sessions are placed at <Text size="xs" tone="secondary" weight="medium">{view.placement.at}</Text> by{' '}
            {view.placement.placer === 'custom' ? "the deployment's own placer" : 'app'}: the Go main's, read-only.
          </Text>
        ) : undefined}
      />
    </>
  );
}

/* ============================================================================
 * TAB 3: SCHEDULES
 * ============================================================================ */
function SchedulesTab({
  view,
  onChange,
}: {
  view: AppSettingsPage;
  onChange: (key: string) => void;
}) {
  const [asked, setAsked] = useState<Record<string, boolean>>({});
  const pin = pinOf(view);
  const drifted = driftIn(view, view.keys.filter((k) => k.key.startsWith('schedule.'))).length;

  const toggle = (sc: ServedSchedule) => {
    const pausing = !(asked[sc.name] ?? sc.paused);
    const route = scheduleRoute(pausing ? view.routes.pause : view.routes.resume, view.head.name, sc.name);
    would(route, pausing ? 'pause the schedule' : 'resume the schedule', { app: view.head.name, name: sc.name });
    setAsked((a) => ({ ...a, [sc.name]: pausing }));
  };

  return (
    <section className={s.card} data-slot="setting-card" data-group="schedules" aria-label="Schedules">
      <div className={s.cardHead}>
        <span className={s.cluster}>
          <Label>Schedules</Label>
          <Text size="xs" tone="tertiary" tnum>
            {view.schedules.length} {view.schedules.length === 1 ? 'schedule' : 'schedules'}
          </Text>
          {drifted > 0 && <Tag tone="warn">{drifted} changed since {pin}</Tag>}
        </span>
      </div>

      {view.schedules.length === 0 ? (
        <div className={s.cardPad}>
          <Text size="xs" tone="tertiary">The release declares no schedule.</Text>
        </div>
      ) : (
        <div className={s.tableWrap}>
          <table className={s.table} aria-label="Schedules">
            <thead>
              <tr>
                <th scope="col"><Label>Schedule</Label></th>
                <th scope="col"><Label>Cadence &amp; target</Label></th>
                <th className={s.wideCol} scope="col"><Label>State</Label></th>
                <th className={s.end} scope="col"><Label>Next tick</Label></th>
                <th className={s.end} scope="col"><Label>Actions</Label></th>
              </tr>
            </thead>
            <tbody>
              {view.schedules.map((sc) => {
                const paused = asked[sc.name] ?? sc.paused;
                const specKey = view.keys.find((k) => k.key === `schedule.${sc.name}.spec`)?.key;
                return (
                  <tr
                    key={sc.name}
                    data-paused={paused || undefined}
                    data-failing={sc.failing > 0 || undefined}
                  >
                    <td>
                      <Text size="xs" weight="medium">{sc.name}</Text>
                    </td>
                    <td>
                      <Text size="xs" tone="secondary">
                        {sc.spec ? <Text size="xs" mono>{specWords(sc.spec)}</Text> : 'no spec'}
                        {sc.ingress && <> → <EntityRef kind="ingress" app={view.head.name} id={sc.ingress} /></>}
                        {sc.root && <> › {sc.root}</>}
                        <Text size="2xs" tone="tertiary"> · overlap {sc.overlap}</Text>
                      </Text>
                    </td>
                    <td className={s.wideCol}>
                      {paused ? (
                        <Text size="xs" tone="tertiary" weight="medium">
                          paused{asked[sc.name] !== undefined && asked[sc.name] !== sc.paused ? ' (asked)' : ''}: its ticks pass without firing
                        </Text>
                      ) : sc.failing > 0 ? (
                        <span className={s.cluster}>
                          <span className={s.badGlyph}><Icon icon={Alert} size="xs" /></span>
                          <Text size="xs" tone="bad" weight="medium">
                            failed its last {sc.failing} {sc.failing === 1 ? 'tick' : 'ticks'}
                          </Text>
                          {sc.last?.error && <Text size="2xs" tone="tertiary" mono>{sc.last.error}</Text>}
                        </span>
                      ) : sc.last ? (
                        <Text size="xs" tone="tertiary">
                          went through <Time form="relative" at={sc.last.at} now={view.asOf} size="xs" />
                        </Text>
                      ) : (
                        <Text size="xs" tone="tertiary">not fired yet</Text>
                      )}
                      {asked[sc.name] === false && sc.paused && (
                        <Text size="2xs" tone="tertiary"> · resumed (asked)</Text>
                      )}
                    </td>
                    <td className={s.end}>
                      {!paused && sc.next ? (
                        <Text size="xs" tone="tertiary">
                          next <Time form="relative" at={sc.next} now={view.asOf} size="xs" />
                        </Text>
                      ) : (
                        <Text size="xs" tone="tertiary">—</Text>
                      )}
                    </td>
                    <td className={s.end}>
                      <span className={s.rowActions}>
                        <Button size="sm" icon={paused ? Play : Pause} onClick={() => toggle(sc)}>
                          {paused ? 'Resume' : 'Pause'}
                        </Button>
                        {specKey && (
                          <Button size="sm" variant="tertiary" aria-label={`Change ${specKey}`} onClick={() => onChange(specKey)}>
                            Change…
                          </Button>
                        )}
                      </span>
                    </td>
                  </tr>
                );
              })}
            </tbody>
          </table>
        </div>
      )}
    </section>
  );
}

/* ============================================================================
 * TAB 4: CONNECTIONS (2-Column Connector Cards matching Environment › Settings)
 * ============================================================================ */
const CONN_STATE: Record<ReturnType<typeof connectionState>, { tone: StatusTone; word: string }> = {
  connected: { tone: 'ok', word: 'Connected' },
  expired: { tone: 'warn', word: 'Expired' },
  'not connected': { tone: 'neutral', word: 'Not connected' },
};

function ConnectionsTab({
  app,
  asOf,
  view,
  pending,
  error,
}: {
  app: string;
  asOf: string;
  view: ConnectionsView | undefined;
  pending: boolean;
  error?: { error: unknown; source: 'mock' | 'api' };
}) {
  return (
    <section className={s.card} data-slot="setting-card" aria-label="Connections">
      <div className={s.cardHead}>
        <span className={s.cluster}>
          <Label>Connections</Label>
          <Text size="xs" tone="tertiary">
            yours — external providers {app} acts on your behalf with (tokens never cross the wire)
          </Text>
        </span>
      </div>
      <div className={s.cardPad}>
        {pending ? (
          <Text size="xs" tone="tertiary">reading your connections…</Text>
        ) : error ? (
          <ViewFailed what="Your connections" error={error.error} source={error.source} />
        ) : !view || view.connections.length === 0 ? (
          <Text size="xs" tone="tertiary">{app} declares no connection you hold: nothing to connect.</Text>
        ) : (
          <ul className={s.connGrid} aria-label="Connections">
            {view.connections.map((c) => (
              <ConnectionCard key={c.name} app={app} c={c} asOf={asOf} />
            ))}
          </ul>
        )}
      </div>
    </section>
  );
}

function ConnectionCard({ app, c, asOf }: { app: string; c: Connection; asOf: string }) {
  const [source] = useSource();
  const refresh = useRefresh(['plane.connections', app]);
  const [error, setError] = useState<string>();
  const [busy, setBusy] = useState(false);
  const st = CONN_STATE[connectionState(c)];

  const connect = async () => {
    setError(undefined);
    setBusy(true);
    try {
      const { url } = await planeWrites[source].authorize(
        app,
        c.name,
        typeof window === 'undefined' ? '' : window.location.href,
      );
      window.open(url, '_blank', 'noopener');
    } catch (e) {
      setError(refusalOf(e));
    } finally {
      setBusy(false);
    }
  };

  return (
    <li className={s.connCard} data-connection={c.name}>
      <div className={s.connTop}>
        <span className={s.cluster}>
          <Text size="sm" weight="medium">{c.name}</Text>
          <Status tone={st.tone} size="sm">{st.word}</Status>
        </span>
        <Tag mono>{c.provider}</Tag>
      </div>

      <div>
        {c.scopes.length > 0 ? (
          <CodeList items={c.scopes} label="Scopes" size="xs" />
        ) : (
          <Text size="xs" tone="tertiary">no scopes asked</Text>
        )}
      </div>

      <div className={s.connFoot}>
        <span className={s.cluster}>
          {c.obtainedAt ? (
            <Text size="2xs" tone="tertiary">
              obtained <Time form="relative" at={c.obtainedAt} now={asOf} size="xs" />
            </Text>
          ) : (
            <Text size="2xs" tone="tertiary">never connected</Text>
          )}
          {c.expiresAt && (
            <Text size="2xs" tone={c.expired ? 'warn' : 'tertiary'}>
              · {c.expired ? 'expired' : 'expires'} <Time form="relative" at={c.expiresAt} now={asOf} size="xs" />
            </Text>
          )}
        </span>

        <span className={s.rowActions}>
          <Button size="sm" icon={Connect} disabled={busy} onClick={() => { void connect(); }}>
            {c.connected && !c.expired ? 'Reconnect' : 'Connect'}
          </Button>
          {c.connected && (
            <Confirmed
              label="Revoke"
              icon={Revoke}
              question={`Revoke ${c.name}? Its calls will wait for you to connect again.`}
              verb="Revoke"
              onError={setError}
              run={async () => {
                await planeWrites[source].revoke(app, c.name);
                await refresh();
              }}
            />
          )}
        </span>
      </div>

      {error && <div role="alert"><Text size="xs" tone="bad">{error}</Text></div>}
    </li>
  );
}

/* ============================================================================
 * TAB 5: SECRETS (Framed App & Sub-Scope Vault Card)
 * ============================================================================ */
function SecretsTab({
  app,
  scope,
  asOf,
  view,
  pending,
  error,
}: {
  app: string;
  scope: string;
  asOf: string;
  view: Parameters<typeof SecretsBody>[0]['view'] | undefined;
  pending: boolean;
  error?: { error: unknown; source: 'mock' | 'api' };
}) {
  return (
    <section className={s.card} data-slot="setting-card" aria-label="Secrets">
      <div className={s.cardHead}>
        <span className={s.cluster}>
          <Label>Secrets</Label>
          <Text size="xs" tone="tertiary">
            at {scope} and under it (partitions &amp; participants) · values are never shown
          </Text>
        </span>
      </div>
      <div className={s.cardPadStack}>
        <Text as="p" size="xs" tone="secondary">
          {app}&apos;s own secrets and those scoped under it: a configuration&apos;s <Text size="xs" mono>secret:&lt;name&gt;</Text> resolves the nearest match. Environment-wide secrets live on Environment › Settings.
        </Text>
        {pending ? (
          <Text size="xs" tone="tertiary">reading the secrets…</Text>
        ) : error ? (
          <ViewFailed what="The secrets" error={error.error} source={error.source} />
        ) : view ? (
          <SecretsBody view={view} asOf={asOf} />
        ) : null}
      </div>
    </section>
  );
}

/* ============================================================================
 * DRAWERS: SINGLE-KEY CHANGE (?peek=change:<key>) & WHOLE DOCUMENT (?peek=document)
 * ============================================================================ */
function ChangeBody({ view, k }: { view: AppSettingsPage; k: AppSettingsKey }) {
  const app = view.head.name;
  const env = view.head.environment;
  const file = documentOf(view);
  const put = putLine(app, env);
  const clipboard = typeof navigator !== 'undefined' ? navigator.clipboard : undefined;
  const copy = (text: string) => { void clipboard?.writeText(text).catch(() => {}); };
  const drifted = !!view.latest && !same(k.value, k.pinned);

  return (
    <>
      <DrawerBody>
        {k.description && <DrawerSection><Text as="p" size="sm" tone="tertiary">{k.description}</Text></DrawerSection>}
        <DrawerSection title="Its value">
          <DrawerFacts>
            <DrawerFact name="Now"><Text mono size="xs">{jsonOf(k.value)}</Text></DrawerFact>
            {view.latest && (
              <DrawerFact name={`In ${view.latest.revision}`}>
                <Text mono size="xs" tone={drifted ? 'warn' : 'tertiary'}>
                  {k.pinned === undefined ? 'not pinned' : jsonOf(k.pinned)}
                </Text>
              </DrawerFact>
            )}
            <DrawerFact name="Set by">
              <Text size="xs" tone="tertiary">
                {setterOf(k).long}, {formatRelative(new Date(k.since), new Date(view.asOf))}
              </Text>
            </DrawerFact>
          </DrawerFacts>
        </DrawerSection>
        <DrawerSection title="How">
          <AgentPrompt
            prompt={`In the Arbor app ${app}, change ${k.key} in what the ${env} environment supplies it, live and without making a revision: get the environment document (\`arbor settings get --kind environment --json\`), change ${k.key} in it, and write it back whole with \`arbor settings replace --kind environment\` (not \`arbor settings set\`, which stages a revision).${k.type === 'secret' ? ' A credential stays a secret reference, never the value.' : ''} ${VIA_CLI}`}
            command={put}
          />
          <Text as="p" size="sm" tone="secondary">
            This writes what {env} supplies {app}, live: no revision is made, the sessions open now keep what they pinned, and the next publish pins it. The document is put whole, so save it as <Text size="sm" mono>{fileOf(app)}</Text>, change <Text size="sm" mono weight="medium">{k.key}</Text> in it, and put it back.{k.type === 'secret' ? ' A credential stays a reference (secret:<ref> or ${NAME}): never the value.' : ''}
          </Text>
        </DrawerSection>
        <DrawerDocument label={fileOf(app)} value={file} lines={Math.min(18, file.split('\n').length)} />
        <DrawerSection title="The put">
          <span className={s.recipeLine}>
            <span className={s.recipeText}><Text size="xs" tone="secondary" mono>{put}</Text></span>
          </span>
          <Text as="p" size="xs" tone="tertiary">
            Not <Text size="xs" mono>arbor settings set</Text>: that stages the key into the draft, and publishing the draft makes a revision.
          </Text>
        </DrawerSection>
      </DrawerBody>
      {clipboard && (
        <DrawerFoot label="Change actions">
          <Button icon={Copy} onClick={() => copy(file)}>Copy the document</Button>
          <Button icon={Copy} onClick={() => copy(put)}>Copy the put</Button>
        </DrawerFoot>
      )}
    </>
  );
}

function DocumentDrawerBody({ view }: { view: AppSettingsPage }) {
  const app = view.head.name;
  const env = view.head.environment;
  const file = documentOf(view);
  const put = putLine(app, env);
  const clipboard = typeof navigator !== 'undefined' ? navigator.clipboard : undefined;
  const copy = (text: string) => { void clipboard?.writeText(text).catch(() => {}); };

  return (
    <>
      <DrawerBody>
        <DrawerSection>
          <Text as="p" size="xs" tone="secondary">
            The complete environment document {env} supplies to {app} ({view.keys.length} keys). Save as <Text size="xs" mono>{fileOf(app)}</Text> and replace whole via <Text size="xs" mono>{put}</Text>.
          </Text>
        </DrawerSection>
        <DrawerDocument label={fileOf(app)} value={file} lines={Math.min(24, file.split('\n').length)} />
        <DrawerSection title="Replace command">
          <span className={s.recipeLine}>
            <span className={s.recipeText}><Text size="xs" tone="secondary" mono>{put}</Text></span>
          </span>
        </DrawerSection>
      </DrawerBody>
      {clipboard && (
        <DrawerFoot label="Document actions">
          <Button icon={Copy} onClick={() => copy(file)}>Copy JSON</Button>
          <Button icon={Copy} onClick={() => copy(put)}>Copy command</Button>
        </DrawerFoot>
      )}
    </>
  );
}
