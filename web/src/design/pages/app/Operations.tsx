/*
 * An app's Operations (docs/2026-11-07-design-console-pages.md §3.7.1): Handle the app.
 * Question: does anything in it need me, and how is it running right now?
 *
 *   head        Unified PageHead (`App` eyebrow, `Operations` title, steady state,
 *               app / environment / live ingress / staged draft facts).
 *   telemetry   4-cell Aggregate Operational Telemetry Deck covering app-wide signals
 *               not found on Sessions, Deployments, Revisions, or Spend:
 *                 1. Intraday pulse (today's spend, delta vs yesterday, peak/hr,
 *                    avg/session, 00:00 → 24:00 hourly bar + trendline)
 *                 2. Fleet load (active sessions, opened today, proportional 4-state
 *                    Running / Waiting / Parked / Idle bar)
 *                 3. Throughput (steps/s over last minute, steps/turn density,
 *                    steps committed today)
 *                 4. Reliability (turn success vs error rate, proportional bar)
 *   needs me    Scalable single-line 6-column Triage Ledger (`Type · Session · Actor ·
 *               Detail · Waiting · Actions`) ordered by urgency (expiring approvals
 *               first), with kind filters, keyword search, `Rows | Grouped` source
 *               folding on spikes, and a URL-addressable `?peek=need:<key>` Triage
 *               Inspector Drawer for full prompts and tool arguments.
 *
 * Also exports `NeedsList`, `KIND`, `sinceOf`, `Hours`, `quietOf`, `Quiet`, and
 * `sessionsInOrder` for `Apps.tsx`, `Sessions.tsx`, and `OpsBar.tsx`.
 */
import { Fragment, useMemo, useState, type MouseEvent } from 'react';
import {
  ActorName, Button, Deadline, Drawer, DrawerBody, DrawerFact, DrawerFacts,
  DrawerFoot, DrawerHead, DrawerSection, EntityRef, Icon, KatakanaMark, Label,
  PageHead, PageIntro, Segmented, Status, Tag, Text, TextInput, Time,
  type IconGlyph, type StatusTone,
} from '../..';
import {
  Alert, ArrowRight, Check, ChevronDown, ChevronRight, Coin, Held, Pause,
  Search, X,
} from '../../icons';
import { cn } from '../../cn';
import { formatMoney, formatNum, formatPercent, sessionName } from '../../values/format';
import { useQueryState } from '../../console/query';
import { appOverviewLoaders } from '../../data/app';
import { useView } from '../../data/useView';
import { waitingOn } from '../../data/views';
import { isAnswered, useAnsweredVersion, useSettledApp } from '../../data/answered';
import { alreadyWords, approval, useSessionWrites, useWrite } from '../../data/sessionWrites';
import type { AppNeedsMeItem, AppOverviewView, AppSessionRow, AppSessionState } from '../../data/appViews';
import { href, routes } from '../../console/paths';
import { ViewFailed, ViewLoading } from '../../console/ViewState';
import {
  AnsweredNote, DECLINED, HeldVerbs, heldWaits, heldWord, INTERRUPTED_WORD,
  promptHead, useAnsweredCall,
} from '../session/HeldVerbs';
import { answerPeek } from '../session/Overview';
import { Fact, STATE } from './AppFacts';
import s from './Operations.module.css';

export function AppOperations({ name }: { name: string }) {
  const q = useView(['app.overview', name], appOverviewLoaders(name));
  if (q.isPending) return <ViewLoading what="the app" />;
  if (q.isError) return <ViewFailed what="The app's operations" error={q.error} source={q.source} />;
  return <AppOperationsBody view={q.data} />;
}

export const INTRO = 'Triage held calls, failed turns, and parked sessions across this app, alongside live throughput, reliability, and fleet load.';

const PEEK = 'peek';
const PAGE_STEP = 12;

type KindFilter = 'all' | 'held' | 'failed' | 'park';
type GroupMode = 'rows' | 'grouped';

/** A verb's stand-in until it is wired: logs what it would call. */
function would(route: string, what: string, args: Record<string, unknown> = {}) {
  console.info(`[console] ${what} → ${route}`, args);
}

/** When an item started waiting. */
export const sinceOf = (n: AppNeedsMeItem) => (n.kind === 'failed' ? n.at : n.since);

export const KIND: Record<AppNeedsMeItem['kind'], { icon: IconGlyph; word: string }> = {
  held: { icon: Held, word: 'Held call' },
  failed: { icon: Alert, word: 'Failed' },
  park: { icon: Pause, word: 'Parked' },
};

export const SESSION_STATE: Record<AppSessionState, { tone: StatusTone; word: string }> = {
  running: { tone: 'live', word: 'Running' },
  idle: { tone: 'neutral', word: 'Idle' },
  waiting: { tone: 'warn', word: 'Waiting' },
  parked: { tone: 'warn', word: 'Parked' },
};

/** The ones with something waiting first, each group in the view's order (by last activity). */
export function sessionsInOrder(rows: readonly AppSessionRow[]): AppSessionRow[] {
  return [...rows.filter((r) => r.waiting > 0), ...rows.filter((r) => r.waiting === 0)];
}

/** Nothing live, nothing opened today, nothing spent, nothing waiting: a band of zeros would say nothing. */
export const quietOf = (v: AppOverviewView) =>
  v.sessions.count === 0 && v.sessions.openedToday === 0 && v.spendToday.spent === 0 && v.needsMe.length === 0;

export function Quiet() {
  return <Text as="p" tone="tertiary">No sessions today, so nothing spent.</Text>;
}

