/*
 * The environment's Spend (docs/2026-11-07-design-console-pages.md §3.3): Account the
 * environment, the bill-reading page. Question: how is our burn rate, is it
 * alarming, and where is the money going? It reads one view, views/spend
 * (docs/2026-11-08-design-console-views.md §3; data/spendViews.ts), over the chosen window.
 *
 *   head        the kit's PageHead: the eyebrow `Environment`, the title
 *               `Spend`, one fact line (the apps, this month so far, last
 *               month), and the page's intro.
 *   summary     three focused cards across the container width (no redundant
 *               5-window card strip): Burn rate (per hour now), Month
 *               projected (projected at current burn rate vs last month, in
 *               hazard ink when alarming), and Selected window total (synced
 *               with the chart's window picker).
 *   the chart   the dominant, framed in a surface panel: spend over time by
 *               app, a line each with the prior span ghosted behind, the one
 *               window selector (1 d · 72 h · 7 d · 14 d · 1 m) at its top
 *               right; unpriced calls highlighted in a warning callout bar.
 *   the tables  full-width two-column breakdown below the chart: By app on the
 *               left and By model provider and model on the right (stacking to
 *               one full-width column on narrower viewports).
 */
import { Figure, Label, PageHead, Cyanotype, PageIntro, Panel, Segmented, Text, Title } from '../..';
import { cn } from '../../cn';
import { formatMoney, formatPercent } from '../../values/format';
import { useQueryState } from '../../console/query';
import { envSpendLoaders } from '../../data/spend';
import { useView } from '../../data/useView';
import { SPEND_WINDOWS, type EnvSpendView, type SpendWindow } from '../../data/spendViews';
import { href, routes } from '../../console/paths';
import { ViewFailed, ViewLoading } from '../../console/ViewState';
import { Change, ShareBar, Sparkline, SpendChart, WINDOW_WORD, alarming, changeWords, priorWords } from '../spend/SpendParts';
import s from '../spend/Spend.module.css';

/** The window by the query (`?window=7d`), 7 d when none or not one of the five. */
export function windowOf(v: string | null): SpendWindow {
  return SPEND_WINDOWS.includes(v as SpendWindow) ? (v as SpendWindow) : '7d';
}

export function EnvSpend() {
  const q = useQueryState();
  const window = windowOf(q.get('window'));
  const v = useView(['env.spend', window], envSpendLoaders(window));
  if (v.isPending) return <ViewLoading what="the environment's spend" />;
  if (v.isError) return <ViewFailed what="The environment's spend" error={v.error} source={v.source} />;
  return <EnvSpendBody view={v.data} onWindow={(w) => q.set({ window: w }, { replace: true })} />;
}

const total = (xs: readonly number[]) => xs.reduce((a, b) => a + b, 0);

