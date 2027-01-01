/*
 * The session's Quality (docs/2026-11-07-design-console-pages.md §3.8.7): Evaluate, on this
 * session. Question: what did the evals say about this session, and what has
 * been tried from it? It reads one view, the session's view/quality
 * (docs/2026-11-08-design-console-views.md §5).
 */
import { useState } from 'react';
import { ActionBar, Button, Drawer, DrawerBody, DrawerFoot, DrawerHead, DrawerSection, Label, Money, Text, Time, Title } from '../..';
import { Keep, TryChange } from '../../icons';
import { useQueryState } from '../../console/query';
import { href, routes } from '../../console/paths';
import { ViewFailed, ViewLoading } from '../../console/ViewState';
import { sessionQualityLoaders } from '../../data/quality';
import { useView } from '../../data/useView';
import { QUALITY_ROUTES, type SessionQualityView, type UngradedMatch } from '../../data/qualityViews';
import { GradeValue, RouteLink, would } from '../app/quality/QualityCommon';
import { Changes, GradeChips, RoleTags, ownerPath, provenanceWords } from '../app/quality/Offline';
import { EXPLAIN, gradeText, recipes } from '../app/quality/words';
import { SessionHead } from './SessionHead';
import s from './Quality.module.css';

export function SessionQuality({ app, id }: { app: string; id: string }) {
  const q = useView(['session.quality', app, id], sessionQualityLoaders(app, id));
  if (q.isPending) return <ViewLoading what="the session's quality" />;
  if (q.isError) return <ViewFailed what="The session's quality" error={q.error} source={q.source} />;
  return <SessionQualityBody view={q.data} />;
}

const PEEK = 'peek';

const REASON: Record<UngradedMatch['reason'], string> = {
  sampled_out: 'the monitor grades a share of matches, and this one was not picked',
  clipped: 'picked, but the monitor’s hourly ceiling was already reached',
  due: 'picked, and waiting for the monitor’s trigger',
};

/** The verdict line: how many evals fired, graded, passing, under; what was not graded and why. */
export function verdictLine(v: SessionQualityView): string {
  const fired = new Set([...v.grades.map((g) => g.eval), ...v.ungraded.map((u) => u.eval)]).size;
  const under = v.grades.filter((g) => g.scalar !== null && g.scalar < g.threshold).length;
  const passing = v.grades.length - under;
  const by = (r: UngradedMatch['reason']) => v.ungraded.filter((u) => u.reason === r).length;
  const parts = [`${fired} ${fired === 1 ? 'eval' : 'evals'} fired`, `${v.grades.length} graded: ${passing} passing, ${under} under the line`];
  if (by('sampled_out')) parts.push(`${by('sampled_out')} sampled out`);
  if (by('clipped')) parts.push(`${by('clipped')} clipped`);
  if (by('due')) parts.push(`${by('due')} due`);
  return parts.join(' · ');
}

/** How often a case was replayed: by its replays, or the runs that replayed it where the view names those alone. */
function replayWords(n: number, byRuns: boolean): string {
  if (n === 0) return 'Not replayed yet: its owner’s next run will.';
  return byRuns ? `Replayed by ${n} ${n === 1 ? 'run' : 'runs'}.` : `Replayed ${n} ${n === 1 ? 'time' : 'times'}.`;
}

/** A replay session's facts: the run it is a replay in, its owner, the case it replays and the arm, each a link where the console has a page. */
function ReplayLine({ app, replay: r }: { app: string; replay: NonNullable<SessionQualityView['replay']> }) {
  const owner = r.owner.kind === 'probe' ? 'probes' : `${r.owner.kind === 'experiment' ? 'experiments' : 'benchmarks'}/${r.owner.id}`;
  const ownerWord = r.owner.kind === 'probe' ? 'a probe' : r.owner.kind === 'benchmark' ? `the ${r.owner.id} benchmark` : 'the experiment';
  return (
    <div role="note" aria-label="What this session replays"><Text as="p" size="sm" tone="secondary" tnum>
      A replay: <RouteLink to={routes.quality(app, r.owner.kind === 'probe' ? owner : `${owner}/runs/${r.runNumber}`)}>run {r.runNumber}</RouteLink> of{' '}
      <RouteLink to={routes.quality(app, owner)}>{ownerWord}</RouteLink>
      {r.owner.kind !== 'probe' && (r.caseNumber !== undefined
        ? <>, <RouteLink to={routes.quality(app, `${owner}/cases/${r.caseNumber}`)}>case #{r.caseNumber}</RouteLink></>
        : ', a case since removed')}
      , under {r.arm}{r.repeat ? `, repeat ${r.repeat}` : ''}.
    </Text></div>
  );
}