/** The page's one primary: the first held call (in urgency order) still waiting on this reader. */
export function usePrimaryCall(view: AppOverviewView): string | undefined {
  const ordered = useMemo(() => sortByUrgency(view.needsMe), [view.needsMe]);
  const held = ordered.filter((n): n is Extract<AppNeedsMeItem, { kind: 'held' }> => n.kind === 'held');
  useAnsweredVersion();
  useSettledApp(view.head.name, held.map((h) => [h.session.id, h.callId] as const));
  return held.find((h) => !h.interrupted && h.mayAnswer && h.state !== 'answered' && !isAnswered(view.head.name, h.session.id, h.callId))?.callId;
}

export function AppOperationsBody({ view }: { view: AppOverviewView }) {
  const q = useQueryState();
  const sortedItems = useMemo(() => sortByUrgency(view.needsMe), [view.needsMe]);
  const primary = usePrimaryCall(view);
  const telemetry = useMemo(() => summarizeTelemetry(view), [view]);
  const st = STATE[view.head.state];

  const peek = q.get(PEEK) ?? '';
  const peekNeedKey = peek.startsWith('need:') ? peek.slice('need:'.length) : undefined;
  const activeNeed = peekNeedKey ? sortedItems.find((i) => itemKey(i) === peekNeedKey) : undefined;

  return (
    <div className={s.page}>
      <PageHead
        banner={<KatakanaMark />}
        eyebrow="App"
        title="Operations"
        state={<Status tone={st.tone}>{st.word}</Status>}
        intro={<PageIntro>{INTRO}</PageIntro>}
        facts={(
          <Text as="p" tone="secondary">
            <span className={s.parts}>
              <span className={s.partsIn} data-slot="parts">
                <span>app <Fact>{view.head.name}</Fact></span>
                <span>environment <Fact>{view.head.environment}</Fact></span>
                {view.head.live && (
                  <span>
                    ingress <EntityRef kind="ingress" app={view.head.name} id={view.head.live.ingress} weight="medium" /> →{' '}
                    <EntityRef kind="revision" app={view.head.name} id={view.head.live.revision} weight="medium" />
                  </span>
                )}
                {view.draft && (
                  <span>
                    draft <a className={s.inlineLink} href={href(routes.revision(view.head.name, 'draft'))}>{view.draft.changes} staged</a>
                  </span>
                )}
              </span>
            </span>
          </Text>
        )}
      />

      {quietOf(view) ? (
        <Quiet />
      ) : (
        <>
          <TelemetryDeck telemetry={telemetry} />
          <NeedsMeLedger
            app={view.head.name}
            now={view.asOf}
            items={sortedItems}
            primary={primary}
            onPeek={(item) => q.set({ [PEEK]: `need:${itemKey(item)}` })}
          />
        </>
      )}

      <NeedInspectorDrawer
        app={view.head.name}
        now={view.asOf}
        item={activeNeed}
        primary={activeNeed?.kind === 'held' && activeNeed.callId === primary}
        onClose={() => q.close(PEEK)}
      />
    </div>
  );
}

/* ============================================================================
 * INTRADAY HOURLY BAR + TRENDLINE CHART (00:00 → 24:00)
 * ============================================================================ */
export function Hours({ hourly }: { hourly: readonly number[] }) {
  const peak = Math.max(...hourly, 1);
  const now = hourly.length - 1;
  const caps = hourly.map((v, i) => {
    const y = (48 - Math.max(0.5, (v / peak) * 46)).toFixed(2);
    return `M${(i * 10 + 1.5).toFixed(1)} ${y}H${(i * 10 + 8.5).toFixed(1)}`;
  }).join(' ');
  const curve = hourly.map((v, i) => {
    const x = (i * 10 + 5).toFixed(1);
    const y = (48 - Math.max(0.5, (v / peak) * 46)).toFixed(2);
    return `${i === 0 ? 'M' : 'L'}${x} ${y}`;
  }).join(' ');
  return (
    <div className={s.hours} data-slot="hours-wrap">
      <svg className={s.bars} data-slot="hours" viewBox="0 0 240 48" preserveAspectRatio="none" role="img" aria-label={`spend by the hour, ${hourly.length} hours so far today`}>
        <line data-slot="hours-grid" x1="0" x2="240" y1="16" y2="16" vectorEffect="non-scaling-stroke" />
        <line data-slot="hours-grid" x1="0" x2="240" y1="32" y2="32" vectorEffect="non-scaling-stroke" />
        <line data-slot="hours-peak" x1="0" x2="240" y1="2" y2="2" vectorEffect="non-scaling-stroke" />
        {hourly.map((v, i) => {
          const h = Math.max(0.5, (v / peak) * 46);
          return <rect key={i} x={i * 10 + 1.5} y={48 - h} width={7} height={h} data-now={i === now || undefined} />;
        })}
        <path data-slot="hours-curve" d={curve} fill="none" vectorEffect="non-scaling-stroke" />
        <path data-slot="hours-caps" d={caps} fill="none" vectorEffect="non-scaling-stroke" />
        <line data-slot="hours-axis" x1="0" x2="240" y1="47.75" y2="47.75" vectorEffect="non-scaling-stroke" />
      </svg>
      <span className={s.axis} aria-hidden="true">
        <Text size="2xs" tone="tertiary" tnum>00:00</Text>
        <Text size="2xs" tone="tertiary" tnum>12:00</Text>
        <Text size="2xs" tone="tertiary" tnum>24:00</Text>
      </span>
    </div>
  );
}

