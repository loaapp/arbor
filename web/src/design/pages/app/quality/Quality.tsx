/*
 * The app's Quality hub (docs/2026-11-07-design-console-pages.md §3.7.5 "Quality"): Watch,
 * Account, Evaluate. Question: is the app's quality healthy right now, what in
 * any quality component needs me, and what is quality costing? It reads one
 * view, the app's view/quality (docs/2026-11-08-design-console-views.md §4.1; data/
 * qualityViews.ts), from the current source.
 *
 * Layout (stamped Q1 · Deck + Equal-Width 5-Column Tiles + Filterable Inbox):
 *   head        PageHead (`App · Quality`), app name + steady state, fact chips
 *               (`environment · live ingress → revision · N evals · M monitors
 *               on`), `CLI recipes…` drawer button (`?peek=cli`), and intro.
 *   figures     Auto-height 4-column telemetry deck (`Mean grade (7 days)` with
 *               0..1 SVG meter, `Moments graded (7 days)`, and 2-wide `Quality
 *               spend (7 days)` with unclipped 5-component proportional bars).
 *   modules     Unified 5-column equal-width grid (`repeat(5, minmax(0, 1fr))`),
 *               with `Live traffic · real conversations` spanning columns 1–2
 *               (`Evals`, `Monitors`) and `Saved replay · pre-deploy testing`
 *               spanning columns 3–5 (`Benchmarks`, `Experiments`, `Probes`).
 *   inbox       Framed single-line `Needs attention` ledger (`Signal · Module ·
 *               What happened · Age · Open`) with `All | Problems | Ready`
 *               segmented filtering.
 */
import { useMemo, useState, type ReactNode } from 'react';
import {
  Button, Command, Cyanotype, Drawer, DrawerBody, DrawerHead, DrawerSection,
  DrawerTabs, Icon, Label, PageHead, PageIntro, Segmented, Status, Tag, Text,
  Time, type IconGlyph,
} from '../../..';
import { Benchmark, Eval, Experiment, Monitor as MonitorIcon, Probe } from '../../../icons';
import { cn } from '../../../cn';
import { formatMoney, formatNum } from '../../../values/format';
import { useQueryState } from '../../../console/query';
import { href, routes } from '../../../console/paths';
import { ViewFailed, ViewLoading } from '../../../console/ViewState';
import { qualityHubLoaders } from '../../../data/quality';
import { useView } from '../../../data/useView';
import {
  type QualityComponent, type QualityEvent, type QualityHubView,
} from '../../../data/qualityViews';
import { AppFacts, AppState, Fact, PEEK, Parts } from './QualityCommon';
import { COMPONENT, EXPLAIN, deltaWords, gradeText, recipes } from './words';
import s from './Quality.module.css';

type InboxFilter = 'all' | 'problems' | 'notes';

/** Each component's symbol (icons.ts). */
export const COMPONENT_ICON: Record<QualityComponent, IconGlyph> = {
  eval: Eval,
  monitor: MonitorIcon,
  experiment: Experiment,
  benchmark: Benchmark,
  probe: Probe,
};

const SPEND_WORD: Record<QualityHubView['spend']['byComponent'][number]['component'], string> = {
  monitors: 'Monitors',
  experiment_runs: 'Experiment runs',
  confirmations: 'Confirmations',
  benchmark_runs: 'Benchmark runs',
  probes: 'Probes',
  on_demand: 'On demand',
};

interface ModuleSummary {
  key: QualityComponent;
  title: string;
  role: string;
  href: string;
  lane: 'live' | 'replay';
  metric: string;
  detail: string;
  badge?: { label: string; tone: 'bad' | 'warn' | 'accent' | 'neutral' };
  explain: string;
}

