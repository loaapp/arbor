/*
 * An app's Spend (docs/2026-11-07-design-console-pages.md §3.7.6): Account the app, aligned
 * with `Environment › Spend`. Question: where does this app's money go, which
 * actor, which model, which revision, and what does a session cost us? It reads
 * one view, the app's view/spend (docs/2026-11-08-design-console-views.md §4;
 * data/spendViews.ts), over the chosen window and cut.
 *
 *   head        PageHead (`App · Spend`), app name, fact chips (`environment ·
 *               limits from rN · this month so far`), and intro.
 *   summary     4 equal-width cards across the full container width (no
 *               redundant 5-window card grid): Burn rate & month projection,
 *               Selected window total, Per-session unit economics (median, p95,
 *               per turn), and Quality & cap tally.
 *   the chart   Framed in a surface Panel right above the fold: Spend over time
 *               by the cut (`actor · model · revision · ingress · partition ·
 *               quality`) and window (`1 day · 72 hours · 7 days · 14 days ·
 *               1 month`), model vs tool split, and structured callouts for
 *               unpriced calls or truncated reads.
 *   the tables  Framed surface Panels below the chart: full-width attribution
 *               table (`By actor` / chosen cut with causes), 2-column row
 *               pairing `Tools` and `Limits` (when tools exist), and full-width
 *               `Costly sessions`.
 */
import {
  ActorName, Cyanotype, EntityRef, Figure, Label, PageHead, PageIntro, Panel,
  Segmented, Tag, Text, Title, type Lane,
} from '../..';
import { cn } from '../../cn';
import { formatMoney, formatNum, formatPercent, formatTokens } from '../../values/format';
import { useQueryState } from '../../console/query';
import { appSpendLoaders } from '../../data/spend';
import { useView } from '../../data/useView';
import {
  SPEND_CUTS, SPEND_WINDOWS,
  type AppSpendRead, type CapLine, type PinnedLimits, type SpendCut, type SpendWindow,
} from '../../data/spendViews';
import { href, routes } from '../../console/paths';
import { ViewFailed, ViewLoading } from '../../console/ViewState';
import { windowOf } from '../environment/Spend';
import {
  Change, ShareBar, Sparkline, SpendChart, WINDOW_WORD, alarming, changeWords, priorWords,
} from '../spend/SpendParts';
import s from '../spend/Spend.module.css';

/** The cut by the query (`?cut=model`), actor when none or not one of the six. */
export function cutOf(v: string | null): SpendCut {
  return SPEND_CUTS.includes(v as SpendCut) ? (v as SpendCut) : 'actor';
}

const CUT_WORD: Record<SpendCut, string> = {
  actor: 'actor',
  model: 'model',
  revision: 'revision',
  ingress: 'ingress',
  partition: 'partition',
  quality: 'quality',
};
const CUT_HEAD: Record<SpendCut, string> = {
  actor: 'By actor',
  model: 'By model',
  revision: 'By revision',
  ingress: 'By ingress',
  partition: 'By partition',
  quality: 'By quality component',
};

export function AppSpend({ name }: { name: string }) {
  const q = useQueryState();
  const window = windowOf(q.get('window'));
  const cut = cutOf(q.get('cut'));
  const v = useView(['app.spend', name, window, cut], appSpendLoaders(name, window, cut));
  if (v.isPending) return <ViewLoading what="the app's spend" />;
  if (v.isError) return <ViewFailed what="The app's spend" error={v.error} source={v.source} />;
  return (
    <AppSpendBody
      view={v.data}
      onWindow={(w) => q.set({ window: w }, { replace: true })}
      onCut={(c) => q.set({ cut: c }, { replace: true })}
    />
  );
}