/* ============================================================================
 * 4-CELL AGGREGATE TELEMETRY DECK
 * ============================================================================ */
interface AppTelemetrySummary {
  spent: number;
  deltaText: string;
  peakHourSpend: number;
  avgSessionSpend: number;
  hourly: readonly number[];
  activeSessions: number;
  openedToday: number;
  stateCounts: { running: number; waiting: number; parked: number; idle: number };
  stepsPerSec: number;
  stepsToday: number;
  stepsPerTurn: string;
  turns: number;
  failedTurns: number;
  successRate: string;
  errorRate: string;
}

function summarizeTelemetry(view: AppOverviewView): AppTelemetrySummary {
  const { spendToday, sessions, turnsToday, steps } = view;
  const deltaRatio = spendToday.prior > 0 ? (spendToday.spent - spendToday.prior) / spendToday.prior : 0;
  const deltaSign = deltaRatio > 0 ? '+' : '';
  const deltaText = spendToday.prior > 0
    ? `${deltaSign}${(deltaRatio * 100).toFixed(1)}% vs yesterday`
    : 'no prior baseline';
  const peakHourSpend = spendToday.hourly.length > 0 ? Math.max(...spendToday.hourly) : 0;
  const denomSessions = Math.max(sessions.openedToday, sessions.count, 1);
  const avgSessionSpend = Math.round(spendToday.spent / denomSessions);

  const rawCounts = { running: 0, waiting: 0, parked: 0, idle: 0 };
  for (const r of sessions.rows) rawCounts[r.state] += 1;
  rawCounts.idle += Math.max(0, sessions.count - sessions.rows.length);

  const stepsPerTurn = turnsToday.turns > 0 ? (steps.today / turnsToday.turns).toFixed(1) : '—';
  const okTurns = Math.max(0, turnsToday.turns - turnsToday.failed);
  const successRate = turnsToday.turns > 0 ? formatPercent(okTurns / turnsToday.turns) : '—';
  const errorRate = turnsToday.turns > 0 ? formatPercent(turnsToday.failed / turnsToday.turns) : '—';

  return {
    spent: spendToday.spent,
    deltaText,
    peakHourSpend,
    avgSessionSpend,
    hourly: spendToday.hourly,
    activeSessions: sessions.count,
    openedToday: sessions.openedToday,
    stateCounts: rawCounts,
    stepsPerSec: steps.perSecond,
    stepsToday: steps.today,
    stepsPerTurn,
    turns: turnsToday.turns,
    failedTurns: turnsToday.failed,
    successRate,
    errorRate,
  };
}

function TelemetryDeck({ telemetry: t }: { telemetry: AppTelemetrySummary }) {
  return (
    <section className={s.telemetryDeck} data-slot="setting-card" aria-label="App telemetry">
      <div className={s.teleCell} role="region" aria-label="Intraday pulse">
        <div className={s.cellTop}>
          <Label>Intraday pulse</Label>
          <Text size="2xs" tone="tertiary" tnum>{t.deltaText}</Text>
        </div>
        <div className={s.metricMain}>
          <span className={s.bigNum}>{formatMoney(t.spent)}</span>
          <Text size="xs" tone="tertiary" tnum>peak {formatMoney(t.peakHourSpend)}/h · {formatMoney(t.avgSessionSpend)}/sess</Text>
        </div>
        <Hours hourly={t.hourly} />
      </div>

      <div className={s.teleCell} role="region" aria-label="Fleet load">
        <div className={s.cellTop}>
          <Label>Fleet load</Label>
          <Text size="2xs" tone="tertiary" tnum>{t.openedToday} opened today</Text>
        </div>
        <div className={s.metricMain}>
          <span className={s.bigNum}>{t.activeSessions}</span>
          <Text size="xs" tone="secondary">active sessions</Text>
        </div>
        <FleetDistributionMeter counts={t.stateCounts} />
      </div>

      <div className={s.teleCell} role="region" aria-label="Throughput">
        <div className={s.cellTop}>
          <Label>Throughput</Label>
          <Text size="2xs" tone="tertiary" tnum>{t.stepsPerTurn} steps / turn</Text>
        </div>
        <div className={s.metricMain}>
          <span className={s.bigNum}>{t.stepsPerSec.toFixed(1)}/s</span>
          <Text size="xs" tone="secondary">last min</Text>
        </div>
        <div className={s.subRow}>
          <Text size="xs" tone="tertiary" tnum>{formatNum(t.stepsToday)} steps committed today</Text>
        </div>
      </div>

      <div className={s.teleCell} role="region" aria-label="Reliability">
        <div className={s.cellTop}>
          <Label>Reliability</Label>
          <Text size="2xs" tone={t.failedTurns > 0 ? 'warn' : 'tertiary'} tnum>{t.errorRate} errors</Text>
        </div>
        <div className={s.metricMain}>
          <span className={cn(s.bigNum, t.failedTurns === 0 && s.okNum)}>{t.successRate}</span>
          <Text size="xs" tone="secondary">succeeded</Text>
        </div>
        <ReliabilityMeter turns={t.turns} failed={t.failedTurns} />
      </div>
    </section>
  );
}