export function SessionQualityBody({ view }: { view: SessionQualityView }) {
  const qs = useQueryState();
  const app = view.app;
  const h = view.head;
  const peek = qs.get(PEEK) ?? '';
  const grade = peek.startsWith('grade:') ? view.grades.find((g) => g.id === peek.slice(6)) : undefined;
  const last = view.steps.count;
  const replays = view.cases.flatMap((c) => (c.replays ?? []).map((r) => ({ ...r, case: c })));
  return (
    <div className={s.page}>
      <SessionHead
        head={h}
        labels={view.labels}
        page="Quality"
        plate="session.quality"
        actions={(
          <ActionBar label="Quality actions">
            <Button onClick={() => qs.set({ [PEEK]: 'grade-now' })}>Grade now</Button>
            <Button icon={TryChange} onClick={() => would('quality.probe', 'try a change here', { app, session: h.id, step: last })}>Try a change here</Button>
            <Button icon={Keep} onClick={() => would('quality.case.keep', 'keep as case', { app, session: h.id, step: last })}>Keep as case</Button>
          </ActionBar>
        )}
      />

      <div className={s.verdictBar}>
        <div className={s.verdictMain}>
          <Text as="p" size="sm" weight="medium" tnum>{verdictLine(view)}</Text>
          {view.replay && <ReplayLine app={app} replay={view.replay} />}
        </div>
        <Button size="sm" variant="tertiary" onClick={() => qs.set({ [PEEK]: 'guide' })}>Terminology…</Button>
      </div>

      <section className={s.panel} aria-labelledby="sq-grades">
        <div className={s.panelHead}>
          <Title level="section" id="sq-grades">Grades &amp; Evaluation Matches</Title>
          <Text size="xs" tone="tertiary">click a score for reasoning · click steps to open Ledger</Text>
        </div>

        {(view.grades.length > 0 || view.ungraded.length > 0) && (
          <div className={s.colHeads} aria-hidden="true">
            <Label>Eval</Label>
            <Label>Score / Status</Label>
            <Label>Window</Label>
            <Label>Checks &amp; Notes</Label>
            <span className={s.monitor}><Label>Monitor</Label></span>
            <span className={s.end}><Label>Cost / Due</Label></span>
          </div>
        )}

        {view.grades.length === 0
          ? <div className={s.emptyPad}><Text as="p" size="sm" tone="tertiary">No eval has graded this session yet.</Text></div>
          : (
            <ul className={s.rows} aria-label="Grades on this session">
              {view.grades.map((g) => (
                <li key={g.id} className={s.row}>
                  <span className={s.evalCell}><RouteLink to={routes.quality(app, `evals/${g.eval}`)}>{g.eval}</RouteLink></span>
                  <span>
                    <button
                      type="button"
                      className={s.gradeButton}
                      onClick={() => qs.set({ [PEEK]: `grade:${g.id}` })}
                      aria-label={`${g.eval}: ${g.scalar === null ? 'not taken' : gradeText(g.scalar)} against its line of ${gradeText(g.threshold)}; open the reasoning`}
                    >
                      {g.scalar === null ? <Text size="xs" tone="tertiary">not taken</Text> : <GradeValue value={g.scalar} threshold={g.threshold} />}
                      <Text size="xs" tone="tertiary">line {gradeText(g.threshold)}</Text>
                    </button>
                  </span>
                  <span><a className={s.link} href={href(routes.step(h.app, h.id, g.slice.from))}>steps {g.slice.from}–{g.slice.to}</a></span>
                  <span className={s.detailCell}>
                    <Text size="xs" tone="secondary">
                      {g.measures.length
                        ? g.measures.map((m) => `${m.name} ${gradeText(m.value)}`).join(' · ')
                        : !g.checks ? '' : g.checks.failed.length ? `failed: ${g.checks.failed.join('; ')}` : `${g.checks.passed} ${g.checks.passed === 1 ? 'check' : 'checks'} passed`}
                    </Text>
                  </span>
                  <span className={s.monitor}><Text size="xs" tone="secondary">by <RouteLink to={routes.quality(app, `monitors/${g.monitor}`)}>{g.monitor}</RouteLink> <Time form="relative" at={g.at} now={view.asOf} size="xs" /></Text></span>
                  <span className={s.end}>{g.cost > 0 ? <Money micros={g.cost} /> : <Text size="xs" tone="tertiary">free</Text>}</span>
                </li>
              ))}
            </ul>
          )}

        {view.ungraded.length > 0 && (
          <div className={s.ungraded}>
            <div className={s.subHead}>
              <Label>Ungraded matches</Label>
              <Text size="xs" tone="tertiary">{view.ungraded.length} skipped or scheduled by monitor policy</Text>
            </div>
            <ul className={s.rows} aria-label="Fired, not graded">
              {view.ungraded.map((u) => (
                <li key={`${u.eval}:${u.slice.from}`} className={s.row}>
                  <span className={s.evalCell}><RouteLink to={routes.quality(app, `evals/${u.eval}`)}>{u.eval}</RouteLink></span>
                  <span>
                    <span className={s.reasonBadge} data-reason={u.reason}>
                      {u.reason === 'due' ? 'due' : u.reason === 'clipped' ? 'clipped' : 'sampled out'}
                    </span>
                  </span>
                  <span><a className={s.link} href={href(routes.step(h.app, h.id, u.slice.from))}>{u.slice.from === u.slice.to ? `step ${u.slice.from}` : `steps ${u.slice.from}–${u.slice.to}`}</a></span>
                  <span className={s.detailCell}><Text size="xs" tone="tertiary">{REASON[u.reason]}</Text></span>
                  <span className={s.monitor}><Text size="xs" tone="secondary">by <RouteLink to={routes.quality(app, `monitors/${u.monitor}`)}>{u.monitor}</RouteLink></Text></span>
                  <span className={s.end}>{u.dueAt ? <Text size="xs" tone="secondary" tnum>graded <Time form="relative" at={u.dueAt} now={view.asOf} size="xs" /></Text> : <span />}</span>
                </li>
              ))}
            </ul>
          </div>
        )}
      </section>

      <section className={s.block} aria-labelledby="sq-tried">
        <div className={s.sectionHead}>
          <Title level="section" id="sq-tried">Probes &amp; Saved Cases</Title>
          {view.holders.length > 0 && (
            <Text size="xs" tone="tertiary">
              Held by {view.holders.map((o) => (o.kind === 'benchmark' ? `the ${o.name} benchmark` : `“${o.name}”`)).join(', ')}
            </Text>
          )}
        </div>

        <div className={s.tried}>
          <div className={s.panel}>
            <div className={s.panelHead}>
              <Label>Probes</Label>
              <RouteLink to={routes.quality(app, 'probes')}>All probes →</RouteLink>
            </div>
            {view.probes.length === 0
              ? <div className={s.emptyPad}><Text as="p" size="sm" tone="tertiary">None yet: Try a change here starts one.</Text></div>
              : (
                <ul className={s.cards}>
                  {view.probes.map((p) => (
                    <li key={p.id} className={s.card}>
                      <div className={s.cardTop}>
                        <Text size="sm"><Text size="sm" weight="medium">{p.by}</Text> at <a className={s.link} href={href(routes.step(h.app, h.id, p.step ?? 0))}>{p.step !== undefined ? `step ${p.step}` : `position ${p.position ?? ''}`}</a> · <Time form="relative" at={p.at} now={view.asOf} size="xs" /></Text>
                        <RouteLink to={routes.quality(app, `probes/${p.id}`)}>Inspect probe →</RouteLink>
                      </div>
                      <Changes changes={p.changes} />
                      <Text as="p" size="sm">{p.outcome}</Text>
                      <div className={s.cardFoot}>
                        <GradeChips grades={p.grades ?? []} />
                        <Text size="xs" tone="secondary">
                          <Money micros={p.cost} /> · {p.kept ? <RouteLink to={routes.quality(app, p.kept.kind === 'case' ? ownerPath(p.kept.owner) : `experiments/${p.kept.id}`)}>{p.kept.kind === 'case' ? `kept as a case of ${p.kept.owner.name}` : `formalized as “${p.kept.name}”`}</RouteLink> : 'nothing kept'}
                        </Text>
                      </div>
                    </li>
                  ))}
                </ul>
              )}
          </div>

          <div className={s.rightStack}>
            <div className={s.panel}>
              <div className={s.panelHead}>
                <Label>Saved cases</Label>
                <Text size="xs" tone="tertiary" tnum>{view.cases.length} {view.cases.length === 1 ? 'case' : 'cases'}</Text>
              </div>
              {view.cases.length === 0
                ? <div className={s.emptyPad}><Text as="p" size="sm" tone="tertiary">None: Keep as case saves this conversation for later runs.</Text></div>
                : (
                  <ul className={s.cards}>
                    {view.cases.map((c) => (
                      <li key={c.id} className={s.card}>
                        <div className={s.cardTop}>
                          <Text size="sm">{c.number !== undefined ? `Case #${c.number}` : `The case “${c.name ?? c.id}”`} of <RouteLink to={routes.quality(app, ownerPath(c.owner))}>{c.owner.kind === 'benchmark' ? `the ${c.owner.name} benchmark` : `“${c.owner.name}”`}</RouteLink>{c.slice ? `, steps ${c.slice.from}–${c.slice.to}` : ''}</Text>
                          {c.role !== undefined && <RoleTags c={{ role: c.role, regression: c.regression ?? false }} />}
                        </div>
                        {c.foundBy !== undefined && <Text size="xs" tone="tertiary">{provenanceWords({ foundBy: c.foundBy, ...(c.copiedFrom ? { copiedFrom: c.copiedFrom } : {}) })}</Text>}
                        <Text size="xs" tone="secondary">
                          {replayWords(c.replays?.length ?? c.runs?.length ?? 0, c.replays === undefined)}
                          {c.replays === undefined && c.runs && c.runs.length > 0 && (
                            <> {c.runs.map((r, i) => <span key={r.id}>{i > 0 && ', '}<RouteLink to={routes.quality(app, `${ownerPath(c.owner)}/runs/${r.number}`)}>run {r.number}</RouteLink></span>)}</>
                          )}
                        </Text>
                      </li>
                    ))}
                  </ul>
                )}
            </div>

            <div className={s.panel}>
              <div className={s.panelHead}>
                <Label>Replay runs</Label>
                <Text size="xs" tone="tertiary" tnum>{replays.length} {replays.length === 1 ? 'run' : 'runs'}</Text>
              </div>
              {replays.length === 0
                ? <div className={s.emptyPad}><Text as="p" size="sm" tone="tertiary">None yet.</Text></div>
                : (
                  <ul className={s.replayRows} aria-label="Runs that replayed its cases">
                    {replays.map((r) => (
                      <li key={`${r.run}:${r.arm}:${r.case.id}`} className={s.replayRow}>
                        <RouteLink to={routes.quality(app, ownerPath(r.owner))}>{r.owner.name}</RouteLink>
                        <Text size="sm">run {r.number}</Text>
                        <Text size="sm" tone="secondary">under {r.arm}</Text>
                        <Text size="sm" tnum>mean {gradeText(r.mean)}</Text>
                        <span className={s.monitor}><Time form="relative" at={r.at} now={view.asOf} size="xs" /></span>
                        <span className={s.end}><Text size="xs" tone="tertiary">{r.case.number !== undefined ? `case #${r.case.number}` : r.case.name ?? ''}</Text></span>
                      </li>
                    ))}
                  </ul>
                )}
            </div>
          </div>
        </div>
      </section>

      <Drawer open={grade !== undefined} onClose={() => qs.close(PEEK)}>
        {grade && (
          <>
            <DrawerHead
              kind="Grade"
              title={`${grade.eval} on steps ${grade.slice.from}–${grade.slice.to}`}
              state={grade.scalar !== null ? <GradeValue value={grade.scalar} threshold={grade.threshold} /> : undefined}
              page={{ href: href(routes.quality(app, `evals/${grade.eval}`)), label: 'Open eval' }}
            />
            <DrawerBody>
              <DrawerSection>
                <Text as="p" size="sm" tone="secondary">{grade.eval} {grade.version} graded steps {grade.slice.from}–{grade.slice.to} {grade.scalar === null ? 'no grade' : gradeText(grade.scalar)} against its line of {gradeText(grade.threshold)}, asked by {grade.monitor}; {grade.cost > 0 ? 'one judge call' : 'checks only, free'}.</Text>
              </DrawerSection>
              <DrawerSection title={grade.reasoning ? 'Judge reasoning' : 'Checks'}>
                <Text as="p" size="sm">{grade.reasoning ?? (grade.checks ? `No judge: ${grade.checks.passed} ${grade.checks.passed === 1 ? 'check' : 'checks'} passed${grade.checks.failed.length ? `, failed: ${grade.checks.failed.join('; ')}` : ''}.` : 'No reasoning given.')}</Text>
              </DrawerSection>
              <DrawerSection>
                <a className={s.link} href={href(routes.step(h.app, h.id, grade.slice.from))}>Open Ledger at step {grade.slice.from} →</a>
              </DrawerSection>
            </DrawerBody>
          </>
        )}
      </Drawer>

      <Drawer open={peek === 'grade-now'} onClose={() => qs.close(PEEK)}>
        {peek === 'grade-now' && <GradeNow app={app} session={h.id} evals={view.evals} onDone={() => qs.close(PEEK)} />}
      </Drawer>

      <Drawer open={peek === 'guide'} onClose={() => qs.close(PEEK)}>
        {peek === 'guide' && (
          <>
            <DrawerHead kind="Quality Reference" title="Terminology &amp; how it works" />
            <DrawerBody>
              <DrawerSection title="Grades">
                <Text as="p" size="sm" tone="secondary">{EXPLAIN.grade}</Text>
              </DrawerSection>
              <DrawerSection title="Ungraded matches">
                <Text as="p" size="sm" tone="secondary">An eval fires wherever its condition matches, while a monitor decides which matches get graded and when: some are skipped on purpose to cap spend, and some wait for the conversation to play out. An ungraded match reflects that sampling policy, not a fault.</Text>
              </DrawerSection>
              <DrawerSection title="Probes &amp; saved cases">
                <Text as="p" size="sm" tone="secondary">{EXPLAIN.probe}</Text>
              </DrawerSection>
            </DrawerBody>
          </>
        )}
      </Drawer>
    </div>
  );
}