export function AppSpendBody({
  view,
  onWindow,
  onCut,
}: {
  view: AppSpendRead;
  onWindow: (w: SpendWindow) => void;
  onCut: (c: SpendCut) => void;
}) {
  const chosen = view.strip.find((t) => t.window === view.window)!;
  const windows = (
    <Segmented
      label="Window"
      size="sm"
      value={view.window}
      onChange={(w) => onWindow(w as SpendWindow)}
      options={SPEND_WINDOWS.map((w) => ({ value: w, label: WINDOW_WORD[w] }))}
    />
  );
  const cuts = (
    <Segmented
      label="Cut"
      size="sm"
      value={view.cut}
      onChange={(c) => onCut(c as SpendCut)}
      options={SPEND_CUTS.map((c) => ({ value: c, label: CUT_WORD[c] }))}
    />
  );
  const hasTools = view.tools.length > 0;

  return (
    <div className={s.page}>
      <Head view={view} />
      <Summary view={view} chosen={chosen} />

      <section className={cn(s.block, s.wideOnly)} aria-labelledby="spend-chart">
        <Panel surface="panel" padding="md">
          <div className={s.chartStack}>
            <div className={s.blockHead}>
              <div className={s.blockHeadStart}>
                <Title level="section" id="spend-chart">Spend over time</Title>
                <Text size="sm" tone="tertiary">by {CUT_WORD[view.cut]}, the last {WINDOW_WORD[view.window]}</Text>
              </div>
              <span className={s.controls}>{cuts}{windows}</span>
            </div>
            <SpendChart chart={view.chart} window={view.window} label={`spend by ${CUT_WORD[view.cut]}`} />
            <span className={s.note}>
              <Text size="xs" tone="tertiary">of {formatMoney(chosen.spent)}:</Text>
              <Text size="xs" tone="secondary" tnum>{formatMoney(view.split.model)} to models</Text>
              <Text size="xs" tone="tertiary">·</Text>
              <Text size="xs" tone="secondary" tnum>{formatMoney(view.split.tool)} to tools</Text>
            </span>
            {view.unpriced > 0 && (
              <div className={s.callout}>
                <Text size="xs" tone="warn" weight="medium">{view.unpriced} {view.unpriced === 1 ? 'call' : 'calls'} unpriced</Text>
                <Text size="xs" tone="secondary">in the window: no price sheet priced them, so these figures are low.</Text>
                <a className={s.inlineLink} href={href(`${routes.envPage('settings')}?tab=prices`)}>
                  <Text size="xs" tone="accent" weight="medium">Price them in Settings →</Text>
                </a>
              </div>
            )}
            {view.truncated && (
              <div className={s.callout}>
                <Text size="xs" tone="warn" weight="medium">the read stopped short of every session, so these figures are partial</Text>
              </div>
            )}
          </div>
        </Panel>
      </section>

      <div className={s.narrowOnly}><span className={s.controls}>{cuts}{windows}</span></div>

      <CutTable view={view} spent={chosen.spent} />

      {hasTools ? (
        <div className={s.splitTables}>
          <Tools view={view} />
          <Limits view={view} compact />
        </div>
      ) : (
        <Limits view={view} />
      )}

      <Costly view={view} />
    </div>
  );
}

/** The page's intro (docs/2026-11-07-design-console-pages.md §2, owner review 2026-11-10). */
export const INTRO = 'Where this app\'s money goes, by actor, model, revision or ingress, over the window you choose. Its limits come from the latest revision, so a change to one is a change to the app\'s draft.';

function Head({ view }: { view: AppSpendRead }) {
  return (
    <PageHead
      banner={<Cyanotype page="app.spend" />}
      eyebrow="App · Spend"
      title={view.head.name}
      facts={(
        <Text as="p" tone="secondary">
          <span className={s.parts}>
            <span className={s.partsIn} data-slot="parts">
              <span>environment <Text tone="secondary" weight="medium">{view.head.environment}</Text></span>
              {view.limits.revision && (
                <span>
                  limits from <Text tone="secondary" weight="medium"><EntityRef kind="revision" app={view.head.name} id={view.limits.revision} weight="medium" /></Text>
                </span>
              )}
              <span>this month so far <Text tone="secondary" weight="medium">{formatMoney(view.rate.monthToDate)}</Text></span>
            </span>
          </span>
        </Text>
      )}
      intro={<PageIntro>{INTRO}</PageIntro>}
    />
  );
}