function FleetDistributionMeter({
  counts,
}: {
  counts: { running: number; waiting: number; parked: number; idle: number };
}) {
  const total = Math.max(1, counts.running + counts.waiting + counts.parked + counts.idle);
  const wRun = (counts.running / total) * 100;
  const wWait = (counts.waiting / total) * 100;
  const wPark = (counts.parked / total) * 100;
  const wIdle = Math.max(0, 100 - wRun - wWait - wPark);

  return (
    <div className={s.meterWrap}>
      <svg className={s.meterSvg} viewBox="0 0 100 6" preserveAspectRatio="none" aria-hidden="true">
        {wRun > 0 && <rect className={s.segRunning} x={0} y={0} width={wRun} height={6} />}
        {wWait > 0 && <rect className={s.segWaiting} x={wRun} y={0} width={wWait} height={6} />}
        {wPark > 0 && <rect className={s.segParked} x={wRun + wWait} y={0} width={wPark} height={6} />}
        {wIdle > 0 && <rect className={s.segIdle} x={wRun + wWait + wPark} y={0} width={wIdle} height={6} />}
      </svg>
      <div className={s.legendGrid}>
        <span className={s.legendItem}>
          <span className={s.dotRunning} />
          <Text size="2xs" tone="secondary" tnum>{counts.running} run</Text>
        </span>
        <span className={s.legendItem}>
          <span className={s.dotWaiting} />
          <Text size="2xs" tone="secondary" tnum>{counts.waiting} wait</Text>
        </span>
        <span className={s.legendItem}>
          <span className={s.dotParked} />
          <Text size="2xs" tone="secondary" tnum>{counts.parked} park</Text>
        </span>
        <span className={s.legendItem}>
          <span className={s.dotIdle} />
          <Text size="2xs" tone="tertiary" tnum>{counts.idle} idle</Text>
        </span>
      </div>
    </div>
  );
}

function ReliabilityMeter({ turns, failed }: { turns: number; failed: number }) {
  const total = Math.max(1, turns);
  const wBad = Math.min(100, (failed / total) * 100);
  const wOk = Math.max(0, 100 - wBad);

  return (
    <div className={s.meterWrap}>
      <svg className={s.meterSvg} viewBox="0 0 100 6" preserveAspectRatio="none" aria-hidden="true">
        {wOk > 0 && <rect className={s.segOk} x={0} y={0} width={wOk} height={6} />}
        {wBad > 0 && <rect className={s.segBad} x={wOk} y={0} width={wBad} height={6} />}
      </svg>
      <div className={s.subRow}>
        <Text size="2xs" tone="tertiary" tnum>{failed} failed of {formatNum(turns)} turns today</Text>
      </div>
    </div>
  );
}

/* ============================================================================
 * "NEEDS ME" SINGLE-LINE TRIAGE LEDGER (`T1 · Ledger + Drawer`)
 * ============================================================================ */
function itemKey(n: AppNeedsMeItem): string {
  return n.kind === 'held'
    ? `held:${n.callId}`
    : `${n.kind}:${n.session.id}:${n.actor}:${n.kind === 'failed' ? n.step : n.since}`;
}

function typeDescriptor(item: AppNeedsMeItem): { icon: IconGlyph; label: string; toneClass: string } {
  if (item.kind === 'held') {
    if (item.interrupted) return { icon: Held, label: INTERRUPTED_WORD, toneClass: s.toneWarn! };
    if (item.reason === 'client') return { icon: Held, label: 'Input', toneClass: s.toneAccent! };
    return { icon: Held, label: 'Approval', toneClass: s.toneWarn! };
  }
  if (item.kind === 'failed') return { icon: Alert, label: 'Failed', toneClass: s.toneBad! };
  return { icon: Pause, label: 'Parked', toneClass: s.toneMuted! };
}

function formatArgsPreview(args: Record<string, unknown>): string {
  const entries = Object.entries(args);
  if (entries.length === 0) return '';
  return entries
    .slice(0, 3)
    .map(([k, v]) => `${k}: ${typeof v === 'string' ? v : JSON.stringify(v)}`)
    .join(' · ');
}

function heldSummaryLine(item: Extract<AppNeedsMeItem, { kind: 'held' }>): string {
  if (item.prompt) return promptHead(item.prompt);
  const argsText = formatArgsPreview(item.args);
  if (argsText) return argsText;
  return item.reason === 'client' ? 'Awaiting client response' : 'Awaiting operator approval';
}

function sortByUrgency(items: readonly AppNeedsMeItem[]): AppNeedsMeItem[] {
  return [...items].sort((a, b) => {
    const rank = (x: AppNeedsMeItem): number => {
      if (x.kind === 'held' && x.state === 'answered') return 5;
      if (x.kind === 'held' && x.expiresAt && x.mayAnswer) return 0;
      if (x.kind === 'held' && x.mayAnswer) return 1;
      if (x.kind === 'failed') return 2;
      if (x.kind === 'held') return 3;
      return 4;
    };
    const ra = rank(a);
    const rb = rank(b);
    if (ra !== rb) return ra - rb;
    if (a.kind === 'held' && b.kind === 'held' && a.expiresAt && b.expiresAt) {
      return new Date(a.expiresAt).getTime() - new Date(b.expiresAt).getTime();
    }
    return new Date(sinceOf(a)).getTime() - new Date(sinceOf(b)).getTime();
  });
}

function matchesQuery(item: AppNeedsMeItem, q: string): boolean {
  const needle = q.trim().toLowerCase();
  if (!needle) return true;
  const sess = sessionName(item.session).toLowerCase();
  const actor = item.actor.toLowerCase();
  if (sess.includes(needle) || actor.includes(needle)) return true;
  if (item.kind === 'held') {
    const argsStr = formatArgsPreview(item.args).toLowerCase();
    return (
      item.call.toLowerCase().includes(needle)
      || (item.prompt?.toLowerCase().includes(needle) ?? false)
      || argsStr.includes(needle)
    );
  }
  return item.reason.toLowerCase().includes(needle);
}

