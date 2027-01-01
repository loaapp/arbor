/*
 * The eval (docs/2026-11-07-design-console-pages.md §3.7.5 "The eval"): Watch, Answer, Find.
 * Question: what does this eval test, and how are real sessions doing on it,
 * over time and by revision? It reads one view, view/quality/evals/{eval}
 * (docs/2026-11-08-design-console-views.md §4.1).
 *
 *   head        the eyebrow `App · Quality · Eval`, the eval's name with its
 *               version, the fact line (who wrote this version and when, how
 *               many versions, the app's environment), then the matcher on one
 *               line (`when triage runs · window: … · context: …`). No action
 *               bar: an eval runs nothing, and editing it is the CLI's.
 *   above       left, the eval in plain words, generated from its parts (the
 *               card's paragraph), then the author's note (why); right, the
 *               numbers: this week's mean and count per live revision (the
 *               matrix row), the judge's spend this week and per grade, and who
 *               uses it (the monitors that run it, on or off, sample and trigger
 *               in a phrase; the open experiments that decide by it; the
 *               benchmarks whose cases it fires on), each a link.
 *   trend       the dominant: the grade by day over 14 days, a line per live
 *               revision, the count as a band, the line dashed, the version
 *               changes as ticks; under it the measures as small multiples on
 *               the same days.
 *   definition  the judgements: the checks listed in words, the judge (its
 *               rubric, agent, model and the scores it answers, the grade
 *               marked); the grade rule in words; then the definition itself,
 *               read-only (JsonInput).
 *   below       the recent grades (when, session at the slice, revision, grade,
 *               measures, cost; a row's session opens its Ledger at the slice);
 *               the versions, each change in a line; the CLI's recipes (edit,
 *               with the current values; find matches).
 *
 * Departure from the card: Find matches is a recipe here, not a drawer: its
 * route (POST …/evals/{eval}/matches, handed) is not built and its drawer is
 * the next pass's, beside Keep into a benchmark.
 *
 * Responsive (a container query on the page's root): 1440 the plain words
 * beside the numbers; 1024 the numbers under the words; 768 the measures one
 * per row; 390 one column, the grades as two-line rows.
 */
import { CopyButton, EntityRef, Icon, JsonInput, Label, Status, Tag, Text, Time, Title } from '../../..';
import { Monitor as MonitorIcon, MonitorOff } from '../../../icons';
import { cn } from '../../../cn';
import { formatMoney } from '../../../values/format';
import { href, routes } from '../../../console/paths';
import { ViewFailed, ViewLoading } from '../../../console/ViewState';
import { evalLoaders } from '../../../data/quality';
import { useView } from '../../../data/useView';
import type { EvalView } from '../../../data/qualityViews';
import { TrendChart } from './Charts';
import { AppFacts, Fact, GradesTable, MeanMark, QualityHead, RouteLink, Term } from './QualityCommon';
import {
  EXPLAIN, checkWords, contextWords, gradeText, matcherLine, recipes, ruleWords,
  sampleWords, triggerWords, whenWords, windowWords,
} from './words';
import s from './Quality.module.css';

export function AppEval({ name, ev }: { name: string; ev: string }) {
  const q = useView(['app.quality.eval', name, ev], evalLoaders(name, ev));
  if (q.isPending) return <ViewLoading what="the eval" />;
  if (q.isError) return <ViewFailed what={`The eval ${ev}`} error={q.error} source={q.source} />;
  return <AppEvalBody view={q.data} />;
}