/** Grade now: one choice, the eval; for a session no monitor sampled. Grade and Cancel in the foot. */
function GradeNow({ app, session, evals, onDone }: { app: string; session: string; evals: string[]; onDone: () => void }) {
  const [ev, setEv] = useState(evals[0] ?? '');
  return (
    <>
      <DrawerHead kind="Grade" title="Grade now" />
      <DrawerBody>
        <DrawerSection>
          <Text as="p" size="sm" tone="secondary">Grades this session now with one eval, wherever its condition matches, outside any monitor’s sample. A judged eval is one model call a match.</Text>
        </DrawerSection>
        <DrawerSection title="Eval">
          <ul className={s.choices}>
            {evals.map((e) => (
              <li key={e}><button type="button" className={s.choice} aria-pressed={ev === e} onClick={() => setEv(e)}><Text size="sm" weight={ev === e ? 'medium' : 'normal'}>{e}</Text></button></li>
            ))}
          </ul>
        </DrawerSection>
      </DrawerBody>
      <DrawerFoot label="Grade actions" note={<Text size="xs" tone="tertiary" mono>{recipes.gradeNow(app, session, ev)}</Text>}>
        <Button variant="primary" disabled={!ev} onClick={() => {
          // TODO: quality.grade (the evals module's route: grade one eval on one session now)
          would(QUALITY_ROUTES.gradeNow, 'grade now', { app, session, eval: ev });
          onDone();
        }}>Grade</Button>
        <Button variant="tertiary" onClick={onDone}>Cancel</Button>
      </DrawerFoot>
    </>
  );
}