export function EnvSpendBody({ view, onWindow }: { view: EnvSpendView; onWindow: (w: SpendWindow) => void }) {
  const chosen = view.strip.find((t) => t.window === view.window)!;
  const appLink = (app: string) => href(routes.appPage(app, 'spend'));
  const windowSwitch = (
    <Segmented
      label="Window"
      size="sm"
      value={view.window}
      onChange={(w) => onWindow(w as SpendWindow)}
      options={SPEND_WINDOWS.map((w) => ({ value: w, label: WINDOW_WORD[w] }))}
    />
  );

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
                <Text size="sm" tone="tertiary">by app, the last {WINDOW_WORD[view.window]}</Text>
              </div>
              {windowSwitch}
            </div>
            <SpendChart chart={view.chart} window={view.window} label="spend by app" linkFor={appLink} />
            {view.unpriced > 0 && (
              <div className={s.callout}>
                <Text size="xs" tone="warn" weight="medium">{view.unpriced} {view.unpriced === 1 ? 'call' : 'calls'} unpriced</Text>
                <Text size="xs" tone="secondary">in the window: no price sheet priced them, so these figures are low by their cost.</Text>
                <a className={s.inlineLink} href={href(`${routes.envPage('settings')}?tab=prices`)}><Text size="xs" tone="accent" weight="medium">Price them in Settings →</Text></a>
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

      {/* 390: the window control moves above the breakdown tables when the chart hides */}
      <div className={s.narrowOnly}>{windowSwitch}</div>

      <div className={s.splitTables}>
        <ByApp view={view} spent={chosen.spent} appLink={appLink} />
        <ByModel view={view} spent={chosen.spent} />
      </div>
    </div>
  );
}

/** The page's intro (docs/2026-11-07-design-console-pages.md §2, owner review 2026-11-10). */
export const INTRO = 'What this environment has spent on model calls and tools, by app and by model provider, over the window you choose against the span before it. A call to a model with no price counts as free, so the figures read low while any call is marked unpriced.';

function Head({ view }: { view: EnvSpendView }) {
  return (
    <PageHead
      banner={<Cyanotype page="env.spend" />}
      eyebrow="Environment"
      title="Spend"
      facts={(
        <Text as="p" tone="secondary">
          <span className={s.parts}>
            <span className={s.partsIn} data-slot="parts">
              <span><Text tone="secondary" weight="medium">{view.apps.length}</Text> {view.apps.length === 1 ? 'app' : 'apps'}</span>
              <span>this month so far <Text tone="secondary" weight="medium">{formatMoney(view.rate.monthToDate)}</Text></span>
              <span>last month <Text tone="secondary" weight="medium">{formatMoney(view.rate.lastMonth)}</Text></span>
            </span>
          </span>
        </Text>
      )}
      intro={<PageIntro>{INTRO}</PageIntro>}
    />
  );
}

/** Concise 3-card run-rate & window summary strip across the full width (replaces the redundant 5-window card strip). */
function Summary({ view, chosen }: { view: EnvSpendView; chosen: EnvSpendView['strip'][number] }) {
  const r = view.rate;
  const isAlarming = alarming(r.monthProjected, r.lastMonth);
  return (
    <section className={s.summaryGrid} aria-label="Burn rate and projection">
      <Panel surface="panel" padding="md" label="Burn rate">
        <div className={s.stat}>
          <Figure size="sm" label="Burn rate" value={formatMoney(r.perHour)} sub="an hour now" />
          <Text size="xs" tone="tertiary" tnum>{formatMoney(r.perHour * 24)} per day at current pace</Text>
        </div>
      </Panel>
      <Panel surface="panel" padding="md" label="Month projected">
        <div className={s.stat}>
          <Figure
            size="sm"
            label="Month projected"
            value={isAlarming ? <span className={s.warnInk}>{formatMoney(r.monthProjected)}</span> : formatMoney(r.monthProjected)}
            sub={changeWords(r.monthProjected, r.lastMonth)}
          />
          <Text size="xs" tone="tertiary" tnum>this month so far {formatMoney(r.monthToDate)} · last month {formatMoney(r.lastMonth)}</Text>
        </div>
      </Panel>
      <Panel surface="panel" padding="md" label={`Window total (${WINDOW_WORD[chosen.window]})`}>
        <div className={s.stat}>
          <Figure size="sm" label={`Last ${WINDOW_WORD[chosen.window]}`} value={formatMoney(chosen.spent)} sub={<Change value={chosen.spent} prior={chosen.prior} size="xs" />} />
          <Text size="xs" tone="tertiary" tnum>on {formatMoney(chosen.prior)} {priorWords(chosen.window)}</Text>
        </div>
      </Panel>
    </section>
  );
}

/** By app over the window: fills the left column of the two-column breakdown. */
function ByApp({ view, spent, appLink }: { view: EnvSpendView; spent: number; appLink: (a: string) => string }) {
  const rows = [...view.apps].sort((a, b) => b.spent - a.spent);
  return (
    <section aria-labelledby="spend-apps">
      <Panel surface="panel" padding="md">
        <div className={s.tableCard}>
          <div className={s.blockHeadStart}>
            <Title level="section" id="spend-apps">By app</Title>
            <Text size="sm" tone="tertiary">the last {WINDOW_WORD[view.window]}</Text>
          </div>
          {rows.length === 0 ? (
            <div className={s.emptyRow}><Text size="sm" tone="tertiary">No app spend in the last {WINDOW_WORD[view.window]}.</Text></div>
          ) : (
            <ul className={cn(s.table, s.tEnvApps)} aria-label="Spend by app">
              <li className={cn(s.row, s.headRule)} aria-hidden="true">
                <Label>App</Label>
                <span className={s.num}><Label>Spend</Label></span>
                <span className={s.cause}><Label>Share</Label></span>
                <span className={s.num}><Label>Change</Label></span>
                <span className={cn(s.num, s.cause)}><Label>Prior</Label></span>
                <span className={s.cause}><Label>Trend</Label></span>
              </li>
              {rows.map((a) => {
                const series = view.chart.series.find((x) => x.key === a.name);
                const share = spent > 0 ? a.spent / spent : 0;
                return (
                  <li key={a.name} className={s.row} data-app={a.name}>
                    <span className={s.nameCell}><a className={s.link} href={appLink(a.name)}>{a.name}</a></span>
                    <span className={s.num}><Text size="sm" tnum>{formatMoney(a.spent)}</Text></span>
                    <span className={cn(s.mid, s.cause)}><ShareBar share={share} lane={a.lane} label={`${formatPercent(share)} of the environment's spend`} /></span>
                    <span className={s.num}><Change value={a.spent} prior={a.prior} size="sm" /></span>
                    <span className={cn(s.num, s.cause)}><Text size="sm" tone="tertiary" tnum>{formatMoney(a.prior)}</Text></span>
                    <span className={cn(s.mid, s.cause)}>{series && <Sparkline values={series.buckets} lane={a.lane} label={`${a.name}'s spend over the window`} />}</span>
                  </li>
                );
              })}
            </ul>
          )}
        </div>
      </Panel>
    </section>
  );
}

/** By provider and model over the window: fills the right column of the two-column breakdown. */
function ByModel({ view, spent }: { view: EnvSpendView; spent: number }) {
  const paid = total(view.models.map((m) => m.spent));
  const rest = spent - paid;
  return (
    <section aria-labelledby="spend-models">
      <Panel surface="panel" padding="md">
        <div className={s.tableCard}>
          <div className={s.blockHeadStart}>
            <Title level="section" id="spend-models">By model provider and model</Title>
            <Text size="sm" tone="tertiary">the last {WINDOW_WORD[view.window]}</Text>
          </div>
          {view.models.length === 0 ? (
            <div className={s.emptyRow}><Text size="sm" tone="tertiary">No model calls recorded in the last {WINDOW_WORD[view.window]}.</Text></div>
          ) : (
            <ul className={cn(s.table, s.tEnvModels)} aria-label="Spend by model provider and model">
              <li className={cn(s.row, s.headRule)} aria-hidden="true">
                <Label>Provider · model</Label>
                <span className={s.num}><Label>Spend</Label></span>
                <span className={s.cause}><Label>Share</Label></span>
                <span className={s.num}><Label>Change</Label></span>
              </li>
              {view.models.map((m) => {
                const share = spent > 0 ? m.spent / spent : 0;
                return (
                  <li key={`${m.provider ?? ''}:${m.model}`} className={s.row}>
                    <span className={s.nameCell}>{m.provider && <><Text size="sm" tone="secondary">{m.provider}</Text><Text size="sm" tone="tertiary">·</Text></>}<Text size="sm" weight="medium" mono>{m.model}</Text></span>
                    <span className={s.num}><Text size="sm" tnum>{formatMoney(m.spent)}</Text></span>
                    <span className={cn(s.mid, s.cause)}><ShareBar share={share} label={`${formatPercent(share)} of the environment's spend`} /></span>
                    <span className={s.num}><Change value={m.spent} prior={m.prior} size="sm" /></span>
                  </li>
                );
              })}
            </ul>
          )}
          {rest > 0 && <span className={s.note}><Text size="xs" tone="tertiary">and {formatMoney(rest)} on tool calls, which no model provider is paid for; an app's Spend splits them by tool</Text></span>}
        </div>
      </Panel>
    </section>
  );
}