function buildModuleSummaries(view: QualityHubView): ModuleSummary[] {
  const app = view.head.name;
  const c = view.components;
  const b = c.benchmarks;

  return [
    {
      key: 'eval',
      title: COMPONENT.eval.plural,
      role: 'Scoring rules (0–1)',
      href: href(routes.quality(app, COMPONENT.eval.path)),
      lane: 'live',
      metric: `${c.evals.count} ${c.evals.count === 1 ? 'eval' : 'evals'}`,
      detail: c.evals.notRun ? `${c.evals.notRun} unmonitored` : 'scoring live & replay slices',
      ...(c.evals.failing > 0
        ? { badge: { label: `${c.evals.failing} failing`, tone: 'bad' as const } }
        : { badge: { label: 'passing', tone: 'neutral' as const } }),
      explain: COMPONENT.eval.explain,
    },
    {
      key: 'monitor',
      title: COMPONENT.monitor.plural,
      role: 'Live traffic samplers',
      href: href(routes.quality(app, COMPONENT.monitor.path)),
      lane: 'live',
      metric: c.monitors.off ? `${c.monitors.on}/${c.monitors.on + c.monitors.off} on` : `${c.monitors.on} on`,
      detail: `${formatNum(c.monitors.graded)} graded (7 days)`,
      ...(c.monitors.clipped > 0
        ? { badge: { label: `${c.monitors.clipped} clipped`, tone: 'warn' as const } }
        : c.monitors.off
          ? { badge: { label: `${c.monitors.off} off`, tone: 'warn' as const } }
          : undefined),
      explain: COMPONENT.monitor.explain,
    },
    {
      key: 'benchmark',
      title: COMPONENT.benchmark.plural,
      role: 'Revision regression suites',
      href: href(routes.quality(app, COMPONENT.benchmark.path)),
      lane: 'replay',
      metric: `${b.revision}: ${b.green}✓ ${b.yellow}⚠ ${b.red}✕`,
      detail: b.notRun > 0 ? `${b.notRun} not run on ${b.revision}` : `all run on ${b.revision}`,
      ...(b.red > 0
        ? { badge: { label: `${b.red} red`, tone: 'bad' as const } }
        : b.yellow > 0
          ? { badge: { label: `${b.yellow} warn`, tone: 'warn' as const } }
          : undefined),
      explain: COMPONENT.benchmark.explain,
    },
    {
      key: 'experiment',
      title: COMPONENT.experiment.plural,
      role: 'Candidate A/B tests',
      href: href(routes.quality(app, COMPONENT.experiment.path)),
      lane: 'replay',
      metric: `${c.experiments.open} open`,
      detail: `${c.experiments.awaitingRun} awaiting run`,
      ...(c.experiments.ready > 0
        ? { badge: { label: `${c.experiments.ready} ready`, tone: 'accent' as const } }
        : undefined),
      explain: COMPONENT.experiment.explain,
    },
    {
      key: 'probe',
      title: COMPONENT.probe.plural,
      role: 'Single-step what-ifs',
      href: href(routes.quality(app, COMPONENT.probe.path)),
      lane: 'replay',
      metric: `${c.probes.recent} recent`,
      detail: c.probes.running ? `${c.probes.running} running now` : 'keep as case or formalize',
      explain: COMPONENT.probe.explain,
    },
  ];
}

export function AppQuality({ name }: { name: string }) {
  const q = useView(['app.quality', name], qualityHubLoaders(name));
  if (q.isPending) return <ViewLoading what="the app's quality" />;
  if (q.isError) return <ViewFailed what="The app's quality" error={q.error} source={q.source} />;
  return <AppQualityBody view={q.data} />;
}