/**
 * Concise 4-card run-rate, selected window, unit economics & quality/cap strip
 * across the full width (replaces the redundant 5-window card grid + lone Burn
 * rate row + uneven Tuning row so the Spend over time chart sits above the fold).
 */
function Summary({ view, chosen }: { view: AppSpendRead; chosen: AppSpendRead['strip'][number] }) {
  const r = view.rate;
  const u = view.unit;
  const w = WINDOW_WORD[view.window];
  const isAlarming = alarming(r.monthProjected, r.lastMonth);
  const beside = view.quality.beside === true;
  const qBase = beside ? chosen.spent + view.quality.spent : chosen.spent;
  const qShare = qBase > 0 ? view.quality.spent / qBase : 0;
  const capped = view.capHits.sessions;
  const fired = view.capHits.lines.filter((l) => l.count > 0);
  const firedTotal = fired.reduce((a, l) => a + l.count, 0);

  return (
    <section className={s.appSummaryGrid} aria-label="Burn rate and unit economics">
      <Panel surface="panel" padding="md" label="Burn rate">
        <div className={s.stat}>
          <Figure size="sm" label="Burn rate" value={formatMoney(r.perHour)} sub="an hour now" />
          <Text size="xs" tone="tertiary" tnum>
            projected{' '}
            {isAlarming ? (
              <span className={s.warnInk}>{formatMoney(r.monthProjected)}</span>
            ) : (
              formatMoney(r.monthProjected)
            )}
            /mo ({changeWords(r.monthProjected, r.lastMonth)} vs {formatMoney(r.lastMonth)})
          </Text>
        </div>
      </Panel>

      <Panel surface="panel" padding="md" label={`Window total (${WINDOW_WORD[chosen.window]})`}>
        <div className={s.stat}>
          <Figure
            size="sm"
            label={`Last ${WINDOW_WORD[chosen.window]}`}
            value={formatMoney(chosen.spent)}
            sub={<Change value={chosen.spent} prior={chosen.prior} size="xs" />}
          />
          <Text size="xs" tone="tertiary" tnum>on {formatMoney(chosen.prior)} {priorWords(chosen.window)}</Text>
        </div>
      </Panel>

      <Panel surface="panel" padding="md" label="Per session">
        <div className={s.stat}>
          <Figure
            size="sm"
            label="Per session"
            value={formatMoney(u.median.value)}
            sub={<>median · <Change value={u.median.value} prior={u.median.prior} size="xs" /></>}
          />
          <Text size="xs" tone="tertiary" tnum>
            p95 {formatMoney(u.p95.value)} · {formatMoney(u.perTurn.value)}/turn · {formatNum(u.sessions.value)} sessions
          </Text>
        </div>
      </Panel>

      <Panel surface="panel" padding="md" label="Quality spend">
        <div className={s.stat}>
          <Figure
            size="sm"
            label="Quality"
            value={formatMoney(view.quality.spent)}
            sub={beside ? `${formatPercent(qShare)} of ${w} with it, beside the total` : `${formatPercent(qShare)} of ${w}, in it`}
          />
          <span className={s.line2}>
            <Text size="xs" tone="tertiary" tnum>
              {capped > 0 ? <span className={s.warnInk}>{capped} capped</span> : '0 capped'} ·
            </Text>
            <a className={cn(s.inlineLink, s.change)} href="#spend-limits">
              {fired.length === 0 ? 'no cap line reached' : `lines reached ${formatNum(firedTotal)}×`}
            </a>
          </span>
        </div>
      </Panel>
    </section>
  );
}

const COUNTER: Record<string, string> = {
  cost_micros: 'cost',
  tokens_in: 'tokens in',
  tokens_out: 'tokens out',
  steps: 'steps',
  model_calls: 'model calls',
  tool_calls: 'tool calls',
};
const ACTION: Record<CapLine['action'], string> = {
  notify: 'notify',
  tell: 'tell the actor',
  refuse: 'refuse new work',
  stop: 'stop',
};