interface SourceGroup {
  key: string;
  itemSample: AppNeedsMeItem;
  subject: string;
  items: AppNeedsMeItem[];
}

function groupBySource(items: readonly AppNeedsMeItem[]): SourceGroup[] {
  const map = new Map<string, SourceGroup>();
  for (const item of items) {
    const subject = item.kind === 'held' ? item.call : item.actor;
    const key = `${item.kind}:${subject}`;
    const found = map.get(key);
    if (found) found.items.push(item);
    else map.set(key, { key, itemSample: item, subject, items: [item] });
  }
  return [...map.values()];
}

function NeedsMeLedger({
  app,
  now,
  items,
  primary,
  onPeek,
}: {
  app: string;
  now: string;
  items: readonly AppNeedsMeItem[];
  primary?: string;
  onPeek: (item: AppNeedsMeItem) => void;
}) {
  const [kindFilter, setKindFilter] = useState<KindFilter>('all');
  const [groupMode, setGroupMode] = useState<GroupMode>('rows');
  const [query, setQuery] = useState('');
  const [visibleLimit, setVisibleLimit] = useState(PAGE_STEP);
  const [openGroups, setOpenGroups] = useState<Record<string, boolean>>({});

  const waitingItems = useMemo(() => waitingOn(items), [items]);
  const counts = useMemo(() => {
    const out = { all: waitingItems.length, held: 0, failed: 0, park: 0 };
    for (const i of waitingItems) out[i.kind] += 1;
    return out;
  }, [waitingItems]);

  const filtered = useMemo(
    () => items.filter((i) => (kindFilter === 'all' || i.kind === kindFilter) && matchesQuery(i, query)),
    [items, kindFilter, query],
  );

  const groups = useMemo(() => groupBySource(filtered), [filtered]);
  const shown = filtered.slice(0, visibleLimit);
  const remaining = Math.max(0, filtered.length - shown.length);

  return (
    <section
      className={s.triageCard}
      data-slot="setting-card"
      aria-labelledby="app-needs"
      {...(waitingItems.length > 0 ? { 'data-waiting': '' } : {})}
    >
      <div className={s.triageBar}>
        <div className={s.barStart}>
          <span className={s.barTitleGroup}>
            <h2 id="app-needs" className={s.triageTitle}>Needs me</h2>
            {waitingItems.length === 0 && <Status tone="ok" size="sm">Clear</Status>}
          </span>

          {items.length > 0 && (
            <Segmented
              size="sm"
              label="Filter needs me by kind"
              options={[
                { value: 'all', label: `All ${counts.all}` },
                { value: 'held', label: `Held ${counts.held}` },
                { value: 'failed', label: `Failed ${counts.failed}` },
                { value: 'park', label: `Parked ${counts.park}` },
              ]}
              value={kindFilter}
              onChange={(v) => {
                setKindFilter(v as KindFilter);
                setVisibleLimit(PAGE_STEP);
              }}
            />
          )}
        </div>

        {items.length > 0 && (
          <div className={s.barEnd}>
            {items.length > 3 && (
              <Segmented
                size="sm"
                label="Row grouping"
                options={[
                  { value: 'rows', label: 'Rows' },
                  { value: 'grouped', label: `Grouped (${groups.length})` },
                ]}
                value={groupMode}
                onChange={(v) => setGroupMode(v as GroupMode)}
              />
            )}
            <div className={s.searchBox}>
              <TextInput
                size="sm"
                icon={Search}
                aria-label="Filter triage queue"
                placeholder="Filter session, actor, tool…"
                value={query}
                onChange={(e) => {
                  setQuery(e.currentTarget.value);
                  setVisibleLimit(PAGE_STEP);
                }}
              />
            </div>
          </div>
        )}
      </div>

      {items.length === 0 ? (
        <div className={s.emptyState}>
          <Text size="sm" tone="secondary">
            No held calls, failed turns, or parked sessions are waiting on an operator right now.
          </Text>
        </div>
      ) : filtered.length === 0 ? (
        <div className={s.emptyState}>
          <Text size="sm" tone="tertiary">No waiting actions match the current filter.</Text>
          <Button size="sm" variant="tertiary" onClick={() => { setKindFilter('all'); setQuery(''); }}>
            Reset filters
          </Button>
        </div>
      ) : groupMode === 'grouped' ? (
        <div className={s.tableWrap}>
          <table className={s.table}>
            <thead>
              <tr>
                <th scope="col"><Label>Type</Label></th>
                <th scope="col"><Label>Session</Label></th>
                <th scope="col"><Label>Actor</Label></th>
                <th scope="col"><Label>Detail</Label></th>
                <th className={s.end} scope="col"><Label>Waiting</Label></th>
                <th className={s.end} scope="col"><Label>Actions</Label></th>
              </tr>
            </thead>
            <tbody>
              {groups.map((g, idx) => {
                const open = openGroups[g.key] ?? idx === 0;
                const td = typeDescriptor(g.itemSample);
                return (
                  <Fragment key={g.key}>
                    <tr className={s.groupHeadRow}>
                      <td colSpan={4}>
                        <button
                          type="button"
                          className={s.groupRowBtn}
                          aria-expanded={open}
                          onClick={() => setOpenGroups((prev) => ({ ...prev, [g.key]: !open }))}
                        >
                          <Icon icon={open ? ChevronDown : ChevronRight} size="sm" />
                          <span className={cn(s.typeBadge, td.toneClass)}>
                            <Icon icon={td.icon} size="sm" />
                            <span>{td.label}</span>
                          </span>
                          <Text size="sm" mono weight="medium">{g.subject}</Text>
                        </button>
                      </td>
                      <td className={s.end} colSpan={2}>
                        <Tag tone={g.itemSample.kind === 'failed' ? 'bad' : 'warn'}>
                          {g.items.length} {g.items.length === 1 ? 'session' : 'sessions'}
                        </Tag>
                      </td>
                    </tr>
                    {open && g.items.map((item) => (
                      <SingleLineTriageRow
                        key={itemKey(item)}
                        app={app}
                        now={now}
                        item={item}
                        primary={item.kind === 'held' && item.callId === primary}
                        onActivate={() => onPeek(item)}
                      />
                    ))}
                  </Fragment>
                );
              })}
            </tbody>
          </table>
        </div>
      ) : (
        <>
          <div className={s.tableWrap}>
            <table className={s.table}>
              <thead>
                <tr>
                  <th scope="col"><Label>Type</Label></th>
                  <th scope="col"><Label>Session</Label></th>
                  <th scope="col"><Label>Actor</Label></th>
                  <th scope="col"><Label>Detail</Label></th>
                  <th className={s.end} scope="col"><Label>Waiting</Label></th>
                  <th className={s.end} scope="col"><Label>Actions</Label></th>
                </tr>
              </thead>
              <tbody>
                {shown.map((item) => (
                  <SingleLineTriageRow
                    key={itemKey(item)}
                    app={app}
                    now={now}
                    item={item}
                    primary={item.kind === 'held' && item.callId === primary}
                    onActivate={() => onPeek(item)}
                  />
                ))}
              </tbody>
            </table>
          </div>

          {(remaining > 0 || filtered.length > PAGE_STEP) && (
            <div className={s.triageFoot}>
              <Text size="xs" tone="tertiary" tnum>
                Showing {shown.length} of {filtered.length} actions (ordered by urgency)
              </Text>
              {remaining > 0 && (
                <Button size="sm" variant="tertiary" onClick={() => setVisibleLimit((n) => n + PAGE_STEP)}>
                  Show {Math.min(PAGE_STEP, remaining)} more
                </Button>
              )}
            </div>
          )}
        </>
      )}
    </section>
  );
}