export function AppQualityBody({ view }: { view: QualityHubView }) {
  const q = useQueryState();
  const c = view.components;
  const app = view.head.name;
  const peek = q.get(PEEK) ?? '';
  const refMode = peek === 'cli' || peek === 'guide' ? peek : undefined;
  const modules = useMemo(() => buildModuleSummaries(view), [view]);

  return (
    <div className={s.hubPage}>
      <PageHead
        banner={<Cyanotype page="app.quality" />}
        eyebrow="App · Quality"
        title={app}
        state={<AppState head={view.head} />}
        actions={(
          <span className={s.hubHeadActions}>
            <Button size="sm" variant="tertiary" onClick={() => q.set({ [PEEK]: 'guide' })}>
              Terminology…
            </Button>
            <Button size="sm" onClick={() => q.set({ [PEEK]: 'cli' })}>
              CLI recipes…
            </Button>
          </span>
        )}
        facts={(
          <Text as="p" tone="secondary">
            <Parts>
              <AppFacts head={view.head} />
              <span><Fact>{c.evals.count}</Fact> {c.evals.count === 1 ? 'eval' : 'evals'}</span>
              <span><Fact>{c.monitors.on}</Fact> {c.monitors.on === 1 ? 'monitor' : 'monitors'} on</span>
            </Parts>
          </Text>
        )}
        intro={(
          <PageIntro>
            <>
              <Text size="sm" weight="medium">Evals</Text> define 0–1 scoring rules (checks or an LLM judge) for a conversation moment;{' '}
              <Text size="sm" weight="medium">Monitors</Text> sample live traffic to run evals within an hourly spend cap;{' '}
              <Text size="sm" weight="medium">Probes</Text> replay one step with a quick what-if tweak;{' '}
              <Text size="sm" weight="medium">Experiments</Text> compare candidate changes across saved cases before promoting to the draft; and{' '}
              <Text size="sm" weight="medium">Benchmarks</Text> score each revision on a regression suite before rollout.
            </>
          </PageIntro>
        )}
      />

      {view.new ? (
        <NewOnboardingCard app={app} />
      ) : (
        <>
          <TelemetryCommandDeck view={view} />
          <EqualFiveModulesStrip modules={modules} />
          <QualityInboxLedger view={view} />
        </>
      )}

      <QualityCliDrawer
        mode={refMode}
        app={app}
        onTab={(tab) => q.set({ [PEEK]: tab }, { replace: true })}
        onClose={() => q.close(PEEK)}
      />
    </div>
  );
}

/* ============================================================================
 * 4-COL TELEMETRY COMMAND DECK (Auto-height, zero clipping)
 * ============================================================================ */