/** A counter's sum in its own unit: money, tokens, or a count. */
const amountOf = (counter: string, at: number) =>
  (counter === 'cost_micros' ? formatMoney(at) : counter.startsWith('tokens') ? formatTokens(at) : formatNum(at));

/** Whose sum a cap line holds, in words. */
const scopeOf = (c: CapLine) =>
  (c.scope === 'session' ? "a session's" : c.scope === 'subtree' ? "a root's subtree's" : c.actor ? `${c.actor}'s` : "an actor's");

/** A cap line in words: `a session's cost: notify at $0.0800`. */
export function capWords(c: CapLine): string {
  return `${scopeOf(c)} ${COUNTER[c.counter] ?? c.counter}: ${ACTION[c.action]} at ${amountOf(c.counter, c.at)}`;
}

/** A setting latest leaves unset: the node's default applies. */
const DEFAULT = 'the default';

/** The budget and steps in one line, as the brief writes it: `session cap $0.1000 · conserve at 80% · wrap up at 95% · on exhausted: finish · steps cap 2000`. */
export function limitsLine(l: PinnedLimits): string {
  const b = l.budget ?? {};
  const pool = b.sessionMicros ?? 0;
  const cap = l.steps?.cap ?? 0;
  return [
    pool > 0 ? `session cap ${formatMoney(pool)}` : 'no session cap',
    `conserve at ${b.softPct !== undefined ? `${b.softPct}%` : DEFAULT}`,
    `wrap up at ${b.wrapPct !== undefined ? `${b.wrapPct}%` : DEFAULT}`,
    `on exhausted: ${b.onExhausted ?? DEFAULT}`,
    cap > 0 ? `steps cap ${formatNum(cap)}` : 'no steps cap',
  ].join(' · ');
}

/**
 * The limits in words, framed in a surface Panel, a line each with its Change…
 * to the draft's key; the head's link to the revision's tree.
 */
