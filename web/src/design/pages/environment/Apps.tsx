/*
 * The environment's Apps (docs/2026-11-07-design-console-pages.md §3.2): Find on the
 * environment, the way down. Questions: what apps do I have, what does each
 * do, and which ones are the most active? It reads one view, views/apps
 * (docs/2026-11-08-design-console-views.md §3; data/envViews.ts), from the current
 * source; an app's drawer reads the same view for that one app, with its
 * deployment details (ingresses, revisions, exposed roots) and the items
 * behind its tally.
 *
 * The page template (the kit's PageHead):
 *
 *   head        the eyebrow `Environment`, the title `Apps`, the one verb at
 *               its right (*Create app*, opening the CLI + coding-agent
 *               recipe), the fact line (how many apps, how many serving), and
 *               the page's intro.
 *   toolbar     search (past ten apps: by name and description) on the left;
 *               sort (*Most active* | *Name*, ?sort=activity|name, Most active
 *               by default) on the right when there is more than one app.
 *   the list    one single-line-per-row table at the full width: State, App
 *               (name link + hazard tally when anything waits), Description
 *               (its own wide reading column), Latest (when it was last
 *               published), Activity (proportional optical bar + turns today,
 *               or Idle), Sessions, and Spend today (zeros muted so active
 *               apps stand out). Clicking anywhere on a row other than the app
 *               link opens the app's peek drawer (?peek=app:<name>).
 */
import { useId, useMemo, useState, type MouseEvent, type ReactNode } from 'react';
import {
  AgentPrompt, Button, Command, Drawer, DrawerBody, DrawerFigures, DrawerHead, DrawerSection, EntityRef, Figure, HazardTag, Icon, Label, Money, PageHead, Cyanotype, PageIntro, Segmented, Status, Text, TextInput, Time, Tooltip, type IconGlyph,
} from '../..';
import { ArrowRight, Coin, Plus, Schedule, Search, Webhook } from '../../icons';
import { cn } from '../../cn';
import { formatMoney, formatNum, formatPercent, formatRelative } from '../../values/format';
import { useQueryState } from '../../console/query';
import { envAppsLoaders } from '../../data/env';
import { useView } from '../../data/useView';
import type { AttentionItem, EnvAppsRow, EnvAppsView } from '../../data/envViews';
import { href, routes } from '../../console/paths';
import { ViewFailed, ViewLoading } from '../../console/ViewState';
import { NeedsList } from '../app/Operations';
import { APP_STATE } from './Overview';
import s from './Apps.module.css';

const PEEK = 'peek';
export const SORT_QUERY = 'sort';
export type AppSort = 'activity' | 'name';

const SORT_OPTIONS = [
  { value: 'activity', label: 'Most active' },
  { value: 'name', label: 'Name' },
];

const LATEST_TIP = 'When the latest revision was published.';

/** Past how many apps the search appears (the card's: the breadcrumb's app switcher's threshold). */
export const SEARCH_FROM = 10;

export function EnvApps() {
  const q = useView(['env.apps'], envAppsLoaders());
  if (q.isPending) return <ViewLoading what="the apps" />;
  if (q.isError) return <ViewFailed what="The environment's apps" error={q.error} source={q.source} />;
  return <EnvAppsBody view={q.data} />;
}

/** Composite activity signal for ranking and the proportional activity bar. */
export function activityScore(r: EnvAppsRow): number {
  return r.sessions.live * 20 + r.stepsPerSecond * 25 + r.turnsToday.turns + r.sessions.openedToday * 3 + (r.spentToday > 0 ? 1 : 0);
}

/** Apps ordered by live/daily activity first (ties broken by name), or alphabetically by name. */
export function sortApps(rows: readonly EnvAppsRow[], sort: AppSort): EnvAppsRow[] {
  const copy = [...rows];
  if (sort === 'name') return copy.sort((a, b) => a.name.localeCompare(b.name));
  return copy.sort((a, b) => (
    b.sessions.live - a.sessions.live
    || b.stepsPerSecond - a.stepsPerSecond
    || b.turnsToday.turns - a.turnsToday.turns
    || b.sessions.openedToday - a.sessions.openedToday
    || b.spentToday - a.spentToday
    || a.name.localeCompare(b.name)
  ));
}