function TelemetryCommandDeck({ view }: { view: QualityHubView }) {
  const g = view.grades;
  const total = view.spend.byComponent.reduce((a, x) => a + x.spent, 0);
  const prior = view.spend.byComponent.reduce((a, x) => a + x.prior, 0);
  const peak = Math.max(1, ...view.spend.byComponent.map((x) => x.spent));
  const meanPct = g && g.week.n > 0 ? Math.round(g.week.mean * 100) : 0;

  return (
    <section className={s.hubDeck} aria-label="Figures">
      {g ? (
        <>
          <div className={s.hubKpi} data-slot="setting-card">
            <Label>Mean grade (7 days)</Label>
            <div className={s.hubKpiRow}>
              <span className={s.hubKpiNum}>{g.week.n > 0 ? gradeText(g.week.mean) : '—'}</span>
              {g.prior.n > 0 && (
                <Tag tone={g.week.mean >= g.prior.mean ? 'neutral' : 'warn'}>
                  {deltaWords(g.week.mean, g.prior.mean)}
                </Tag>
              )}
            </div>
            <svg className={s.hubMeter} viewBox="0 0 100 5" aria-hidden="true">
              <rect className={s.hubMeterTrack} x={0} y={0} width={100} height={5} rx={1} />
              {meanPct > 0 && <rect className={s.hubMeterOk} x={0} y={0} width={meanPct} height={5} rx={1} />}
            </svg>
            <Text size="2xs" tone="tertiary">
              {g.prior.n > 0 ? `vs ${gradeText(g.prior.mean)} prior 7 days · 0..1 scale` : '0 is bad, 1 is good'}
            </Text>
          </div>

          <div className={s.hubKpi} data-slot="setting-card">
            <Label>Moments graded (7 days)</Label>
            <div className={s.hubKpiRow}>
              <span className={s.hubKpiNum}>{formatNum(g.week.n)}</span>
            </div>
            <Text size="xs" tone="secondary" tnum>
              {formatNum(g.prior.n)} prior 7 days
            </Text>
            <Text size="2xs" tone="tertiary">
              {view.components.monitors.clipped > 0
                ? `${view.components.monitors.clipped} clipped by hourly ceiling`
                : 'within hourly monitor ceilings'}
            </Text>
          </div>
        </>
      ) : (
        <div className={cn(s.hubKpi, s.hubKpiSpan2)} data-slot="setting-card">
          <Label>Moments graded (7 days)</Label>
          <div className={s.hubKpiRow}>
            <span className={s.hubKpiNum}>{formatNum(view.components.monitors.graded)}</span>
          </div>
          <Text size="xs" tone="tertiary">
            {formatNum(view.components.monitors.clipped)} clipped by a monitor ceiling
          </Text>
        </div>
      )}

      <div className={cn(s.hubKpi, s.hubKpiSpan2, s.hubSpendCard)} data-slot="setting-card">
        <div className={s.hubSpendCol}>
          <Label>Quality spend (7 days)</Label>
          <span className={s.hubKpiNum}>{formatMoney(total)}</span>
          <Text size="xs" tone="secondary" tnum>
            prior 7 days {formatMoney(prior)}
          </Text>
          {view.spend.today !== undefined && (
            <Text size="2xs" tone="tertiary" tnum>
              today {formatMoney(view.spend.today)} on monitors
            </Text>
          )}
        </div>

        <ul className={s.hubSpendBars} aria-label="By component">
          {view.spend.byComponent.map((x) => (
            <li key={x.component} className={s.hubSpendRow}>
              <Text size="2xs" tone="secondary">{SPEND_WORD[x.component]}</Text>
              <svg className={s.hubBarSvg} viewBox="0 0 100 5" preserveAspectRatio="none" aria-hidden="true">
                <rect className={s.hubMeterTrack} x={0} y={0} width={100} height={5} rx={1} />
                <rect className={s.hubMeterAccent} x={0} y={0} width={Math.max(1, (x.spent / peak) * 100)} height={5} rx={1} />
              </svg>
              <Text size="2xs" mono tnum>{formatMoney(x.spent)}</Text>
            </li>
          ))}
        </ul>
      </div>
    </section>
  );
}

/* ============================================================================
 * UNIFIED 5-COLUMN EQUAL-WIDTH MODULE TILES (`repeat(5, minmax(0, 1fr))`)
 * ============================================================================ */
function EqualFiveModulesStrip({ modules }: { modules: ModuleSummary[] }) {
  const live = modules.filter((m) => m.lane === 'live');
  const replay = modules.filter((m) => m.lane === 'replay');
  const renderTile = (m: ModuleSummary) => (
    <a key={m.key} className={s.hubTile} data-slot="setting-card" href={m.href} title={m.explain}>
      <span className={s.hubTileTitle}>
        <span className={s.hubTileIcon}><Icon icon={COMPONENT_ICON[m.key]} size="sm" /></span>
        <Text size="sm" weight="medium">{m.title}</Text>
      </span>
      <Text size="2xs" tone="secondary" truncate>{m.role}</Text>
      <span className={s.hubTileTop}>
        <Text size="xs" mono weight="medium" tnum>{m.metric}</Text>
        {m.badge && <Tag tone={m.badge.tone}>{m.badge.label}</Tag>}
      </span>
      <Text size="2xs" tone="tertiary" truncate>{m.detail}</Text>
    </a>
  );

  return (
    <section className={s.hubModulesGrid} aria-label="Quality modules">
      <div className={s.hubLaneLive}>
        <span className={s.hubLanePipLive} aria-hidden="true" />
        <Label>Live traffic · real conversations</Label>
      </div>
      <div className={s.hubLaneReplay}>
        <span className={s.hubLanePipReplay} aria-hidden="true" />
        <Label>Saved replay · pre-deploy testing</Label>
      </div>

      {live.map(renderTile)}
      {replay.map(renderTile)}
    </section>
  );
}

