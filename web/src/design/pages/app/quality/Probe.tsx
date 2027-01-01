/*
 * Individual Probe fork & replay page (`/apps/{app}/quality/probes/{id}`):
 * shows the fork origin (session + step + base revision), the config override,
 * side-by-side Original vs. Probed Fork transcript comparison across the fork
 * point, evaluation grades & judge reasoning, and Keep as case / Formalize.
 */
import { useState } from 'react';
import {
  ActionBar, Button, Drawer, DrawerHead, EntityRef, Icon, Label, Money,
  Segmented, Status, Tag, Text, Time, Title,
} from '../../..';
import { GitFork } from '../../../icons';
import { cn } from '../../../cn';
import { formatMoney } from '../../../values/format';
import { useQueryState } from '../../../console/query';
import { href, routes } from '../../../console/paths';
import { ViewFailed, ViewLoading } from '../../../console/ViewState';
import { probeDetailLoaders } from '../../../data/quality';
import { useView } from '../../../data/useView';
import type { CaseLine, ProbeDetailView, ProbeRow } from '../../../data/qualityViews';
import { AskBar } from './Experiment';
import { Changes, Terms, ownerPath } from './Offline';
import { KeepForm, formalize } from './Probes';
import { Fact, GradeValue, PEEK, QualityHead, RouteLink } from './QualityCommon';
import { EXPLAIN, gradeText, recipes } from './words';
import s from './Quality.module.css';

export function AppProbe({ name, id }: { name: string; id: string }) {
  const q = useView(['app.quality.probe', name, id], probeDetailLoaders(name, id));
  if (q.isPending) return <ViewLoading what="the probe" />;
  if (q.isError) return <ViewFailed what={`The probe ${id}`} error={q.error} source={q.source} />;
  return <AppProbeBody view={q.data} />;
}

const KEPT_DRAWER = 'form:keep';

const pointWords = (p: ProbeRow) => (p.step !== undefined ? `step ${p.step}` : `position ${p.position ?? '?'}`);

