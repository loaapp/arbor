/*
 * The app's Probes (docs/2026-11-07-design-console-pages.md §3.7.5 "Probes"):
 * framed single-line ledger table matching Evals, Monitors, Benchmarks, and
 * Experiments, with a `?peek=probe:<id>` drawer for the full key diff & grades,
 * `?peek=form:keep.<probe>` for Keep as case, and inline Formalize confirmation.
 */
import { useState } from 'react';
import {
  Button, Drawer, DrawerBody, DrawerFoot, DrawerHead,
  DrawerSection, EntityRef, Icon, Label, Tag, Text, Time, Title,
} from '../../..';
import { ArrowRight, GitFork } from '../../../icons';
import { cn } from '../../../cn';
import { formatMoney } from '../../../values/format';
import { useQueryState } from '../../../console/query';
import { routes } from '../../../console/paths';
import { ViewFailed, ViewLoading } from '../../../console/ViewState';
import { probesLoaders } from '../../../data/quality';
import { useView } from '../../../data/useView';
import { QUALITY_ROUTES, type ProbeRow, type ProbesView, type QualityOwner } from '../../../data/qualityViews';
import { AskBar } from './Experiment';
import { Terms, ownerPath } from './Offline';
import { AppFacts, AppState, Fact, GradeValue, PEEK, QualityHead, RouteLink, would } from './QualityCommon';
import { EXPLAIN, gradeText, recipes } from './words';
import s from './Quality.module.css';

export function AppProbes({ name }: { name: string }) {
  const q = useView(['app.quality.probes', name], probesLoaders(name));
  if (q.isPending) return <ViewLoading what="the probes" />;
  if (q.isError) return <ViewFailed what="The app's probes" error={q.error} source={q.source} />;
  return <AppProbesBody view={q.data} />;
}

export function keepAsCase(app: string, probe: string, owner: QualityOwner) {
  would(QUALITY_ROUTES.probeKeep, 'keep the probe as a case', { app, probe, owner: `${owner.kind}:${owner.id}` });
}

export function formalize(app: string, probe: string) {
  would(QUALITY_ROUTES.probeFormalize, 'formalize the probe into an experiment', { app, probe });
}

const KEPT = 'form:keep.';

export function AppProbesBody({ view }: { view: ProbesView }) {
  const qs = useQueryState();
  const app = view.head.name;
  const raw = qs.get(PEEK) ?? '';
  const keeping = raw.startsWith(KEPT) ? view.probes.find((p) => p.id === raw.slice(KEPT.length)) : undefined;
  const total = view.probes.reduce((a, p) => a + p.cost, 0);
  const open = view.probes.find((p) => !p.kept) ?? view.probes[0];

  return (
    <div className={s.page}>
      <QualityHead
        plate="app.quality.probes"
        eyebrow="App · Quality · Probes"
        title={app}
        marks={<AppState head={view.head} />}
        facts={(
          <>
            <AppFacts head={view.head} />
            <span><Fact>{view.probes.length}</Fact> recent {view.probes.length === 1 ? 'probe' : 'probes'}</span>
            <span><Fact>{formatMoney(total)}</Fact> in all</span>
          </>
        )}
        intro={EXPLAIN.probeShort}
        guideTitle="How single-step probes work"
        guide={(
          <Terms items={[
            ['Probe', EXPLAIN.probe],
            ['Keep as case', EXPLAIN.keep],
            ['Formalize', EXPLAIN.formalize],
          ]} />
        )}
        cli={{
          title: 'Probing, as the CLI says it',
          note: "A probe's change is written in the CLI, or from a session Ledger's Try a change here action.",
          lines: [
            { what: 'Probe a step', line: recipes.probe(app) },
            { what: 'Keep as case', line: recipes.keepCase(app, open?.id ?? '<probe>', view.owners?.[0]) },
            { what: 'Formalize', line: recipes.formalize(app, open?.id ?? '<probe>') },
          ],
        }}
      />

      <section className={s.qCard} aria-labelledby="probes-list">
        <div className={s.qCardHead}>
          <span className={s.hubCluster}>
            <Title level="section" id="probes-list">Recent probes</Title>
            <Text size="xs" tone="tertiary" tnum>{view.probes.length} total</Text>
          </span>
          <Text size="xs" tone="tertiary">newest first · click a probe or key to inspect the forked replay</Text>
        </div>

        {view.probes.length === 0 ? (
          <div className={s.qCardBody}>
            <Text as="p" tone="tertiary">No probes yet. The Ledger’s Try a change here starts one, or open CLI recipes above.</Text>
          </div>
        ) : (
          <div className={s.qTableWrap}>
            <table className={cn(s.table, s.ledgerTable, s.probesTable)} aria-label="Probes">
              <thead>
                <tr>
                  <th scope="col"><Label>Probe</Label></th>
                  <th scope="col"><Label>When</Label></th>
                  <th scope="col"><Label>Origin · step</Label></th>
                  <th scope="col"><Label>Key tweaked</Label></th>
                  <th scope="col" className={s.flexCol}><Label>Outcome</Label></th>
                  <th scope="col" className={s.num}><Label>Grades</Label></th>
                  <th scope="col" className={s.cVerb}><Label>Result</Label></th>
                </tr>
              </thead>
              <tbody>
                {view.probes.map((p) => (
                  <ProbeRowLine
                    key={p.id}
                    app={app}
                    p={p}
                    asOf={view.asOf}
                    onKeep={() => qs.set({ [PEEK]: `${KEPT}${p.id}` })}
                  />
                ))}
              </tbody>
            </table>
          </div>
        )}
      </section>

      <Drawer open={keeping !== undefined} onClose={() => qs.close(PEEK)}>
        <DrawerHead kind="Probe" title={keeping ? `Keep ${keeping.id} as a case` : 'Keep as case'} />
        {keeping && <KeepForm app={app} p={keeping} owners={view.owners ?? []} onDone={() => qs.close(PEEK)} />}
      </Drawer>
    </div>
  );
}