function Limits({ view, compact = false }: { view: AppSpendRead; compact?: boolean }) {
  const l = view.limits;
  const b = l.budget ?? {};
  const pool = b.sessionMicros ?? 0;
  const steps = l.steps?.cap ?? 0;
  const app = view.head.name;
  const tree = l.revision ? href(`${routes.appPage(app, 'revisions')}/${encodeURIComponent(l.revision)}?key=app.budget.session_micros`) : undefined;
  const change = (key: string) => href(`${routes.appPage(app, 'revisions')}/draft?key=${encodeURIComponent(key)}`);
  const pct = (p: number) => (pool > 0 ? ` (${formatMoney(Math.round((pool * p) / 100))})` : '');
  const fired = (c: CapLine) =>
    view.capHits.lines.find((h) => h.key === c.key && h.counter === c.counter && h.at === c.at && (h.action === undefined || h.action === c.action))?.count ?? 0;
  const rows: { key: string; words: string; count?: number }[] = [
    { key: 'app.budget.session_micros', words: pool > 0 ? `a session may spend ${formatMoney(pool)}` : 'a session has no pool' },
    { key: 'app.budget.soft_pct', words: b.softPct !== undefined ? `it conserves from ${b.softPct}%${pct(b.softPct)}` : 'it conserves from the default share' },
    { key: 'app.budget.wrap_pct', words: b.wrapPct !== undefined ? `it wraps up from ${b.wrapPct}%${pct(b.wrapPct)}` : 'it wraps up from the default share' },
    { key: 'app.budget.on_exhausted', words: b.onExhausted === 'refuse' ? 'once spent, new messages are refused' : `once spent, a turn already talking to a person may finish${b.onExhausted ? '' : ' (the default)'}` },
    { key: 'app.steps.cap', words: steps > 0 ? `the entry root is told at ${formatNum(steps)} steps${l.steps?.grace !== undefined ? `, the actors held ${formatNum(l.steps.grace)} after` : ''}` : 'no steps cap' },
    ...l.caps.map((c) => ({ key: c.key, words: capWords(c), count: fired(c) })),
  ];

  return (
    <section aria-labelledby="spend-limits">
      <Panel surface="panel" padding="md">
        <div className={s.tableCard}>
          <div className={s.blockHead}>
            <div className={s.blockHeadStart}>
              <Title level="section" id="spend-limits">Limits</Title>
              <Text size="sm" tone="tertiary">
                {l.revision ? `as ${l.revision} pins them; a change is a revision` : 'no revision is latest yet; a change is a revision'}
              </Text>
            </div>
            {tree && <a className={s.link} href={tree}>{l.revision}'s tree</a>}
          </div>
          <Text size="xs" weight="medium">{limitsLine(l)}</Text>
          <ul className={compact ? s.limitsSingle : s.limits} aria-label="Limits in words">
            {rows.map((r, i) => (
              <li key={`${r.key}:${i}`} className={s.limit} data-key={r.key}>
                <span className={s.line2}>
                  <Text size="sm" tone="secondary">{r.words}</Text>
                  {r.count !== undefined && r.count > 0 && <Text size="xs" tone="warn" weight="medium" tnum>reached {r.count}×</Text>}
                </span>
                <a className={cn(s.inlineLink, s.change)} href={change(r.key)} aria-label={`Change ${r.key} in the draft`}>Change…</a>
              </li>
            ))}
          </ul>
        </div>
      </Panel>
    </section>
  );
}

/* Framed breakdown & session tables (matching Environment › Spend). */

function CutTable({ view, spent: total }: { view: AppSpendRead; spent: number }) {
  // the node's quality components are beside the total: each one's share is of the two together
  const spent = view.cut === 'quality' && view.quality.beside ? total + view.quality.spent : total;
  return (
    <section aria-labelledby="spend-cut">
      <Panel surface="panel" padding="md">
        <div className={s.tableCard}>
          <div className={s.blockHeadStart}>
            <Title level="section" id="spend-cut">{CUT_HEAD[view.cut]}</Title>
            <Text size="sm" tone="tertiary">the last {WINDOW_WORD[view.window]}, with the causes</Text>
          </div>
          <ul className={cn(s.table, s.tCut)} aria-label={`Spend ${CUT_HEAD[view.cut].toLowerCase()}`}>
            <li className={cn(s.row, s.headRule)} aria-hidden="true">
              <Label>{CUT_WORD[view.cut]}</Label>
              <span className={s.num}><Label>Spend</Label></span>
              <span className={s.cause}><Label>Share</Label></span>
              <span className={s.num}><Label>Change</Label></span>
              <span className={cn(s.num, s.cause)}><Label>Tokens in / out</Label></span>
              <span className={cn(s.num, s.cause)}><Label>Calls</Label></span>
              <span className={cn(s.num, s.cause)}><Label>Per 1M tokens</Label></span>
            </li>
            {view.rows.map((r) => {
              const share = spent > 0 ? r.spent / spent : 0;
              const tokens = r.tokensIn + r.tokensOut;
              return (
                <li key={r.key} className={s.row} data-key={r.key}>
                  <span className={s.nameCell}>
                    {view.cut === 'actor' ? (
                      <ActorName name={r.label} lane={r.lane as Lane | undefined} />
                    ) : (
                      <Text size="sm" weight="medium" mono={view.cut === 'model' || view.cut === 'revision'}>{r.label}</Text>
                    )}
                  </span>
                  <span className={s.num}><Text size="sm" tnum>{formatMoney(r.spent)}</Text></span>
                  <span className={cn(s.mid, s.cause)}><ShareBar share={share} lane={r.lane} label={`${formatPercent(share)} of the app's spend`} /></span>
                  <span className={s.num}><Change value={r.spent} prior={r.prior} size="sm" /></span>
                  <span className={cn(s.num, s.cause)}><Text size="sm" tone="secondary" tnum>{tokens > 0 ? `${formatTokens(r.tokensIn)} / ${formatTokens(r.tokensOut)}` : '—'}</Text></span>
                  <span className={cn(s.num, s.cause)}><Text size="sm" tone="secondary" tnum>{r.calls > 0 ? formatNum(r.calls) : '—'}</Text></span>
                  <span className={cn(s.num, s.cause)}><Text size="sm" tone="secondary" tnum>{tokens > 0 ? formatMoney(Math.round((r.spent * 1_000_000) / tokens)) : '—'}</Text></span>
                </li>
              );
            })}
          </ul>
        </div>
      </Panel>
    </section>
  );
}

function Tools({ view }: { view: AppSpendRead }) {
  if (view.tools.length === 0) return null;
  return (
    <section aria-labelledby="spend-tools">
      <Panel surface="panel" padding="md">
        <div className={s.tableCard}>
          <div className={s.blockHeadStart}>
            <Title level="section" id="spend-tools">Tools</Title>
            <Text size="sm" tone="tertiary">{formatMoney(view.split.tool)} of the window, by tool</Text>
          </div>
          <ul className={cn(s.table, s.tTools)} aria-label="Spend by tool">
            <li className={cn(s.row, s.headRule)} aria-hidden="true">
              <Label>Tool</Label>
              <span className={s.num}><Label>Spend</Label></span>
              <span className={s.num}><Label>Calls</Label></span>
            </li>
            {view.tools.map((t) => (
              <li key={t.name} className={s.row}>
                <Text size="sm" mono>{t.name}</Text>
                <span className={s.num}><Text size="sm" tnum>{formatMoney(t.spent)}</Text></span>
                <span className={s.num}><Text size="sm" tone="secondary" tnum>{formatNum(t.calls)}</Text></span>
              </li>
            ))}
          </ul>
        </div>
      </Panel>
    </section>
  );
}

function Costly({ view }: { view: AppSpendRead }) {
  return (
    <section aria-labelledby="spend-costly">
      <Panel surface="panel" padding="md">
        <div className={s.tableCard}>
          <div className={s.blockHeadStart}>
            <Title level="section" id="spend-costly">Costly sessions</Title>
            <Text size="sm" tone="tertiary">
              the {view.top.length} dearest in the last {WINDOW_WORD[view.window]}
              {view.capHits.sessions > 0 ? ` · ${view.capHits.sessions} ended by a cap` : ''}
            </Text>
          </div>
          {view.top.length === 0 ? (
            <div className={s.emptyRow}><Text tone="tertiary">no session in the window</Text></div>
          ) : (
            <ul className={cn(s.table, s.tTop)} aria-label="Costly sessions">
              <li className={cn(s.row, s.headRule)} aria-hidden="true">
                <Label>Session</Label>
                <span className={cn(s.num, s.cause)}><Label>Revision</Label></span>
                <span className={cn(s.num, s.cause)}><Label>Actors</Label></span>
                <span className={s.num}><Label>Steps</Label></span>
                <span className={s.num}><Label>Spend</Label></span>
                <span className={s.cause}><Label>Per step</Label></span>
              </li>
              {view.top.map((t) => (
                <li key={t.id} className={s.row} data-capped={t.capped || undefined}>
                  <span className={s.nameCell}>
                    <a className={s.link} href={href(routes.session(view.head.name, t.id))}>{t.label ?? t.id}</a>
                    {t.capped && <Tag tone="warn">capped</Tag>}
                    {t.live && !t.capped && <Text size="xs" tone="tertiary">live</Text>}
                  </span>
                  <span className={cn(s.num, s.cause)}><Text size="sm" tone="secondary"><EntityRef kind="revision" app={view.head.name} id={t.revision} /></Text></span>
                  <span className={cn(s.num, s.cause)}><Text size="sm" tone="secondary" tnum>{t.actors}</Text></span>
                  <span className={s.num}><Text size="sm" tone="secondary" tnum>{formatNum(t.steps)}</Text></span>
                  <span className={s.num}><Text size="sm" tone={t.capped ? 'warn' : 'primary'} weight={t.capped ? 'medium' : 'normal'} tnum>{formatMoney(t.spent)}</Text></span>
                  <span className={cn(s.mid, s.cause)}><Sparkline values={t.perStep} label={`${t.label ?? t.id}'s cost per step, ${t.perStep.length} groups of steps`} /></span>
                </li>
              ))}
            </ul>
          )}
        </div>
      </Panel>
    </section>
  );
}