function stopLinkClick(e: MouseEvent) {
  e.stopPropagation();
}

function SingleLineTriageRow({
  app,
  now,
  item,
  primary,
  onActivate,
}: {
  app: string;
  now: string;
  item: AppNeedsMeItem;
  primary: boolean;
  onActivate: () => void;
}) {
  const td = typeDescriptor(item);
  const sessHref = href(routes.session(app, item.session.id));
  const actorHref = href(routes.actor(app, item.session.id, item.agent ?? item.actor));

  return (
    <tr className={s.clickRow} onClick={onActivate}>
      <td>
        <span className={cn(s.typeBadge, td.toneClass)}>
          <Icon icon={td.icon} size="sm" />
          <span>{td.label}</span>
        </span>
      </td>

      <td>
        <a className={s.sessionLink} href={sessHref} onClick={stopLinkClick}>
          {sessionName(item.session)}
        </a>
      </td>

      <td>
        <a className={s.actorLink} href={actorHref} onClick={stopLinkClick}>
          {item.actor}
        </a>
      </td>

      <td className={s.cDetail}>
        <span className={s.detailLine}>
          {item.kind === 'held' ? (
            <>
              <Text size="xs" mono weight="medium">{item.call}</Text>
              <span className={s.detailSep}>—</span>
              <Text size="sm" tone="secondary">{heldSummaryLine(item)}</Text>
            </>
          ) : item.kind === 'failed' ? (
            <>
              <Text size="sm" tone="bad">{item.reason}</Text>
              <span className={s.detailSep}>·</span>
              <Text size="xs" tone="tertiary" tnum>step {item.step}</Text>
            </>
          ) : (
            <Text size="sm" tone="secondary">{item.reason}</Text>
          )}
        </span>
      </td>

      <td className={s.end}>
        {item.kind === 'held' && item.expiresAt ? (
          <Deadline at={item.expiresAt} now={now} size="xs" />
        ) : (
          <Time form="relative" at={sinceOf(item)} now={now} size="xs" />
        )}
      </td>

      <td className={s.end} onClick={stopLinkClick}>
        <CompactRowActions app={app} item={item} primary={primary} />
      </td>
    </tr>
  );
}

function CompactRowActions({
  app,
  item,
  primary,
}: {
  app: string;
  item: AppNeedsMeItem;
  primary: boolean;
}) {
  const { navigate } = useQueryState();
  const session = item.session.id;

  if (item.kind === 'held') {
    if (item.state === 'answered') return <AnsweredNote />;
    if (!item.mayAnswer) return <Tag>awaiting role</Tag>;
    return <CompactHeldButtons app={app} session={session} item={item} primary={primary} />;
  }

  if (item.kind === 'failed') {
    return (
      <span className={s.actionsGroup}>
        <Button size="sm" icon={ArrowRight} onClick={() => navigate(routes.step(app, session, item.step))}>
          Step {item.step}
        </Button>
      </span>
    );
  }

  return (
    <span className={s.actionsGroup}>
      <Button size="sm" onClick={() => would(item.routes.unpark, 'unpark', { session, actor: item.actor })}>
        Unpark
      </Button>
      <Button size="sm" icon={Coin} onClick={() => would(item.routes.caps, 'raise cap', { session })}>
        Raise cap
      </Button>
    </span>
  );
}