const pointWords = (p: ProbeRow) => (p.step !== undefined ? `at step ${p.step}` : `at position ${p.position ?? '?'}`);

function keptWords(p: ProbeRow) {
  if (!p.kept) return 'nothing kept';
  return p.kept.kind === 'case'
    ? `kept as a case of ${p.kept.owner.kind === 'benchmark' ? `the ${p.kept.owner.name} benchmark` : `“${p.kept.owner.name}”`}`
    : `formalized as “${p.kept.name}”`;
}

function shortKeptWords(p: ProbeRow) {
  if (!p.kept) return '—';
  return p.kept.kind === 'case'
    ? `Case → ${p.kept.owner.name}`
    : 'Formalized →';
}

function ProbeRowLine({
  app,
  p,
  asOf,
  onKeep,
}: {
  app: string;
  p: ProbeRow;
  asOf: string;
  onKeep: () => void;
}) {
  const [asking, setAsking] = useState(false);
  const firstKey = p.changes[0]?.key ?? 'change';
  const extraKeys = p.changes.length - 1;
  const fullKept = keptWords(p);
  const probeTo = routes.quality(app, `probes/${p.id}`);

  return (
    <tr>
      <td>
        <RouteLink to={probeTo} label={`Open probe ${p.id} fork replay`}>
          <span className={s.probeIdPill}>
            <Icon icon={GitFork} size="xs" />
            <Text size="xs" mono weight="medium">{p.id}</Text>
            <Icon icon={ArrowRight} size="xs" />
          </span>
        </RouteLink>
      </td>
      <td title={p.by ? `by ${p.by} · ${formatMoney(p.cost)}` : formatMoney(p.cost)}>
        <Time form="relative" at={p.at} now={asOf} size="xs" />
      </td>
      <td>
        <Text size="xs" tone="secondary">
          <RouteLink to={p.step !== undefined ? routes.step(app, p.session.id, p.step) : routes.sessionPage(app, p.session.id, 'ledger')}>
            {p.session.label} {pointWords(p)}
          </RouteLink>
          {' '}on <EntityRef kind="revision" app={app} id={p.revision} />
        </Text>
      </td>
      <td>
        <RouteLink to={probeTo} label={`${firstKey}${extraKeys > 0 ? ` (+${extraKeys} more)` : ''} — open forked replay`}>
          <span className={s.probeKeyLink} title={`${firstKey}${extraKeys > 0 ? ` (+${extraKeys} more)` : ''}`}>
            {firstKey}{extraKeys > 0 ? ` +${extraKeys}` : ''}
          </span>
        </RouteLink>
      </td>
      <td className={s.flexCol}>
        <span className={s.flexCellInner}>
          {p.status !== 'done' && <Tag tone={p.status === 'failed' ? 'bad' : 'accent'}>{p.status}</Tag>}
          {p.outcome ? (
            <span className={s.truncateLine} title={p.outcome}>
              <Text size="xs" tone="secondary">{p.outcome}</Text>
            </span>
          ) : (
            <Text size="xs" tone="tertiary">—</Text>
          )}
        </span>
      </td>
      <td className={s.num}>
        {p.grades && p.grades.length > 0 ? (
          <span className={s.probeScores}>
            {p.grades.map((g, i) => (
              <span
                key={`${g.eval}:${i}`}
                title={
                  g.scalar === null
                    ? `${g.eval}: not graded`
                    : g.threshold !== undefined
                      ? `${g.eval}: ${gradeText(g.scalar)} (threshold ${gradeText(g.threshold)})`
                      : `${g.eval}: ${gradeText(g.scalar)}`
                }
              >
                {g.scalar === null
                  ? <Text size="xs" tone="tertiary">not graded</Text>
                  : <GradeValue value={g.scalar} threshold={g.threshold} />}
              </span>
            ))}
          </span>
        ) : (
          <Text size="xs" tone="tertiary">—</Text>
        )}
      </td>
      <td className={s.cVerb}>
        {!p.kept && p.status === 'done' ? (
          asking ? (
            <AskBar
              asking="formalize"
              words={`Formalize ${p.id}: a new experiment on ${p.revision}, its change as c1, ${p.session.label} ${pointWords(p)} its first case${p.grades ? `, and ${p.grades.map((g) => g.eval).join(', ')} deciding` : ''}.`}
              onYes={() => { formalize(app, p.id); setAsking(false); }}
              onNo={() => setAsking(false)}
            />
          ) : (
            <span className={s.probeActions}>
              <Button size="sm" onClick={onKeep}>Keep as case</Button>
              <Button size="sm" onClick={() => setAsking(true)}>Formalize</Button>
            </span>
          )
        ) : (
          <span title={fullKept}>
            <Text size="xs" tone={p.kept ? 'secondary' : 'tertiary'}>
              {p.kept
                ? <RouteLink to={routes.quality(app, p.kept.kind === 'case' ? ownerPath(p.kept.owner) : `experiments/${p.kept.id}`)}>{shortKeptWords(p)}</RouteLink>
                : '—'}
            </Text>
          </span>
        )}
      </td>
    </tr>
  );
}