/* ============================================================================
 * FRAMED SINGLE-LINE QUALITY INBOX LEDGER
 * ============================================================================ */
function QualityInboxLedger({ view }: { view: QualityHubView }) {
  const [filter, setFilter] = useState<InboxFilter>('all');

  const problems = view.events.filter((e) => e.tone !== 'note');
  const notes = view.events.filter((e) => e.tone === 'note');
  const shown = filter === 'problems' ? problems : filter === 'notes' ? notes : view.events;

  return (
    <section className={s.hubInboxCard} data-slot="setting-card" aria-labelledby="quality-attention">
      <div className={s.hubInboxHead}>
        <span className={s.hubCluster}>
          <Label id="quality-attention">Needs attention</Label>
          {problems.length > 0 ? (
            <Status tone="warn" size="sm">
              {problems.length} {problems.length === 1 ? 'problem' : 'problems'}
            </Status>
          ) : (
            <Status tone="ok" size="sm">All clear</Status>
          )}
          {notes.length > 0 && (
            <Text size="2xs" tone="tertiary" tnum>· {notes.length} ready to read</Text>
          )}
        </span>

        {view.events.length > 0 && (
          <Segmented
            size="sm"
            label="Filter quality events"
            value={filter}
            onChange={(v) => setFilter(v as InboxFilter)}
            options={[
              { value: 'all', label: `All (${view.events.length})` },
              { value: 'problems', label: `Problems (${problems.length})` },
              { value: 'notes', label: `Ready (${notes.length})` },
            ]}
          />
        )}
      </div>

      {shown.length === 0 ? (
        <div className={s.hubInboxPad}>
          <Text size="xs" tone="tertiary">
            {view.events.length === 0
              ? 'Nothing in quality needs you: every eval on a live revision passes, the monitors grade within their ceilings, and no run waits to be read.'
              : 'No events match this filter.'}
          </Text>
        </div>
      ) : (
        <div className={s.hubTableWrap}>
          <table className={s.hubTable} aria-label="Quality events">
            <thead>
              <tr>
                <th scope="col"><Label>Signal</Label></th>
                <th scope="col"><Label>Module</Label></th>
                <th className={s.hubSummaryCol} scope="col"><Label>What happened</Label></th>
                <th className={s.hubEnd} scope="col"><Label>Age</Label></th>
                <th className={s.hubEnd} scope="col"><Label>Open</Label></th>
              </tr>
            </thead>
            <tbody>
              {shown.map((e) => (
                <InboxRow
                  key={`${e.component}:${e.kind}:${e.routes.open}`}
                  event={e}
                  asOf={view.asOf}
                />
              ))}
            </tbody>
          </table>
        </div>
      )}
    </section>
  );
}

function InboxRow({
  event: e,
  asOf,
}: {
  event: QualityEvent;
  asOf: string;
}): ReactNode {
  const dest = href(routes.page(e.routes.open));
  return (
    <tr className={s.hubInboxRow} data-tone={e.tone}>
      <td>
        {e.tone === 'bad' ? (
          <Tag tone="bad">regression</Tag>
        ) : e.tone === 'warn' ? (
          <Tag tone="warn">attention</Tag>
        ) : (
          <Tag tone="accent">ready</Tag>
        )}
      </td>
      <td>
        <span className={s.hubModuleCell}>
          <span className={cn(s.hubRowGlyph, s[`hubGlyph_${e.tone}`])}>
            <Icon icon={COMPONENT_ICON[e.component]} size="sm" />
          </span>
          <Text size="xs" weight="medium">{COMPONENT[e.component].word}</Text>
        </span>
      </td>
      <td className={s.hubSummaryCol}>
        <span className={cn(s.hubSummaryText, e.tone === 'bad' && s.hubSummaryBad)} title={e.what}>
          {e.what}
        </span>
      </td>
      <td className={s.hubEnd}>
        <Time form="relative" at={e.since} now={asOf} size="xs" />
      </td>
      <td className={s.hubEnd}>
        <a className={s.hubActionBtn} href={dest} aria-label={e.action}>
          {e.action} →
        </a>
      </td>
    </tr>
  );
}