export function AppProbeBody({ view }: { view: ProbeDetailView }) {
  const qs = useQueryState();
  const app = view.head.name;
  const p = view.probe;
  const [asking, setAsking] = useState(false);
  const hasBaseline = Boolean(view.transcripts.baseline && view.transcripts.baseline.length > 0);
  const [leftCol, setLeftCol] = useState<'original' | 'baseline'>('original');
  const keeping = qs.get(PEEK) === KEPT_DRAWER;

  const statusTone = p.status === 'done' ? 'ok' : p.status === 'failed' ? 'bad' : 'live';
  const statusWord = p.status === 'done' ? 'Completed' : p.status === 'failed' ? 'Failed' : 'Running';
  const originHref = p.step !== undefined
    ? routes.step(app, p.session.id, p.step)
    : routes.sessionPage(app, p.session.id, 'ledger');

  return (
    <div className={s.page}>
      <QualityHead
        plate="app.quality.probes"
        eyebrow="App · Quality · Probe"
        title={p.id}
        marks={<Status tone={statusTone}>{statusWord}</Status>}
        facts={(
          <>
            <span>
              forked from <RouteLink to={originHref}>{p.session.label ?? p.session.id} · {pointWords(p)}</RouteLink>
            </span>
            <span>base <EntityRef kind="revision" app={app} id={p.revision} weight="medium" /></span>
            <span>
              {p.by ? <>by <Fact>{p.by}</Fact> </> : null}
              <Time form="relative" at={p.at} now={view.asOf} size="sm" />
            </span>
            <span>cost <Fact>{formatMoney(p.cost)}</Fact></span>
          </>
        )}
        actionsLabel="Probe actions"
        actions={!p.kept && p.status === 'done' ? (
          asking ? (
            <AskBar
              asking="formalize"
              words={`Formalize ${p.id}: creates an experiment on ${p.revision} with this override as c1 and ${p.session.label ?? p.session.id} (${pointWords(p)}) as its first case.`}
              onYes={() => { formalize(app, p.id); setAsking(false); }}
              onNo={() => setAsking(false)}
            />
          ) : (
            <ActionBar label="Probe actions">
              <Button variant="primary" onClick={() => qs.set({ [PEEK]: KEPT_DRAWER })}>Keep as case</Button>
              <Button onClick={() => setAsking(true)}>Formalize</Button>
            </ActionBar>
          )
        ) : undefined}
        guideTitle="How single-step probes work"
        guide={(
          <Terms items={[
            ['Probe', EXPLAIN.probe],
            ['Keep as case', EXPLAIN.keep],
            ['Formalize', EXPLAIN.formalize],
          ]} />
        )}
        cli={{
          title: 'Probe CLI commands',
          lines: [
            { what: 'Run another probe', line: recipes.probe(app) },
            { what: 'Keep as case', line: recipes.keepCase(app, p.id, view.owners?.[0]) },
            { what: 'Formalize into experiment', line: recipes.formalize(app, p.id) },
          ],
        }}
      />

      <div className={cn(s.qRibbon, p.kept && s.qRibbonOk)}>
        <span className={s.qRibbonLead}>
          {p.kept ? (
            <Text size="sm" tone="ok">
              {p.kept.kind === 'case' ? (
                <>Saved as a test case in {p.kept.owner.kind} <RouteLink to={routes.quality(app, ownerPath(p.kept.owner))}>{p.kept.owner.name}</RouteLink>.</>
              ) : (
                <>Formalized into experiment <RouteLink to={routes.quality(app, `experiments/${p.kept.id}`)}>“{p.kept.name}”</RouteLink>.</>
              )}
            </Text>
          ) : (
            <Text size="sm" tone="secondary">
              {p.outcome ?? `Replayed ${p.session.label ?? p.session.id} from ${pointWords(p)} on ${p.revision} with ${p.changes.length} config ${p.changes.length === 1 ? 'override' : 'overrides'}.`}
            </Text>
          )}
        </span>
        <a className={s.backLink} href={href(routes.quality(app, 'probes'))}>All probes →</a>
      </div>

      <div className={s.probeDetailTop}>
        <section className={cn(s.qCard, s.qCardPad)} aria-labelledby="probe-config">
          <Title level="section" id="probe-config">Fork &amp; config override</Title>
          <dl className={s.specGrid}>
            <dt><Label>Origin session</Label></dt>
            <dd>
              <RouteLink to={originHref}>{p.session.label ?? p.session.id}</RouteLink>
              <Text size="xs" tone="tertiary"> · forked at {pointWords(p)}</Text>
            </dd>
            <dt><Label>Base revision</Label></dt>
            <dd><EntityRef kind="revision" app={app} id={p.revision} /></dd>
            {view.replaySession && (
              <>
                <dt><Label>Forked session</Label></dt>
                <dd>
                  <RouteLink to={routes.sessionPage(app, view.replaySession, 'ledger')}>
                    Open forked session Ledger ({view.replaySession}) →
                  </RouteLink>
                </dd>
              </>
            )}
            <dt><Label>Config diff</Label></dt>
            <dd>
              {p.changes.length > 0 ? <Changes changes={p.changes} /> : <Text size="xs" tone="tertiary">No config overrides (baseline replay)</Text>}
            </dd>
            {p.outcome && (
              <>
                <dt><Label>Outcome</Label></dt>
                <dd><Text size="sm" tone="secondary">{p.outcome}</Text></dd>
              </>
            )}
          </dl>
        </section>

        <section className={cn(s.qCard, s.qCardPad)} aria-labelledby="probe-grades">
          <Title level="section" id="probe-grades">Evaluation scores</Title>
          {!p.grades || p.grades.length === 0 ? (
            <Text as="p" size="sm" tone="tertiary">No evaluation matchers fired on the forked replay window.</Text>
          ) : (
            <ul className={s.gradeList}>
              {p.grades.map((g, i) => (
                <li key={`${g.eval}:${i}`} className={s.gradeItem}>
                  <span className={s.gradeLine}>
                    <RouteLink to={routes.quality(app, `evals/${g.eval}`)}>{g.eval}</RouteLink>
                    <Tag mono>{g.version}</Tag>
                    {g.scalar === null
                      ? <Text size="xs" tone="tertiary">not graded</Text>
                      : <GradeValue value={g.scalar} threshold={g.threshold} />}
                    {g.threshold !== undefined && (
                      <Text size="xs" tone="tertiary" tnum>threshold {gradeText(g.threshold)}</Text>
                    )}
                    {g.cost > 0 ? <Money micros={g.cost} /> : <Text size="xs" tone="tertiary">free</Text>}
                  </span>
                  <Text size="xs" tone="tertiary">
                    {g.checks.failed.length > 0
                      ? `checks failed: ${g.checks.failed.join('; ')}`
                      : g.checks.passed > 0
                        ? `${g.checks.passed} ${g.checks.passed === 1 ? 'check' : 'checks'} passed`
                        : 'LLM rubric evaluation'}
                  </Text>
                  {g.reasoning && <Text as="p" size="sm" tone="secondary">{g.reasoning}</Text>}
                </li>
              ))}
            </ul>
          )}
        </section>
      </div>

      <section className={s.qCard} aria-labelledby="probe-replay">
        <div className={s.qCardHead}>
          <span className={s.hubCluster}>
            <Title level="section" id="probe-replay">Fork replay comparison</Title>
            {view.divergence !== undefined && (
              <Tag tone="accent">diverged at step {view.divergence}</Tag>
            )}
          </span>
          {hasBaseline ? (
            <Segmented
              size="sm"
              label="Comparison baseline"
              value={leftCol}
              onChange={(v) => setLeftCol(v as 'original' | 'baseline')}
              options={[
                { value: 'original', label: 'Original session' },
                { value: 'baseline', label: `Baseline (${p.revision})` },
              ]}
            />
          ) : (
            <Text size="xs" tone="tertiary">shared prefix dimmed · post-fork steps highlighted</Text>
          )}
        </div>
        <div className={s.qCardBody}>
          <div className={s.probeDiffCols}>
            <ForkTranscriptPane
              title={leftCol === 'baseline' ? `Baseline replay · ${p.revision}` : `Original session · ${p.session.label ?? p.session.id}`}
              badge="Before tweak"
              forkPoint={pointWords(p)}
              lines={leftCol === 'baseline' && view.transcripts.baseline ? view.transcripts.baseline : view.transcripts.original}
            />
            <ForkTranscriptPane
              title={`Probed fork · ${p.id}`}
              badge="With override"
              forkPoint={pointWords(p)}
              lines={view.transcripts.fork}
              forked
            />
          </div>
        </div>
      </section>

      <Drawer open={keeping} onClose={() => qs.close(PEEK)}>
        <DrawerHead kind="Probe" title={`Keep ${p.id} as a case`} />
        {keeping && <KeepForm app={app} p={p} owners={view.owners ?? []} onDone={() => qs.close(PEEK)} />}
      </Drawer>
    </div>
  );
}

