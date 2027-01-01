/*
 * The monitor (docs/2026-11-07-design-console-pages.md §3.7.5 "The monitor"): Watch, Account.
 * Question: is this monitor covering what it should, within what it may
 * spend, and what is waiting? It reads one view, view/quality/monitors/{id}
 * (docs/2026-11-08-design-console-views.md §4.1).
 *
 *   head        the eyebrow `App · Quality · Monitor`, its name and On or Off,
 *               the fact line (who turned it on or off and when, how many evals,
 *               the app), the policy as one sentence, then the action bar: the
 *               card's one verb, Turn off or Turn on.
 *   above       the policy broken into its four parts (which sessions · how
 *               many · which evals · when), each its value in words and why it
 *               matters in a line; per eval it runs, this week's mean and count
 *               against the eval's line, linking to the eval for the trend.
 *   the days    the dominant: by day over 7 or 30 days (a view switch), graded,
 *               clipped and due stacked, the day's matches under each bar, the
 *               spend by day as its own small chart under it (the card's spend
 *               line, kept off a second axis).
 *   below       the due list (session, eval, due when, the trigger's reason in
 *               words: `quiet since 15:24`), recent grades (each opening the
 *               session at the slice), and the CLI's recipe for every other
 *               change, the current values filled in.
 *
 * Responsive (a container query on the page's root): 1440 the four parts two
 * by two beside the per-eval means; 1024 the means under them; 768 the parts
 * one per row; 390 one column, the due list two lines a row.
 */
import { useState } from 'react';
import { ActionBar, Button, Label, Segmented, Status, Text, Time, Title } from '../../..';
import { cn } from '../../../cn';
import { href, routes } from '../../../console/paths';
import { ViewFailed, ViewLoading } from '../../../console/ViewState';
import { monitorLoaders } from '../../../data/quality';
import { useView } from '../../../data/useView';
import type { DueItem, MonitorView } from '../../../data/qualityViews';
import { DayBars } from './Charts';
import { toggle } from './Monitors';
import { AppFacts, Fact, GradesTable, MeanMark, QualityHead, RouteLink, Term } from './QualityCommon';
import { EXPLAIN, durationWords, gradeText, filterWords, listWords, policyWords, recipes, sampleWords, triggerWords } from './words';
import s from './Quality.module.css';

export function AppMonitor({ name, id }: { name: string; id: string }) {
  const q = useView(['app.quality.monitor', name, id], monitorLoaders(name, id));
  if (q.isPending) return <ViewLoading what="the monitor" />;
  if (q.isError) return <ViewFailed what={`The monitor ${id}`} error={q.error} source={q.source} />;
  return <AppMonitorBody view={q.data} />;
}

/** A clock time in the operator's day: `15:24`. */
const clock = (at: string) => new Date(at).toLocaleTimeString('en-GB', { hour: '2-digit', minute: '2-digit' });

/** Why a match waits, in words. */
export function dueWords(d: DueItem): string {
  switch (d.reason.kind) {
    case 'after': return `matched at ${clock(d.reason.since)}`;
    case 'quiet': return `quiet since ${clock(d.reason.since)}`;
    case 'at_close': return 'waits for the session to close';
  }
}