export function AppEvalBody({ view }: { view: EvalView }) {
  const e = view.eval;
  const def = e.definition;
  const app = view.head.name;
  return (
    <div className={s.page}>
      <QualityHead
        plate="app.quality.eval"
        eyebrow="App · Quality · Eval"
        title={e.name}
        marks={<Tag mono>{e.version}</Tag>}
        facts={(
          <>
            <span>{e.version} written by <Fact>{e.author}</Fact> <Time form="relative" at={e.at} now={view.asOf} size="sm" /></span>
            <span><Fact>{view.versions.length}</Fact> {view.versions.length === 1 ? 'version' : 'versions'}</span>
            <span>app <RouteLink to={routes.quality(app)}>{app}</RouteLink></span>
            <AppFacts head={view.head} />
          </>
        )}
        guideTitle="How an eval judges"
        guide={(
          <>
            <Term term="Matcher">{EXPLAIN.matcher}</Term>
            <Term term="Check">{EXPLAIN.check}</Term>
            <Term term="Judge">{EXPLAIN.judge}</Term>
          </>
        )}
        cli={{
          title: 'Changing it, and where else it fires',
          note: 'An edit makes a new version (grades keep the version they were taken by). Finding matches reads past conversations and grades nothing.',
          lines: [
            { what: 'Edit, with the current values', line: recipes.setEval(app, e.name, def) },
            { what: 'Find matches over the last week', line: `arbor quality eval matches ${e.name} --app ${app}` },
          ],
        }}
      />
      <div className={s.qRibbon}>
        <Text as="p" size="xs" tone="secondary" mono>{matcherLine(def)}</Text>
        <a className={s.backLink} href={href(routes.quality(app, 'evals'))}>All evals →</a>
      </div>
      <div className={s.evalTop}>
        <section className={cn(s.qCard, s.qCardPad, s.words)} aria-labelledby="eval-words">
          <Title level="section" id="eval-words">Evaluation rules</Title>
          <dl className={s.specGrid}>
            {e.note && (
              <>
                <dt><Label>Purpose</Label></dt>
                <dd><Text size="sm" tone="secondary">{e.note}</Text></dd>
              </>
            )}
            <dt><Label>Trigger</Label></dt>
            <dd>
              <Text size="sm" tone="secondary">
                when {whenWords(def.matcher.when)}{def.matcher.once ? ' · once per session' : ''}
              </Text>
            </dd>
            <dt><Label>Window</Label></dt>
            <dd><Text size="sm" tone="secondary">{windowWords(def.matcher.window, def.matcher.when)}</Text></dd>
            <dt><Label>Checks</Label></dt>
            <dd>
              {def.checks.length === 0 ? (
                <Text size="sm" tone="tertiary">None</Text>
              ) : (
                <ul className={s.plainList}>
                  {def.checks.map((c) => <li key={checkWords(c)}><Text size="sm" tone="secondary">{checkWords(c)}</Text></li>)}
                </ul>
              )}
            </dd>
            <dt><Label>LLM judge</Label></dt>
            <dd>
              {def.judge ? (
                <span className={s.judge}>
                  <Text size="sm" tone="secondary">
                    “{def.judge.rubric}” rubric · <Text size="xs" mono>{def.judge.agent}</Text>
                    {def.judge.model && <> (<Text size="xs" mono>{def.judge.model}</Text>)</>}
                    {' '}· reads {contextWords(def.matcher.context)}
                  </Text>
                  <span className={s.scores}>
                    {def.judge.scores.map((sc) => (
                      <Tag key={sc} tone={sc === def.judge!.grade ? 'accent' : 'neutral'}>
                        {sc === def.judge!.grade ? `${sc} · primary` : `${sc} · measure`}
                      </Tag>
                    ))}
                  </span>
                </span>
              ) : (
                <Text size="sm" tone="tertiary">None (checks only · free)</Text>
              )}
            </dd>
            <dt><Label>Scoring</Label></dt>
            <dd><Text size="sm" tone="secondary">{ruleWords(def)}</Text></dd>
            <dt><Label>Threshold</Label></dt>
            <dd><Text size="sm" tone="secondary" tnum>≥ {gradeText(def.threshold)} (minimum {def.readableN} grades)</Text></dd>
          </dl>
        </section>
        <aside className={cn(s.qCard, s.qCardPad, s.numbers)} aria-label="Live summary">
          <div className={s.numberBlock}>
            <Label>Live revisions (7 days)</Label>
            <ul className={s.liveList}>
              {view.live.map((l) => (
                <li key={l.revision} className={s.liveItem}>
                  <Text size="sm" weight="medium"><EntityRef kind="revision" app={view.head.name} id={l.revision} weight="medium" /></Text>
                  <MeanMark cell={l.cell} threshold={def.threshold} readableN={def.readableN} />
                </li>
              ))}
            </ul>
            <Text size="2xs" tone="tertiary" mono>threshold {gradeText(def.threshold)} · min n={def.readableN}</Text>
          </div>
          <div className={s.numberBlock}>
            <Label>Judge spend (7 days)</Label>
            <Text size="md" tnum>{def.judge ? formatMoney(view.spend.week) : 'free'}</Text>
            <Text size="xs" tone="tertiary">{def.judge ? `${formatMoney(view.spend.perGrade)} per grade · prior 7 days ${formatMoney(view.spend.prior)}` : 'checks only: $0 per grade'}</Text>
          </div>
          <div className={s.numberBlock}>
            <Label>Used by</Label>
            {view.usedBy.monitors.length === 0 && <Text size="sm" tone="warn">No monitor runs it: nothing grades live conversations with it.</Text>}
            <ul className={s.usedList}>
              {view.usedBy.monitors.map((m) => (
                <li key={m.name} className={s.usedMonitorItem}>
                  <span className={s.usedRowMain}>
                    <Icon icon={m.on ? MonitorIcon : MonitorOff} size="sm" />
                    <RouteLink to={routes.quality(app, `monitors/${m.name}`)}>{m.name}</RouteLink>
                    <Status tone={m.on ? 'live' : 'neutral'} size="sm">{m.on ? 'On' : 'Off'}</Status>
                  </span>
                  <Text size="2xs" tone="tertiary">{sampleWords(m.sample)}, {triggerWords(m.trigger)}</Text>
                </li>
              ))}
              {view.usedBy.experiments.map((x) => (
                <li key={x.id} className={s.usedRowMain} title={x.question}>
                  <Tag tone="neutral">experiment</Tag>
                  <span className={s.truncateLine}>
                    <RouteLink to={routes.quality(app, `experiments/${x.id}`)}>{x.question}</RouteLink>
                  </span>
                </li>
              ))}
              {view.usedBy.benchmarks.map((b) => (
                <li key={b.id} className={s.usedRowMain}>
                  <Tag tone="neutral">benchmark</Tag>
                  <span className={s.truncateLine}>
                    <RouteLink to={routes.quality(app, `benchmarks/${b.id}`)}>{b.name}</RouteLink>
                  </span>
                </li>
              ))}
            </ul>
          </div>
        </aside>
      </div>
      <section className={s.qCard} aria-labelledby="eval-trend">
        <div className={s.qCardHead}>
          <Title level="section" id="eval-trend">Score history</Title>
          <Text size="xs" tone="tertiary">live traffic grades · replay scores live on experiments &amp; benchmarks</Text>
        </div>
        <div className={s.qCardBody}>
          {view.usedBy.monitors.length === 0 && view.trend.series.every((x) => x.points.every((p) => !p))
            ? <Text as="p" tone="tertiary">No grades yet: a monitor has to run this eval before there is anything to draw.</Text>
            : <TrendChart trend={view.trend} label={`${e.name}'s grade`} threshold={def.threshold} readableN={def.readableN} ticks={view.trend.ticks} />}
          <Text as="p" size="xs" tone="tertiary">{EXPLAIN.version}</Text>
          {view.measures.length > 0 && (
            <div className={s.measures}>
              <Text as="p" size="sm" tone="secondary">{EXPLAIN.measure}</Text>
              <div className={s.multiples}>
                {view.measures.map((m) => (
                  <div key={m.name} className={s.multiple}>
                    <Label>{m.name}</Label>
                    <TrendChart trend={m.trend} label={m.name} readableN={def.readableN} size="sm" />
                  </div>
                ))}
              </div>
            </div>
          )}
        </div>
      </section>
      <section className={s.qCard} aria-labelledby="eval-grades">
        <div className={s.qCardHead}>
          <Title level="section" id="eval-grades">Recent grades</Title>
          <Text size="xs" tone="tertiary">newest first · click a session to open its Ledger slice</Text>
        </div>
        <div className={s.qTableWrap}>
          <GradesTable app={app} grades={view.recent} asOf={view.asOf} label={`${e.name}'s recent grades`} thresholdOf={() => def.threshold} show={{ revision: true, monitor: true, measures: view.measures.length > 0 }} />
        </div>
      </section>
      <div className={s.evalBottomGrid}>
        <section className={s.qCard} aria-labelledby="eval-definition">
          <div className={s.qCardHead}>
            <Title level="section" id="eval-definition">Definition JSON</Title>
            <CopyButton text={JSON.stringify(def, null, 2)} label="Copy definition JSON" />
          </div>
          <div className={s.qCardBody}>
            <JsonInput label="Eval definition" value={JSON.stringify(def, null, 2)} onChange={() => {}} readOnly lines={9} hint="Read-only: edits create a new version via CLI recipes above." />
          </div>
        </section>
        <section className={s.qCard} aria-labelledby="eval-versions">
          <div className={s.qCardHead}>
            <Title level="section" id="eval-versions">Version history</Title>
            <Text size="xs" tone="tertiary" tnum>{view.versions.length} {view.versions.length === 1 ? 'version' : 'versions'}</Text>
          </div>
          <div className={s.qCardBody}>
            <ol className={s.versions}>
              {view.versions.map((v) => (
                <li key={v.version} className={s.version}>
                  <Tag mono>{v.version}</Tag>
                  <Text size="sm">{v.change}</Text>
                  <Text size="xs" tone="tertiary">by {v.by} <Time form="relative" at={v.at} now={view.asOf} size="xs" /></Text>
                </li>
              ))}
            </ol>
          </div>
        </section>
      </div>
    </div>
  );
}