function CompactHeldButtons({
  app,
  session,
  item,
  primary,
}: {
  app: string;
  session: string;
  item: Extract<AppNeedsMeItem, { kind: 'held' }>;
  primary: boolean;
}) {
  const { navigate } = useQueryState();
  const writes = useSessionWrites();
  const w = useWrite();
  const answered = useAnsweredCall(app, session, item);
  const send = (a: Parameters<typeof writes.answer>[3]) =>
    void w.run(() => writes.answer(app, session, item.callId, a, item.agent));

  if (answered) return <AnsweredNote />;
  if (w.already) return <Text size="xs" tone="tertiary">{alreadyWords(w.said, item.call)}</Text>;
  if (w.error) return <Text size="xs" tone="bad">failed</Text>;

  const openSessionAnswer = (mode?: 'result') =>
    navigate(`${routes.session(app, session)}?peek=${encodeURIComponent(answerPeek(item.callId, mode))}`);

  if (item.interrupted) {
    return (
      <span className={s.actionsGroup}>
        <Button size="sm" icon={Check} disabled={w.busy} onClick={() => send(approval(true))}>Run again</Button>
        <Button size="sm" icon={X} disabled={w.busy} onClick={() => send(approval(false))}>Don&apos;t run</Button>
        <Button size="sm" disabled={w.busy} onClick={() => openSessionAnswer('result')}>It already ran…</Button>
      </span>
    );
  }

  if (item.reason === 'approval') {
    return (
      <span className={s.actionsGroup}>
        <Button
          size="sm"
          variant={primary ? 'primary' : 'secondary'}
          icon={Check}
          disabled={w.busy}
          onClick={() => send(approval(true))}
        >
          Approve
        </Button>
        <Button size="sm" icon={X} disabled={w.busy} onClick={() => send(approval(false))}>
          Deny
        </Button>
      </span>
    );
  }

  return (
    <span className={s.actionsGroup}>
      <Button
        size="sm"
        variant={primary ? 'primary' : 'secondary'}
        disabled={w.busy}
        onClick={() => openSessionAnswer()}
      >
        Answer…
      </Button>
      <Button size="sm" icon={X} disabled={w.busy} onClick={() => send({ error: DECLINED })}>
        Decline
      </Button>
    </span>
  );
}

/* ============================================================================
 * TRIAGE INSPECTOR DRAWER (`?peek=need:<key>`)
 * ============================================================================ */
function NeedInspectorDrawer({
  app,
  now,
  item,
  primary,
  onClose,
}: {
  app: string;
  now: string;
  item: AppNeedsMeItem | undefined;
  primary: boolean;
  onClose: () => void;
}) {
  const { navigate } = useQueryState();

  return (
    <Drawer open={item !== undefined} onClose={onClose}>
      {item && (
        <>
          <DrawerHead
            kind={typeDescriptor(item).label}
            title={item.kind === 'held' ? item.call : item.actor}
            state={<Tag tone={item.kind === 'failed' ? 'bad' : 'warn'}>{sessionName(item.session)}</Tag>}
          />
          <DrawerBody>
            {item.kind === 'held' && item.prompt && (
              <DrawerSection title="Prompt">
                <div className={s.drawerPrompt}>
                  <Text size="sm">{item.prompt}</Text>
                </div>
              </DrawerSection>
            )}

            {item.kind !== 'held' && (
              <DrawerSection title={item.kind === 'failed' ? 'Failure reason' : 'Park reason'}>
                <Text as="p" size="sm" tone={item.kind === 'failed' ? 'bad' : 'secondary'}>
                  {item.reason}
                </Text>
              </DrawerSection>
            )}

            {item.kind === 'held' && Object.keys(item.args).length > 0 && (
              <DrawerSection title="Tool arguments">
                <ul className={s.kvList}>
                  {Object.entries(item.args).map(([k, v]) => (
                    <li key={k} className={s.kvItem}>
                      <Text size="xs" mono tone="secondary">{k}</Text>
                      <Text size="xs" mono weight="medium">{typeof v === 'string' ? v : JSON.stringify(v)}</Text>
                    </li>
                  ))}
                </ul>
              </DrawerSection>
            )}

            <DrawerSection title="Context">
              <DrawerFacts>
                <DrawerFact name="Session">
                  <a className={s.inlineLink} href={href(routes.session(app, item.session.id))}>
                    {sessionName(item.session)} →
                  </a>
                </DrawerFact>
                <DrawerFact name="Actor">
                  <a className={s.inlineLink} href={href(routes.actor(app, item.session.id, item.agent ?? item.actor))}>
                    {item.actor} →
                  </a>
                </DrawerFact>
                {'step' in item && item.step !== undefined && (
                  <DrawerFact name="Step">
                    <a className={s.inlineLink} href={href(routes.step(app, item.session.id, item.step))}>
                      Step {item.step} →
                    </a>
                  </DrawerFact>
                )}
                <DrawerFact name="Waiting">
                  <Time form="relative" at={sinceOf(item)} now={now} size="sm" />
                </DrawerFact>
                {item.kind === 'held' && item.expiresAt && (
                  <DrawerFact name="Deadline">
                    <Deadline at={item.expiresAt} now={now} size="sm" />
                  </DrawerFact>
                )}
                {item.kind === 'held' && item.to && (
                  <DrawerFact name="Asked of">
                    <Text size="sm" tone="secondary">{item.to}</Text>
                  </DrawerFact>
                )}
              </DrawerFacts>
            </DrawerSection>
          </DrawerBody>

          <DrawerFoot label="Triage actions">
            <div className={s.drawerFootRow}>
              <CompactRowActions app={app} item={item} primary={primary} />
              {item.kind === 'held' && item.mayAnswer && item.state !== 'answered' && (
                <Button
                  size="sm"
                  variant="tertiary"
                  onClick={() => navigate(`${routes.session(app, item.session.id)}?peek=${encodeURIComponent(answerPeek(item.callId, item.interrupted ? 'result' : undefined))}`)}
                >
                  {item.interrupted ? 'It already ran…' : 'Answer with note…'}
                </Button>
              )}
            </div>
          </DrawerFoot>
        </>
      )}
    </Drawer>
  );
}