export function AppMonitorBody({ view }: { view: MonitorView }) {
  const m = view.monitor;
  const app = view.head.name;
  const [span, setSpan] = useState<'7' | '30'>('7');
  const days = span === '7' ? view.days.slice(-7) : view.days;
  const parts = [
    { name: 'Session filter', value: filterWords(m.filter), why: 'Only matching conversations are eligible for grading.' },
    { name: 'Sample rate & cap', value: sampleWords(m.sample), why: 'Sampling bounds grading spend; the hourly ceiling caps traffic spikes.' },
    { name: 'Evaluations', value: listWords(m.evals), why: 'Each configured eval produces one grade per sampled match.' },
    { name: 'Trigger timing', value: triggerWords(m.trigger), why: m.trigger.kind === 'after' || m.trigger.kind === 'quiet' ? `Waits ${durationWords(m.trigger.ms)} so the conversation settles before grading.` : m.trigger.kind === 'at_close' ? 'Grades once the session closes.' : 'Grades immediately when the condition matches.' },
  ];
  return (
    <div className={s.page}>
      <QualityHead
        plate="app.quality.monitor"
        eyebrow="App · Quality · Monitor"
        title={m.name}
        marks={<Status tone={m.on ? 'live' : 'neutral'}>{m.on ? 'On' : 'Off'}</Status>}
        facts={(
          <>
            {m.toggled ? <span>turned {m.on ? 'on' : 'off'} by <Fact>{m.toggled.by}</Fact> <Time form="relative" at={m.toggled.at} now={view.asOf} size="sm" /></span> : <span>{m.on ? 'on' : 'off'}</span>}
            <span><Fact>{m.evals.length}</Fact> {m.evals.length === 1 ? 'eval' : 'evals'}</span>
            <span>app <RouteLink to={routes.quality(app, 'monitors')}>{app}</RouteLink></span>
            <AppFacts head={view.head} />
          </>
        )}
        actionsLabel="Monitor actions"
        actions={(
          <ActionBar label="Monitor actions">
            <Button onClick={() => toggle(app, m)}>{m.on ? 'Turn off' : 'Turn on'}</Button>
          </ActionBar>
        )}
        guideTitle="How monitor triggers & ceilings work"
        guide={(
          <>
            <Term term="Sample and ceiling">{EXPLAIN.sample}</Term>
            <Term term="Clipped">{EXPLAIN.clipped}</Term>
            <Term term="Due">{EXPLAIN.due}</Term>
          </>
        )}
        cli={{
          title: 'Changing the policy',
          note: "Update sample, ceiling, trigger, and evals via the CLI using this monitor's current values.",
          lines: [{ what: 'Set the sample, the ceiling, the trigger and the evals', line: recipes.setMonitor(app, m) }],
        }}
      />
      <div className={cn(s.qRibbon, !m.on && s.qRibbonWarn)}>
        <Text as="p" tone="secondary" size="sm">Policy: {policyWords(m)}.{!m.on && ' Monitor is paused: no live traffic is being graded.'}</Text>
        <a className={s.backLink} href={href(routes.quality(app, 'monitors'))}>All monitors →</a>
      </div>
      <div className={s.monitorTop}>
        <section className={cn(s.qCard, s.qCardPad, s.parts4)} aria-labelledby="monitor-policy">
          <Title level="section" id="monitor-policy">Sampling policy</Title>
          <dl className={s.partList}>
            {parts.map((p) => (
              <div key={p.name} className={s.part}>
                <dt><Label>{p.name}</Label></dt>
                <dd>
                  <Text as="p" weight="medium">{p.value}</Text>
                  <Text as="p" size="xs" tone="tertiary">{p.why}</Text>
                </dd>
              </div>
            ))}
          </dl>
        </section>
        <aside className={cn(s.qCard, s.qCardPad, s.numbers)} aria-labelledby="monitor-evals">
          <Title level="section" id="monitor-evals">Eval scores (7 days)</Title>
          <ul className={s.perEval}>
            {view.perEval.map((e) => (
              <li key={e.eval} className={s.perEvalItem}>
                <RouteLink to={routes.quality(app, `evals/${e.eval}`)}>{e.eval}</RouteLink>
                {e.threshold !== undefined && e.readableN !== undefined
                  ? <MeanMark cell={e.cell} threshold={e.threshold} readableN={e.readableN} />
                  : <Text size="xs" tone="secondary" tnum>{e.cell ? `${gradeText(e.cell.mean)} · n=${e.cell.n}` : '—'}</Text>}
              </li>
            ))}
          </ul>
          <Text size="xs" tone="tertiary">Scores collected by this monitor over the last 7 days.</Text>
        </aside>
      </div>
      <section className={s.qCard} aria-labelledby="monitor-days">
        <div className={s.qCardHead}>
          <Title level="section" id="monitor-days">Daily volume &amp; spend</Title>
          <Segmented size="sm" label="Days" value={span} onChange={(v) => setSpan(v as '7' | '30')} options={[{ value: '7', label: '7 days' }, { value: '30', label: '30 days' }]} />
        </div>
        <div className={s.qCardBody}>
          <Text as="p" size="sm" tone="secondary">Clipped counts sampled matches skipped because the hourly cap was reached. {m.week.clipped > 0 ? `This week ${m.week.clipped} sampled matches were clipped${m.clippedDays !== undefined ? ` across ${m.clippedDays} ${m.clippedDays === 1 ? 'day' : 'days'}` : ''}.` : 'No matches were clipped this week.'}</Text>
          <DayBars days={days} />
          {span === '30' && view.days.length < 30 && <Text as="p" size="xs" tone="tertiary">{view.days.length} days recorded since monitor creation.</Text>}
        </div>
      </section>
      <section className={s.qCard} aria-labelledby="monitor-due">
        <div className={s.qCardHead}>
          <Title level="section" id="monitor-due">Pending evaluations</Title>
          <Text size="xs" tone="tertiary" tnum>{view.due.length} waiting</Text>
        </div>
        <div className={s.qCardBody}>
          {view.due.length === 0
            ? <Text as="p" tone="tertiary">{m.trigger.kind === 'on_match' ? 'Nothing pending: this monitor grades immediately on match.' : 'No matches waiting on the trigger right now.'}</Text>
            : (
              <ul className={s.dueList}>
                {view.due.map((d) => (
                  <li key={`${d.session.id}:${d.eval}`} className={s.dueItem}>
                    <a className={s.inlineLink} href={href(routes.session(app, d.session.id))}>{d.session.label}</a>
                    <Text size="sm" tone="secondary">{d.eval}</Text>
                    <Text size="xs" tone="tertiary">{dueWords(d)}</Text>
                    <span className={s.dueWhen}>{d.dueAt ? <Text size="xs" tnum>graded <Time form="relative" at={d.dueAt} now={view.asOf} size="xs" /></Text> : <Text size="xs" tone="tertiary">at close</Text>}</span>
                  </li>
                ))}
              </ul>
            )}
        </div>
      </section>
      <section className={s.qCard} aria-labelledby="monitor-grades">
        <div className={s.qCardHead}>
          <Title level="section" id="monitor-grades">Recent grades</Title>
          <Text size="xs" tone="tertiary">newest first · click a session to open its Ledger slice</Text>
        </div>
        <div className={s.qTableWrap}>
          <GradesTable app={app} grades={view.recent} asOf={view.asOf} label={`${m.name}'s recent grades`} thresholdOf={(g) => view.perEval.find((e) => e.eval === g.eval)?.threshold} show={{ eval: true, revision: true }} />
        </div>
      </section>
    </div>
  );
}