export function EnvAppsBody({ view }: { view: EnvAppsView }) {
  const q = useQueryState();
  const peek = q.get(PEEK);
  const sort: AppSort = q.get(SORT_QUERY) === 'name' ? 'name' : 'activity';
  const opening = peek?.startsWith('app:') ? peek.slice('app:'.length) : undefined;
  const [text, setText] = useState('');
  const peak = useMemo(() => Math.max(...view.apps.map(activityScore), 0), [view.apps]);
  const rows = useMemo(() => sortApps(matching(view.apps, text), sort), [view.apps, text, sort]);
  const create = () => q.set({ [PEEK]: 'create' });
  const showSearch = view.apps.length > SEARCH_FROM;
  const showSort = view.apps.length > 1;

  return (
    <div className={s.page}>
      <Head view={view} onCreate={create} />
      {view.apps.length === 0 ? (
        <section className={s.empty} aria-label="No apps yet">
          <Text as="p" size="base">
            There is no app here yet. An app is made on your own machine, in a project directory, with the Arbor CLI, and
            published here when it runs. These commands start one and put it here.
          </Text>
          <AgentNote env={view.head.name} />
          <Text as="p" size="sm" tone="secondary">Or run the commands yourself:</Text>
          <Recipe env={view.head.name} />
        </section>
      ) : (
        <>
          {(showSearch || showSort) && (
            <div className={s.toolbar}>
              {showSearch && (
                <span className={s.search}>
                  <TextInput size="sm" icon={Search} type="search" aria-label="Search apps" placeholder="Name or what it does" value={text} onChange={(e) => setText(e.target.value)} />
                </span>
              )}
              {showSort && (
                <span className={s.sort}>
                  <Segmented
                    size="sm"
                    label="Sort apps"
                    options={SORT_OPTIONS}
                    value={sort}
                    onChange={(v) => q.set({ [SORT_QUERY]: v === 'activity' ? null : v }, { replace: true })}
                  />
                </span>
              )}
            </div>
          )}
          <section className={s.list} aria-label="Apps list">
            <table className={s.table} aria-label="Apps">
              <thead>
                <tr>
                  <th className={s.cState} scope="col"><Label>State</Label></th>
                  <th className={s.cApp} scope="col"><Label>App</Label></th>
                  <th className={s.cDesc} scope="col"><Label>Description</Label></th>
                  <th className={s.cLive} scope="col"><Tooltip label={LATEST_TIP}><span tabIndex={0}><Label>Latest</Label></span></Tooltip></th>
                  <th className={s.cActivity} scope="col"><Label>Activity</Label></th>
                  <th className={cn(s.cSessions, s.num)} scope="col"><Label>Sessions</Label></th>
                  <th className={cn(s.cSpent, s.num)} scope="col"><Label>Spend today</Label></th>
                </tr>
              </thead>
              <tbody>
                {rows.length === 0 ? (
                  <tr className={s.none}>
                    <td colSpan={COLS}>
                      <span className={s.noneIn}>
                        <Text tone="tertiary">No apps match.</Text>
                        <Button size="sm" variant="tertiary" onClick={() => setText('')}>Clear the search</Button>
                      </span>
                    </td>
                  </tr>
                ) : rows.map((r) => (
                  <AppRow
                    key={r.name}
                    row={r}
                    asOf={view.asOf}
                    share={peak > 0 ? activityScore(r) / peak : 0}
                    onOpen={() => q.set({ [PEEK]: `app:${r.name}` })}
                  />
                ))}
              </tbody>
            </table>
          </section>
        </>
      )}
      <Drawer open={peek === 'create'} onClose={() => q.close(PEEK)}>
        <DrawerHead kind="App" title="Create app" />
        {peek === 'create' && (
          <DrawerBody>
            <DrawerSection>
              <Text as="p" tone="secondary">
                Arbor apps are not made in this console. You make one with the Arbor CLI in a project directory on your machine
                (keep it in git like any other code), and publish it to this environment when it runs. It appears on this page
                the moment it is published.
              </Text>
              <Text as="p" tone="secondary">
                <Text tone="secondary" mono>arbor init</Text> starts the project. It writes <Text tone="secondary" mono>arbor.yaml</Text> (the
                app's name and the environments it publishes to), <Text tone="secondary" mono>app.ts</Text> (a small app that already
                runs), <Text tone="secondary" mono>package.json</Text> (its version), a <Text tone="secondary" mono>prompts/</Text> folder,
                a README and an <Text tone="secondary" mono>AGENTS.md</Text> for a coding agent. You, or your coding agent, then
                publish it with <Text tone="secondary" mono>arbor deploy</Text>.
              </Text>
            </DrawerSection>
            {/* the prompt first: the CLI is mostly driven by a person's coding agent */}
            <DrawerSection title="Tell your coding agent"><AgentNote env={view.head.name} /></DrawerSection>
            <DrawerSection title="Or run the commands yourself"><Recipe env={view.head.name} /></DrawerSection>
          </DrawerBody>
        )}
      </Drawer>
      <Drawer open={opening !== undefined} onClose={() => q.close(PEEK)}>
        {opening && <AppPeek name={opening} />}
      </Drawer>
    </div>
  );
}