export function KeepForm({ app, p, owners, onDone }: { app: string; p: ProbeRow; owners: QualityOwner[]; onDone: () => void }) {
  const [owner, setOwner] = useState<QualityOwner | undefined>(owners[0]);
  return (
    <>
      <DrawerBody>
        <DrawerSection>
          <Text as="p" size="sm" tone="secondary">{p.session.label} {pointWords(p)} becomes a case of the owner picked: everything up to the step as the prefix, what happened after it as the original outcome. The owner’s next run replays it.</Text>
        </DrawerSection>
        <DrawerSection title="Into">
          <ul className={s.ownerList} aria-label="Into">
            {owners.map((o) => {
              const on = owner?.kind === o.kind && owner.id === o.id;
              return (
                <li key={`${o.kind}:${o.id}`}>
                  <button type="button" className={s.ownerChoice} aria-pressed={on} onClick={() => setOwner(o)}>
                    <Text size="xs" tone="tertiary">{o.kind}</Text>
                    <Text size="sm" weight={on ? 'medium' : 'normal'}>{o.name}</Text>
                  </button>
                </li>
              );
            })}
          </ul>
        </DrawerSection>
      </DrawerBody>
      <DrawerFoot label="Keep actions" note={owner ? <Text size="xs" tone="tertiary" mono>{recipes.keepCase(app, p.id, owner)}</Text> : undefined}>
        <Button variant="primary" disabled={!owner} onClick={() => { if (owner) keepAsCase(app, p.id, owner); onDone(); }}>Keep</Button>
        <Button variant="tertiary" onClick={onDone}>Cancel</Button>
      </DrawerFoot>
    </>
  );
}