/* ============================================================================
 * NEW STATE & CLI RECIPES DRAWER (?peek=cli)
 * ============================================================================ */
function NewOnboardingCard({ app }: { app: string }) {
  const cmd = recipes.newEval(app);
  return (
    <section className={s.hubInboxCard} data-slot="setting-card" aria-label="Start with Quality">
      <div className={s.hubInboxHead}>
        <Label>Start here · First eval &amp; monitor</Label>
      </div>
      <div className={s.hubInboxStack}>
        <Text as="p" size="sm" tone="secondary">{EXPLAIN.eval}</Text>
        <Text as="p" size="sm" tone="secondary">{EXPLAIN.monitor}</Text>
        <Command text={cmd} wrap label={`Add an eval: ${cmd}`} />
      </div>
    </section>
  );
}

function QualityCliDrawer({
  mode,
  app,
  onTab,
  onClose,
}: {
  mode: 'guide' | 'cli' | undefined;
  app: string;
  onTab: (tab: 'guide' | 'cli') => void;
  onClose: () => void;
}) {
  const items = [
    { name: 'Evals', title: 'Add or update an eval', desc: EXPLAIN.eval, cmd: recipes.newEval(app) },
    { name: 'Monitors', title: 'Arm a live traffic monitor', desc: EXPLAIN.monitor, cmd: recipes.newMonitor(app) },
    { name: 'Benchmarks', title: 'Create a revision benchmark', desc: EXPLAIN.benchmarkLong, cmd: recipes.newBenchmark(app) },
    { name: 'Experiments', title: 'Start a replay experiment', desc: EXPLAIN.experiment, cmd: recipes.newExperiment(app) },
    { name: 'Probes', title: 'Run a single-step what-if probe', desc: EXPLAIN.probe, cmd: recipes.probe(app) },
  ];

  return (
    <Drawer open={mode !== undefined} onClose={onClose}>
      <DrawerHead
        kind="Quality Reference"
        title={mode === 'guide' ? 'How the 5 quality workflows fit together' : 'Author quality checks'}
      />
      {mode && (
        <DrawerTabs
          label="Quality reference section"
          value={mode}
          onChange={(v) => onTab(v as 'guide' | 'cli')}
          options={[
            { value: 'guide', label: 'Terminology' },
            { value: 'cli', label: 'CLI recipes' },
          ]}
        />
      )}
      <DrawerBody>
        {mode === 'guide' ? (
          <>
            <DrawerSection title="The workflow loop">
              <Text as="p" size="xs" tone="secondary">
                Live traffic is watched by Evals &amp; Monitors. When an eval dips or a session misbehaves, fork a moment with a Probe, scale the test across saved cases in an Experiment, and lock the cases into a Benchmark so future revisions never regress.
              </Text>
            </DrawerSection>
            {items.map((it) => (
              <DrawerSection key={it.name} title={it.name}>
                <Text as="p" size="xs" tone="secondary">{it.desc}</Text>
              </DrawerSection>
            ))}
          </>
        ) : (
          <>
            <DrawerSection>
              <Text as="p" size="xs" tone="secondary">
                Quality definitions (evals, monitors, benchmarks, experiments, and probes) are authored with the Arbor CLI; this hub tracks their live grades, regressions, runs, and spend.
              </Text>
            </DrawerSection>
            {items.map((it) => (
              <DrawerSection key={it.title} title={it.title}>
                <Text as="p" size="xs" tone="secondary">{it.desc}</Text>
                <Command text={it.cmd} wrap label={`${it.title}: ${it.cmd}`} />
              </DrawerSection>
            ))}
          </>
        )}
      </DrawerBody>
    </Drawer>
  );
}