/** The apps whose name or summary holds the text (any case); every app for none. */
export function matching(rows: readonly EnvAppsRow[], text: string): EnvAppsRow[] {
  const t = text.trim().toLowerCase();
  if (!t) return [...rows];
  return rows.filter((r) => r.name.toLowerCase().includes(t) || (r.summary ?? '').toLowerCase().includes(t));
}

/* The head: the page's name, the environment's health, the card's one verb, the intro. */

/** The page's intro (docs/2026-11-07-design-console-pages.md §2, owner review 2026-11-10). */
export const INTRO = 'An app is built in a project with the Arbor CLI and published here, each publish a new revision; its ingresses choose which revision new sessions run. An app with the warning mark has something waiting on someone.';

function Head({ view, onCreate }: { view: EnvAppsView; onCreate: () => void }) {
  const n = view.apps.length;
  const serving = view.apps.filter((a) => a.state === 'serving').length;
  return (
    <PageHead
      banner={<Cyanotype page="env.apps" />}
      eyebrow="Environment"
      title="Apps"
      actions={<Button size="sm" icon={Plus} onClick={onCreate}>Create app</Button>}
      facts={n > 0 ? (
        <Text as="p" tone="secondary">
          <Parts>
            <span><Fact>{n}</Fact> {n === 1 ? 'app' : 'apps'}</span>
            <span><Fact>{serving}</Fact> serving</span>
          </Parts>
        </Text>
      ) : undefined}
      intro={<PageIntro>{INTRO}</PageIntro>}
    />
  );
}

/** This console's own address, the node a project publishes to; none where there is no window (a test). */
function nodeHost(): string | undefined {
  try {
    return typeof window !== 'undefined' && window.location.origin && window.location.origin !== 'null' ? window.location.origin : undefined;
  } catch {
    return undefined;
  }
}

/**
 * The recipe: the CLI's commands with this environment filled in, each with
 * its copy control. The local environment is the dev node's (no env add, no
 * login); any other is added to the project by its host, then logged in to.
 */
export function recipeOf(env: string, host: string = '<this node\'s URL>'): { what: string; command: string }[] {
  const remote = env !== 'local';
  return [
    { what: 'Start a project in a new directory (it writes arbor.yaml, app.ts, AGENTS.md and the rest):', command: 'arbor init --name <app>' },
    ...(remote ? [
      { what: `Tell the project about this environment, ${env}:`, command: `arbor env set --name ${env} --host ${host}` },
      { what: 'Sign in to it (with the invite code an operator gave you):', command: `arbor env login --env ${env} --code <invite>` },
    ] : [{ what: 'Run it on your machine while you work on it:', command: 'arbor dev watch' }]),
    { what: 'Publish it here:', command: `arbor deploy --env ${env}` },
  ];
}

/** What to paste into a coding agent: where the docs are, and the commands in order. */
export function agentNoteOf(env: string): string {
  return [
    'Build an Arbor app in this directory.',
    'Arbor\'s documentation ships in the arbor binary: read `arbor docs get docs/agent.md` first, and search it with `arbor docs search <words>`.',
    'Start the project with `arbor init --name <app>` (it writes arbor.yaml, app.ts and an AGENTS.md with the rest of these instructions),',
    'run it locally with `arbor dev watch` while you work,',
    `and publish it to the ${env} environment with \`arbor deploy --env ${env}\` when it runs.`,
    'Every command takes --json, so you can read its result.',
  ].join(' ');
}

function Recipe({ env }: { env: string }) {
  return (
    <ol className={s.recipe}>
      {recipeOf(env, nodeHost()).map((c) => (
        <li key={c.command} className={s.step}>
          <Text size="xs" tone="tertiary">{c.what}</Text>
          <Command text={c.command} />
        </li>
      ))}
    </ol>
  );
}