/* ============================================================================
 * EXPORTED `NeedsList` ATOM (Used inside Apps.tsx & Sessions.tsx peek drawers)
 * ============================================================================ */
const legacyNeedKey = (n: AppNeedsMeItem) =>
  n.kind === 'held' ? `held:${n.callId}` : `${n.kind}:${n.session.id}:${n.actor}`;

export function NeedsList({
  app,
  items,
  now,
  primary,
}: {
  app: string;
  items: readonly AppNeedsMeItem[];
  now: string;
  primary?: string;
}) {
  return (
    <div className={s.needsHost}>
      <ul className={s.needsList}>
        {items.map((item) => (
          <li key={legacyNeedKey(item)} className={cn(s.need, s[item.kind])}>
            <DrawerNeedItem
              app={app}
              item={item}
              now={now}
              primary={item.kind === 'held' && item.callId === primary}
            />
          </li>
        ))}
      </ul>
    </div>
  );
}

function SessionLink({ app, session }: { app: string; session: AppNeedsMeItem['session'] }) {
  return <a className={s.inlineLink} href={href(routes.session(app, session.id))}>{sessionName(session)}</a>;
}

function DrawerNeedItem({
  app,
  item,
  now,
  primary,
}: {
  app: string;
  item: AppNeedsMeItem;
  now: string;
  primary: boolean;
}) {
  const { navigate } = useQueryState();
  const kind = KIND[item.kind];
  const session = item.session.id;
  const lead = (
    <>
      <span className={s.needIcon}><Icon icon={kind.icon} size="md" /></span>
      <Text weight="medium">{item.kind === 'held' ? heldWord(item, kind.word) : kind.word}</Text>
    </>
  );
  const where = (
    <>
      <SessionLink app={app} session={item.session} />
      <Text size="xs" tone="tertiary">·</Text>
      <EntityRef kind="actor" app={app} session={session} id={item.agent ?? item.actor}>
        <ActorName name={item.actor} lane={item.lane} size="xs" />
      </EntityRef>
    </>
  );
  if (item.kind === 'held') {
    return (
      <>
        {lead}
        <span className={s.needText}>
          <span className={s.needLine}>
            <Text mono weight="medium">{item.call}</Text>
            <Text tone="secondary">{heldWaits(item)}</Text>
          </span>
          {item.prompt && (
            <span className={cn(s.needLine, s.prompt)}>
              <Text tone="secondary">{item.mayAnswer ? promptHead(item.prompt) : item.prompt}</Text>
            </span>
          )}
          <span className={s.needLine}>
            {where}
            <Text size="xs" tone="tertiary">
              step {item.step} · <Time form="relative" at={item.since} now={now} size="xs" />
              {item.to && ` · asked of ${item.to}`}
            </Text>
            {item.expiresAt && <span className={s.deadline}><Deadline at={item.expiresAt} now={now} /></span>}
          </span>
        </span>
        {item.mayAnswer ? (
          <span className={s.verbs}>
            <HeldVerbs
              app={app}
              session={session}
              item={item}
              primary={primary}
              onAnswer={(mode) => navigate(`${routes.session(app, session)}?peek=${encodeURIComponent(answerPeek(item.callId, mode))}`)}
            />
          </span>
        ) : (
          <span className={s.verbs}><Text size="xs" tone="tertiary">you may not answer it</Text></span>
        )}
      </>
    );
  }
  if (item.kind === 'failed') {
    return (
      <>
        {lead}
        <span className={s.needText}>
          <span className={s.needLine}>
            <ActorName name={item.actor} lane={item.lane} emphasis />
            <Text tone="bad">{item.reason}</Text>
          </span>
          <span className={s.needLine}>
            <SessionLink app={app} session={item.session} />
            <Text size="xs" tone="tertiary">
              · at step {item.step} · <Time form="relative" at={item.at} now={now} size="xs" />
            </Text>
          </span>
        </span>
        <span className={s.verbs}>
          <Button size="sm" icon={ArrowRight} onClick={() => navigate(routes.step(app, session, item.step))}>
            Open step {item.step}
          </Button>
        </span>
      </>
    );
  }
  return (
    <>
      {lead}
      <span className={s.needText}>
        <span className={s.needLine}>
          <ActorName name={item.actor} lane={item.lane} emphasis />
          <Text tone="secondary">{item.reason}</Text>
        </span>
        <span className={s.needLine}>
          <SessionLink app={app} session={item.session} />
          <Text size="xs" tone="tertiary">· <Time form="relative" at={item.since} now={now} size="xs" /></Text>
        </span>
      </span>
      <span className={s.verbs}>
        <Button size="sm" onClick={() => would(item.routes.unpark, 'unpark', { session, actor: item.actor })}>
          Unpark
        </Button>
        <Button size="sm" icon={Coin} onClick={() => would(item.routes.caps, 'raise cap', { session })}>
          Raise cap
        </Button>
      </span>
    </>
  );
}