function ForkTranscriptPane({
  title,
  badge,
  forkPoint,
  lines,
  forked,
}: {
  title: string;
  badge: string;
  forkPoint: string;
  lines: readonly CaseLine[];
  forked?: boolean;
}) {
  const prefix = lines.filter((l) => !l.window);
  const post = lines.filter((l) => l.window);

  return (
    <section className={cn(s.probeDiffPane, forked && s.probeDiffPaneFork)} aria-label={title}>
      <div className={s.probePaneHead}>
        <Text size="xs" weight="medium">{title}</Text>
        <Tag tone={forked ? 'accent' : 'neutral'}>{badge}</Tag>
      </div>
      {lines.length === 0 ? (
        <Text as="p" size="xs" tone="tertiary">No transcript steps recorded for this side.</Text>
      ) : (
        <div className={s.probeTranscriptFlow}>
          {prefix.length > 0 && (
            <ol className={s.lines} aria-label={`${title} shared prefix`}>
              {prefix.map((l) => (
                <li key={`pre:${l.step}:${l.who}`} className={s.line2}>
                  <Text size="xs" tone="tertiary" mono tnum>{l.step}</Text>
                  <Text size="xs" tone="tertiary" weight="medium">{l.who}</Text>
                  <Text size="xs" tone="tertiary">{l.text}</Text>
                </li>
              ))}
            </ol>
          )}
          <div className={s.forkDivider}>
            <Icon icon={GitFork} size="xs" />
            <Label>{forked ? `Forked replay from ${forkPoint}` : `Original continuation from ${forkPoint}`}</Label>
          </div>
          <ol className={s.lines} aria-label={`${title} post-fork steps`}>
            {post.map((l) => (
              <li key={`post:${l.step}:${l.who}:${l.text}`} className={s.line2} data-window="true">
                <Text size="xs" tone="tertiary" mono tnum>{l.step}</Text>
                <Text size="xs" weight="medium">{l.who}</Text>
                <Text size="sm" tone="primary">{l.text}</Text>
              </li>
            ))}
          </ol>
        </div>
      )}
    </section>
  );
}