/** The paragraph for a coding agent, the kit's prompt to copy. */
function AgentNote({ env }: { env: string }) {
  return <AgentPrompt prompt={agentNoteOf(env)} lead="Paste this into your coding agent (Claude Code, Cursor, Codex…), in a new project directory" />;
}

/* The list. */

const COLS = 7;

/** The hazard tally in words, the kinds with a count only: `1 call held · 1 stopped · 1 failed · 1 webhook failing`. */
export function tallyWords(t: Omit<EnvAppsRow['needsMe'], 'sessions'>): string[] {
  const parts: [number, string][] = [
    [t.held, t.held === 1 ? 'call held' : 'calls held'], [t.parked, 'stopped'], [t.failed, 'failed'],
    [t.webhook, t.webhook === 1 ? 'webhook failing' : 'webhooks failing'], [t.schedule, t.schedule === 1 ? 'schedule failing' : 'schedules failing'],
  ];
  return parts.filter(([n]) => n > 0).map(([n, w]) => `${n} ${w}`);
}

/** The tally's words with the runtime's own terms, for its tooltip. */
const TALLY_GLOSS = 'held: a tool call waiting for a person to approve or answer it · stopped: an actor parked by a cap or by its retries running out, waiting for a person · failed: a turn that ended in an error';

/** Past how many the ingresses and the roots are condensed to a count. */
export const NAMED = { ingresses: 2, roots: 3 } as const;

/** How many wait on a human in an app, inside its sessions and outside them. */
export const tallyOf = (t: Omit<EnvAppsRow['needsMe'], 'sessions'>) => t.held + t.failed + t.parked + t.webhook + t.schedule;

/** An ingress and its revision: `canary → r2`; one that resolves to none yet alone. */
const arrow = (name: string, revision: string | undefined) => (revision ? `${name} → ${revision}` : name);

/** The ingress kinds an app has, each once, in the order its ingresses list them. */
export const kindsOf = (r: EnvAppsRow) => [...new Set(r.ingresses.map((g) => g.kind))];

/** A list named up to `max`, the rest a count: `canary → r1 · stable → r2`, or `canary → r1 · +3 more`. */
export function namedOf(items: readonly string[], max: number, one: string, many: string): { shown: string; rest: number } {
  if (items.length <= max) return { shown: items.join(' · '), rest: 0 };
  const head = items.slice(0, max - 1);
  const rest = items.length - head.length;
  return { shown: `${head.join(' · ')} · +${rest} more ${rest === 1 ? one : many}`, rest };
}

function ActivityMeter({ share }: { share: number }) {
  const grad = useId();
  const w = share > 0 ? Math.max(6, Math.round(share * 56)) : 0;
  return (
    <svg className={s.meter} viewBox="0 0 56 6" aria-hidden="true">
      <defs>
        <linearGradient id={grad} x1="0" y1="0" x2="1" y2="0">
          <stop offset="0%" stopColor="var(--accent)" />
          <stop offset="100%" stopColor="var(--lane-4)" />
        </linearGradient>
      </defs>
      <rect className={s.meterTrack} x="0" y="1" width="56" height="4" rx="2" />
      {w > 0 && <rect className={s.meterFill} x="0" y="1" width={w} height="4" rx="2" fill={`url(#${grad})`} />}
    </svg>
  );
}

function AppRow({ row: r, asOf, share, onOpen }: { row: EnvAppsRow; asOf: string; share: number; onOpen: () => void }) {
  const st = APP_STATE[r.state];
  const tally = tallyWords(r.needsMe);
  const turns = r.turnsToday.turns;
  const active = turns > 0 || r.stepsPerSecond > 0 || r.sessions.live > 0 || r.sessions.openedToday > 0;
  // the name is the way down; anywhere else on the row peeks
  const stop = (e: MouseEvent) => e.stopPropagation();
  return (
    <tr className={s.row} onClick={onOpen} data-needs={tally.length > 0 || undefined} data-active={active || undefined}>
      <td className={s.cState}><Status tone={st.tone} size="sm">{st.word}</Status></td>
      <td className={s.cApp}>
        <span className={s.nameLine}>
          <a className={s.name} href={href(routes.app(r.name))} onClick={stop}>
            <Text weight="medium">{r.name}</Text>
          </a>
          {tally.length > 0 && (
            <span className={s.tally} title={`${tallyOf(r.needsMe)} waiting on someone${r.needsMe.sessions > 0 ? `, in ${r.needsMe.sessions} ${r.needsMe.sessions === 1 ? 'session' : 'sessions'}` : ''}. ${TALLY_GLOSS}`}>
              <span className={s.hazard}><Icon icon={HazardTag} size="sm" /></span>
              <Text size="xs" tone="warn" weight="medium" tnum>{tally.join(' · ')}</Text>
            </span>
          )}
        </span>
      </td>
      <td className={s.cDesc}>
        {r.summary ? (
          <span className={s.desc}>
            <Text size="sm" tone="secondary" truncate title={r.summary}>{r.summary}</Text>
          </span>
        ) : (
          <Text size="sm" tone="tertiary">—</Text>
        )}
      </td>
      <td className={s.cLive}>
        {r.live ? (
          <span title={`${arrow(r.live.ingress, r.live.revision)} · release ${r.live.release}`}>
            <Time form="relative" at={r.live.publishedAt} now={asOf} size="sm" tone="secondary" />
          </span>
        ) : (
          <Text size="xs" tone="tertiary">unpublished</Text>
        )}
      </td>
      <td className={s.cActivity}>
        <span className={s.activityCell}>
          {share > 0 && <ActivityMeter share={share} />}
          <span className={s.activityWords}>
            {turns > 0 || r.stepsPerSecond > 0 ? (
              <>
                <Text size="sm" tnum>{formatNum(turns)} {turns === 1 ? 'turn' : 'turns'}</Text>
                {r.stepsPerSecond > 0 && <Text size="xs" tone="tertiary" tnum> · {r.stepsPerSecond.toFixed(1)}/s</Text>}
              </>
            ) : r.sessions.live > 0 || r.sessions.openedToday > 0 ? (
              <Text size="xs" tone="secondary">active</Text>
            ) : (
              <Text size="xs" tone="tertiary">Idle</Text>
            )}
          </span>
        </span>
      </td>
      <td className={cn(s.cSessions, s.num)}>
        <Text size="sm" tone={r.sessions.live > 0 ? 'primary' : 'tertiary'} weight={r.sessions.live > 0 ? 'medium' : 'normal'} tnum>
          {formatNum(r.sessions.live)}
        </Text>
        <span className={s.unit}><Text size="xs" tone="tertiary"> live</Text></span>
      </td>
      <td className={cn(s.cSpent, s.num)}>
        <Money micros={r.spentToday} tone={r.spentToday > 0 ? 'primary' : 'tertiary'} />
      </td>
    </tr>
  );
}

/* The app's drawer: the app Overview's above the fold, from views/apps asked for the one app. */

function AppPeek({ name }: { name: string }) {
  const q = useView(['env.apps', { app: name }], envAppsLoaders({ app: name }));
  const r = q.data?.apps[0];
  if (q.data && r) return <AppPeekBody row={r} asOf={q.data.asOf} />;
  return (
    <>
      <DrawerHead kind="App" title={name} page={{ href: href(routes.app(name)), label: 'Open page' }} />
      <DrawerBody>
        {q.isPending ? <Text tone="tertiary">Reading the app…</Text>
          : q.isError ? <ViewFailed what="The app" error={q.error} source={q.source} />
          : <Text tone="tertiary">No app {name} in {q.data.head.name}.</Text>}
      </DrawerBody>
    </>
  );
}

const OUTSIDE: Record<string, { icon: IconGlyph; word: string }> = {
  webhook: { icon: Webhook, word: 'Webhook' },
  schedule: { icon: Schedule, word: 'Schedule' },
  unpriced: { icon: Coin, word: 'No price' },
};

export function AppPeekBody({ row: r, asOf }: { row: EnvAppsRow; asOf: string }) {
  const st = APP_STATE[r.state];
  const sessions = r.items?.sessions ?? [];
  const outside = r.items?.outside ?? [];
  const n = tallyOf(r.needsMe);
  const errors = r.turnsToday.turns > 0 ? formatPercent(r.turnsToday.failed / r.turnsToday.turns) : '—';
  const primary = sessions.find((i) => i.kind === 'held' && i.mayAnswer && i.state !== 'answered');
  const deployed = r.lastDeploy && (r.lastDeploy.at !== r.live?.publishedAt || r.lastDeploy.ingress !== r.live?.ingress) ? r.lastDeploy : undefined;
  return (
    <>
      <DrawerHead kind="App" title={r.name} state={<Status tone={st.tone}>{st.word}</Status>} page={{ href: href(routes.app(r.name)), label: 'Open page' }} />
      <DrawerBody>
        <DrawerSection>
          {r.summary && <Text as="p" tone="secondary">{r.summary}</Text>}
          <Text as="p" size="sm" tone="secondary">
            <Parts>
              {r.live ? (
                <>
                  <span>ingress <EntityRef kind="ingress" app={r.name} id={r.live.ingress} weight="medium" /> → <EntityRef kind="revision" app={r.name} id={r.live.revision} weight="medium" /></span>
                  <span>release <EntityRef kind="release" app={r.name} id={r.live.release} weight="medium" /></span>
                  <span>published <Fact>{formatRelative(new Date(r.live.publishedAt), new Date(asOf))}</Fact>{r.live.publishedBy && <> by <Fact>{r.live.publishedBy}</Fact></>}</span>
                </>
              ) : <span>nothing published</span>}
              {deployed && <span>last deploy <Fact>{arrow(deployed.ingress, deployed.revision)}</Fact>, {formatRelative(new Date(deployed.at), new Date(asOf))}{deployed.by ? ` by ${deployed.by}` : ''}</span>}
              <span>{r.ingresses.length} {r.ingresses.length === 1 ? 'ingress' : 'ingresses'} <Fact>{kindsOf(r).join(', ')}</Fact></span>
              <span>roots <Fact>{r.roots.map((x) => x.name).join(', ')}</Fact></span>
            </Parts>
          </Text>
        </DrawerSection>
        {/* the app Overview's figures, small and unboxed: a drawer is a peek, not a page of cards */}
        <DrawerFigures>
          <Figure size="sm" label="Live sessions" value={String(r.sessions.live)} sub={`${r.sessions.openedToday} opened today`} />
          <Figure size="sm" label="Needs me" value={n > 0 ? <span className={s.warnInk}>{n}</span> : '0'} sub="waiting" />
          <Figure size="sm" label="Spend today" value={formatMoney(r.spentToday)} sub="since midnight" />
          <Figure size="sm" label="Error rate" value={errors} sub={`${r.turnsToday.failed} of ${r.turnsToday.turns} turns`} />
          <Figure size="sm" label="Steps per second" value={r.stepsPerSecond.toFixed(1)} sub="last minute" />
        </DrawerFigures>
        {/* needs me's rows as the app Overview draws them, each with its one-choice verbs or the way to its page */}
        <DrawerSection title="Needs me" aside={<Text size="sm" weight={n > 0 ? 'medium' : 'normal'} tone={n > 0 ? 'warn' : 'tertiary'} tnum>{n === 0 ? 'nothing waiting' : tallyWords(r.needsMe).join(' · ')}</Text>}>
          {sessions.length > 0 && <NeedsList app={r.name} items={sessions} now={asOf} primary={primary?.kind === 'held' ? primary.callId : undefined} />}
          {outside.length > 0 && (
            <ul className={s.outside}>
              {outside.map((i) => <OutsideItem key={`${i.kind}:${i.since}`} item={i} now={asOf} />)}
            </ul>
          )}
        </DrawerSection>
      </DrawerBody>
    </>
  );
}

/** A failure outside the sessions (a webhook, a schedule): its icon and word, the view's sentence and since when, Open to the page that owns it. */
function OutsideItem({ item, now }: { item: AttentionItem; now: string }) {
  const { navigate } = useQueryState();
  const kind = OUTSIDE[item.kind] ?? { icon: HazardTag, word: item.kind };
  return (
    <li className={s.outsideItem}>
      <span className={s.outsideIcon}><Icon icon={kind.icon} size="md" /></span>
      <Text weight="medium">{kind.word}</Text>
      <span className={s.outsideText}>
        <Text>{item.what}</Text>
        <Text size="xs" tone="tertiary">since <Time form="relative" at={item.since} now={now} size="xs" /></Text>
      </span>
      <span className={s.outsideVerb}>
        {item.routes.open && <Button size="sm" icon={ArrowRight} onClick={() => navigate(routes.page(item.routes.open))}>Open</Button>}
      </span>
    </li>
  );
}

function Fact({ children }: { children: ReactNode }) {
  return <Text tone="secondary" weight="medium">{children}</Text>;
}

/** A value's parts on one line with a middot between them; a part that starts a line has its middot clipped. */
function Parts({ children }: { children: ReactNode }) {
  return <span className={s.parts}><span className={s.partsIn} data-slot="parts">{children}</span></span>;
}
