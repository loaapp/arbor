/*
 * A session's Diagnostics (docs/2026-11-07-design-console-pages.md §3.8.8): Diagnose, the
 * telemetry. Question: what did the runtime do under this session, and where
 * did the time and the failures go? It reads one view, view/diagnostics
 * (docs/2026-11-08-design-console-views.md §5; its type in data/diagnosticsViews.ts), from the
 * current source.
 */
import { useLayoutEffect, useRef, useState, type ReactNode } from 'react';
import {
  ActorName, Button, Drawer, DrawerBody, DrawerDocument, DrawerFact, DrawerFacts, DrawerHead, DrawerSection, Duration, Icon, KindMark, Label, Money, Segmented, Status, Tag, Text, TextInput, Time, type TagTone,
} from '../..';
import { ChevronDown, ChevronRight, External, Maximize, Minimize, Search } from '../../icons';
import { cn } from '../../cn';
import { useQueryState } from '../../console/query';
import { diagnosticsLoaders, turnSpansLoaders } from '../../data/diagnostics';
import { useView } from '../../data/useView';
import type {
  DiagExchangeRead as DiagExchange, DiagLogRead as DiagLog, DiagSpan, DiagTurnRead as DiagTurn, LogLevel, SessionDiagnosticsRead as SessionDiagnosticsView, TurnEnding,
} from '../../data/diagnosticsViews';
import { href, routes } from '../../console/paths';
import { ViewFailed, ViewLoading } from '../../console/ViewState';
import { SessionHead } from './SessionHead';
import s from './Diagnostics.module.css';

export function Diagnostics({ app, id }: { app: string; id: string }) {
  const q = useView(['session.diagnostics', app, id], diagnosticsLoaders(app, id));
  if (q.isPending) return <ViewLoading what="the session's telemetry" />;
  if (q.isError) return <ViewFailed what="The session's telemetry" error={q.error} source={q.source} />;
  return <DiagnosticsBody view={q.data} />;
}

const TABS = [{ value: 'traces', label: 'Traces' }, { value: 'logs', label: 'Logs' }, { value: 'exchanges', label: 'Exchanges' }];
type Tab = 'traces' | 'logs' | 'exchanges';
const PEEK = 'peek';

export function DiagnosticsBody({ view }: { view: SessionDiagnosticsView }) {
  const q = useQueryState();
  const raw = q.get('tab');
  const tab: Tab = raw === 'logs' || raw === 'exchanges' ? raw : 'traces';
  const full = q.get('full') === '1';
  const peek = q.get(PEEK) ?? '';
  const span = peek.startsWith('span:') ? spanOf(view, peek.slice(5)) : undefined;
  // a turn read without its spans (the node's) reads them for the drawer
  const spanShown = span !== undefined && (span.span !== undefined || span.turn.spans === undefined);
  const exchange = peek.startsWith('exchange:') ? view.exchanges.find((x) => x.ref === peek.slice(9)) : undefined;
  const c = view.counts;

  return (
    <div className={s.page} data-full={full || undefined}>
      <SessionHead head={view.head} labels={view.labels} page="Diagnostics" plate="session.diagnostics" />
      <div className={s.commandBar}>
        <Segmented label="Telemetry" options={TABS} value={tab} onChange={(v) => q.set({ tab: v === 'traces' ? null : v, [PEEK]: null }, { replace: true })} />
        <div className={s.commandMeta}>
          <Text as="p" size="xs" tone="secondary" tnum>
            {c.turns} {c.turns === 1 ? 'turn' : 'turns'} · <Text size="xs" tone={c.errors > 0 ? 'bad' : 'secondary'} tnum>{c.errors} failed</Text> · p95 turn <Duration ms={c.p95} size="xs" tone="secondary" /> · {c.warnings} {c.warnings === 1 ? 'warning or error' : 'warnings and errors'} in {c.logs} log lines · {c.exchanges} exchanges
          </Text>
          {tab !== 'traces' && (
            <Button
              size="sm"
              variant="secondary"
              icon={full ? Minimize : Maximize}
              aria-pressed={full}
              onClick={() => q.set({ full: full ? null : '1' }, { replace: true })}
            >
              {full ? 'Windowed' : 'Expand view'}
            </Button>
          )}
        </div>
      </div>
      {tab === 'traces' && <Traces view={view} />}
      {tab === 'logs' && <Logs view={view} full={full} />}
      {tab === 'exchanges' && <Exchanges view={view} full={full} />}
      <Drawer open={spanShown} onClose={() => q.close(PEEK)}>
        {span && (span.span ? <SpanPeek view={view} turn={span.turn} span={span.span} /> : <ReadSpanPeek view={view} turn={span.turn} spanId={span.spanId} />)}
      </Drawer>
      <Drawer open={exchange !== undefined} onClose={() => q.close(PEEK)}>
        {exchange && <ExchangePeek view={view} x={exchange} />}
      </Drawer>
    </div>
  );
}

/** A span by `<trace id>:<span id>`: its turn, and the span where the turn carries its spans. */
function spanOf(view: SessionDiagnosticsView, key: string): { turn: DiagTurn; spanId: string; span?: DiagSpan } | undefined {
  const at = key.indexOf(':');
  const turn = view.traces.find((t) => t.traceId === key.slice(0, at));
  const spanId = key.slice(at + 1);
  const span = turn?.spans?.find((sp) => sp.id === spanId);
  return turn ? { turn, spanId, ...(span ? { span } : {}) } : undefined;
}

/** A span's drawer for a turn whose spans are read on demand. */
function ReadSpanPeek({ view, turn, spanId }: { view: SessionDiagnosticsView; turn: DiagTurn; spanId: string }) {
  const traceId = turn.traceId ?? '';
  const q = useView(['session.diagnostics.turn', view.head.app, view.head.id, traceId], turnSpansLoaders(view.head.app, view.head.id, traceId));
  if (q.isPending) return <DrawerBody><Text tone="tertiary" as="p">Reading the turn&apos;s spans…</Text></DrawerBody>;
  if (q.isError) return <DrawerBody><ViewFailed what="The turn's spans" error={q.error} source={q.source} /></DrawerBody>;
  const span = q.data.spans.find((sp) => sp.id === spanId);
  if (!span) return <DrawerBody><Text tone="tertiary" as="p">The turn has no span {spanId}.</Text></DrawerBody>;
  return <SpanPeek view={view} turn={{ ...turn, spans: q.data.spans }} span={span} />;
}

const actorOf = (view: SessionDiagnosticsView, name?: string) => view.actors.find((a) => a.name === name);

function Who({ view, name }: { view: SessionDiagnosticsView; name?: string }) {
  if (!name) return <Text size="sm" tone="tertiary">the session</Text>;
  const a = actorOf(view, name);
  return (
    <span className={s.who}>
      {a && <KindMark kind={a.kind} instanced={false} />}
      <ActorName name={name} lane={a?.lane} />
    </span>
  );
}

/** The session-wide steps a turn committed, in words: `step 20`, `steps 21–31`. */
const stepsWords = (steps: readonly number[]) => (steps.length === 1 ? `step ${steps[0]}` : `steps ${steps[0]}–${steps[steps.length - 1]}`);

/* Traces: a row a turn, opening its span tree. */

function Traces({ view }: { view: SessionDiagnosticsView }) {
  const q = useQueryState();
  const open = q.get('open');
  const toggle = (id: string) => q.set({ open: open === id ? null : id }, { replace: true });
  return (
    <section className={s.panel} aria-label="Traces">
      <ol className={cn(s.rows, s.traceRows)}>
        <li className={s.columns} aria-hidden="true">
          <span /><Label>Turn</Label><Label>Actor</Label><span className={s.wide}><Label>Started</Label></span><Label>Duration</Label><span className={s.wide}><Label>Steps</Label></span><Label>Status</Label><span className={cn(s.wide, s.num)}><Label>Cost</Label></span>
        </li>
        {view.traces.map((t) => (
          <TraceRow key={t.traceId ?? `${t.actor}:${t.epoch}`} view={view} turn={t} open={t.traceId !== undefined && open === t.traceId} onToggle={() => t.traceId && toggle(t.traceId)} />
        ))}
      </ol>
    </section>
  );
}

/** How a turn ended, in a word: the node's status word, or Failed / Ok where the source names none. */
const ENDING: Record<TurnEnding, string> = {
  crash: 'Crashed', watchdog: 'Watchdog', lease_lost: 'Lease lost', stale: 'Stale', error: 'Failed', lost: 'Lost', shutdown: 'Shut down', stopped: 'Stopped',
};

/** A turn's status: its ending in words, bad where it failed, quiet where it was shut down or stopped. */
export function TurnStatus({ turn: t }: { turn: DiagTurn }) {
  if (t.status === 'error') return <Status tone="bad" size="sm">{t.ending ? ENDING[t.ending] : 'Failed'}</Status>;
  if (t.ending) return <Status tone="neutral" size="sm">{ENDING[t.ending]}</Status>;
  return <Status tone="ok" size="sm">Ok</Status>;
}

/** An error's first line, the rest (a stack) behind its title. */
const firstLine = (text: string) => text.split('\n')[0]!.trim();

function TraceRow({ view, turn: t, open, onToggle }: { view: SessionDiagnosticsView; turn: DiagTurn; open: boolean; onToggle: () => void }) {
  const onRowClick = (e: React.MouseEvent) => {
    if (t.traceId && !(e.target as HTMLElement).closest('a, button')) onToggle();
  };
  return (
    <>
      <li className={cn(s.row, t.traceId && s.clickableRow, open && s.opened)} data-trace={t.traceId} data-status={t.status} data-ending={t.ending} onClick={onRowClick}>
        {t.traceId
          ? (
            <button type="button" className={s.toggle} aria-expanded={open} aria-label={`${t.actor} turn ${t.epoch}: ${open ? 'close' : 'open'} its spans`} onClick={onToggle}>
              <Icon icon={open ? ChevronDown : ChevronRight} size="sm" />
            </button>
          )
          : <span className={s.toggle} title="No trace on this node" />}
        <Text size="sm" mono tnum>turn {t.epoch}</Text>
        <Who view={view} name={t.actor} />
        <span className={s.wide}><Time form="precise" at={t.started} now={view.asOf} size="xs" /></span>
        {t.duration !== undefined ? <Duration ms={t.duration} size="sm" /> : <Text size="sm" tone="tertiary">—</Text>}
        <span className={s.wide}><Text size="xs" tone="secondary" tnum>{stepsWords(t.steps)}{(t.spans?.length ?? t.spanCount) !== undefined && ` · ${t.spans?.length ?? t.spanCount} spans`}{!t.traceId && ' · no trace here'}</Text></span>
        <span className={s.status}><TurnStatus turn={t} /></span>
        <span className={cn(s.wide, s.num)}>{t.cost > 0 ? <Money micros={t.cost} size="xs" /> : <Text size="xs" tone="tertiary">—</Text>}</span>
        {t.error && <span className={s.rowError} title={t.error}><Text size="xs" tone={t.status === 'error' ? 'bad' : 'secondary'}>{firstLine(t.error)}</Text></span>}
      </li>
      {open && t.traceId && <li className={s.spansRow}>{t.spans ? <SpanTree turn={t} spans={t.spans} /> : <ReadSpanTree view={view} turn={t} traceId={t.traceId} />}</li>}
    </>
  );
}

/** A span's depth: how many parents it has. */
function depthOf(spans: readonly DiagSpan[], sp: DiagSpan): number {
  let d = 0;
  let p = sp.parent;
  while (p !== undefined && d < 8) {
    d++;
    p = spans.find((x) => x.id === p)?.parent;
  }
  return d;
}

/** A turn's span tree where the row does not carry the spans (the node's): read when the turn is opened. */
function ReadSpanTree({ view, turn: t, traceId }: { view: SessionDiagnosticsView; turn: DiagTurn; traceId: string }) {
  const q = useView(['session.diagnostics.turn', view.head.app, view.head.id, traceId], turnSpansLoaders(view.head.app, view.head.id, traceId));
  if (q.isPending) return <Text size="xs" tone="tertiary" as="p">Reading the turn&apos;s spans…</Text>;
  if (q.isError) return <ViewFailed what="The turn's spans" error={q.error} source={q.source} />;
  return <SpanTree turn={t} spans={q.data.spans} />;
}

function SpanTree({ turn: t, spans }: { turn: DiagTurn; spans: readonly DiagSpan[] }) {
  const q = useQueryState();
  const total = Math.max(1, spans[0]?.duration ?? 1);
  return (
    <ol className={s.spans} aria-label={`Spans of ${t.actor} turn ${t.epoch}`}>
      {spans.map((sp) => {
        const depth = depthOf(spans, sp);
        return (
          <li key={sp.id} className={s.span} data-depth={Math.min(depth, 3)} data-status={sp.status} data-span={sp.name}>
            <button type="button" className={s.spanName} onClick={() => q.set({ [PEEK]: `span:${t.traceId}:${sp.id}` })}>
              <Text size="xs" mono weight={depth <= 1 ? 'medium' : 'normal'}>{sp.name}</Text>
              {sp.subject && <Text size="xs" tone="secondary">{sp.subject}</Text>}
            </button>
            <span className={s.spanBar} aria-hidden="true">
              <svg viewBox="0 0 100 4" preserveAspectRatio="none" className={s.bar}>
                <rect x={(sp.start / total) * 100} y="0" width={Math.max(0.6, (sp.duration / total) * 100)} height="4" />
              </svg>
            </span>
            <span className={s.spanDur}><Duration ms={sp.duration} size="xs" tone={depth >= 2 ? 'primary' : 'secondary'} /></span>
            {sp.error && <span className={s.spanError}><Text size="xs" tone="bad">{sp.error}</Text></span>}
          </li>
        );
      })}
    </ol>
  );
}

/** The facets a span drawer lists first: the join keys, in the model's order. */
const FACETS = ['session.id', 'agent.id', 'turn.epoch', 'turn.step', 'node.id', 'bundle.revision', 'model.provider', 'llm.model', 'tool.name', 'message.kind'];

function SpanPeek({ view, turn: t, span: sp }: { view: SessionDiagnosticsView; turn: DiagTurn; span: DiagSpan }) {
  const facets = FACETS.filter((k) => k in sp.attributes);
  return (
    <>
      <DrawerHead
        kind="Span"
        title={sp.name}
        state={sp.status === 'error' ? <Status tone="bad" size="sm">Error</Status> : <Status tone="ok" size="sm">Ok</Status>}
        page={sp.step !== undefined ? { href: href(routes.step(view.head.app, view.head.id, sp.step)), label: `Open step ${sp.step}` } : undefined}
      />
      <DrawerBody>
        {(sp.subject || sp.error) && (
          <DrawerSection>
            {sp.subject && <Text as="p" tone="secondary">{sp.subject}</Text>}
            {sp.error && <Text as="p" size="sm" tone="bad">{sp.error}</Text>}
          </DrawerSection>
        )}
        <DrawerSection title="Facts">
          <DrawerFacts>
            <DrawerFact name="Turn"><Text size="sm">{t.actor} turn {t.epoch}</Text></DrawerFact>
            <DrawerFact name="Started"><Text size="sm" tnum>+<Duration ms={sp.start} size="sm" /> into the turn</Text></DrawerFact>
            <DrawerFact name="Duration"><Duration ms={sp.duration} /></DrawerFact>
            <DrawerFact name="Trace"><Text size="sm" mono>{t.traceId}</Text></DrawerFact>
            {facets.map((k) => <FactRow key={k} k={k} v={sp.attributes[k]!} />)}
          </DrawerFacts>
        </DrawerSection>
        <DrawerDocument label="Attributes" value={sp.attributes} />
        {view.exporter && (
          <DrawerSection>
            <a className={s.external} href={`${view.exporter.traceUrl}${t.traceId}`} target="_blank" rel="noreferrer">
              <Icon icon={External} size="sm" />Open in trace tool <Text size="xs" tone="tertiary">({view.exporter.name})</Text>
            </a>
          </DrawerSection>
        )}
      </DrawerBody>
    </>
  );
}

function FactRow({ k, v }: { k: string; v: string | number | boolean }) {
  return <DrawerFact name={<Text size="xs" mono tone="tertiary">{k}</Text>}><Text size="sm" mono>{String(v)}</Text></DrawerFact>;
}

/* Logs: the lines, filtered by level, actor and a search. */

const LEVELS: { value: LogLevel | 'all'; label: string }[] = [{ value: 'all', label: 'All' }, { value: 'info', label: 'Info+' }, { value: 'warn', label: 'Warn+' }, { value: 'error', label: 'Error' }];
const RANK: Record<LogLevel, number> = { debug: 0, info: 1, warn: 2, error: 3 };
const LEVEL_TONE: Record<LogLevel, TagTone> = { debug: 'neutral', info: 'neutral', warn: 'warn', error: 'bad' };

/** Whether a line passes the filters: at or above the level, from one of the actors (none chosen: any), matching the search. */
export function logMatches(l: DiagLog, f: { level: LogLevel | 'all'; actors: string[]; text: string }): boolean {
  if (f.level !== 'all' && RANK[l.level] < RANK[f.level]) return false;
  if (f.actors.length > 0 && !(l.actor && f.actors.includes(l.actor))) return false;
  const t = f.text.trim().toLowerCase();
  if (t && !`${l.msg} ${Object.entries(l.attrs).map(([k, v]) => `${k}=${v}`).join(' ')}`.toLowerCase().includes(t)) return false;
  return true;
}

function Logs({ view, full }: { view: SessionDiagnosticsView; full: boolean }) {
  const q = useQueryState();
  const rawLevel = q.get('level');
  const level = (LEVELS.some((l) => l.value === rawLevel) ? rawLevel : 'all') as LogLevel | 'all';
  const names = new Set(view.actors.map((a) => a.name));
  const actors = (q.get('actor') ?? '').split(',').filter((n) => names.has(n));
  const [text, setText] = useState(q.get('q') ?? '');
  const shown = view.logs.filter((l) => logMatches(l, { level, actors, text }));
  const toggle = (name: string) => {
    const next = actors.includes(name) ? actors.filter((n) => n !== name) : [...actors, name];
    q.set({ actor: next.length > 0 ? next.join(',') : null }, { replace: true });
  };
  return (
    <section className={s.panel} aria-label="Logs">
      <div className={s.filters} role="group" aria-label="Filters">
        <Segmented label="Level" size="sm" options={LEVELS} value={level} onChange={(v) => q.set({ level: v === 'all' ? null : v }, { replace: true })} />
        <div className={s.chips} role="group" aria-label="Actors">
          {view.actors.map((a) => (
            <button key={a.name} type="button" className={s.chip} aria-pressed={actors.includes(a.name)} onClick={() => toggle(a.name)}>
              <ActorName name={a.name} lane={a.lane} size="xs" />
            </button>
          ))}
        </div>
        <span className={s.search}>
          <TextInput size="sm" icon={Search} type="search" aria-label="Search the lines" placeholder="Filter log lines…" value={text} onChange={(e) => { setText(e.target.value); q.set({ q: e.target.value || null }, { replace: true }); }} />
        </span>
        <span className={s.shown}><Text size="xs" tone="tertiary" tnum>{shown.length} of {view.logs.length} lines</Text></span>
      </div>
      <div className={cn(s.rows, s.logRows, s.staticHead)} aria-hidden="true">
        <div className={s.columns}>
          <span className={s.wide}><Label>Time</Label></span>
          <Label>Level</Label>
          <span className={s.wide}><Label>Actor</Label></span>
          <Label>Event &amp; Attributes</Label>
          <span className={s.num}><Label>Step</Label></span>
        </div>
      </div>
      <FollowBox count={shown.length} kind="logs" full={full}>
        <ol className={cn(s.rows, s.logRows)} aria-label="Lines">
          {shown.length === 0 && <li className={s.empty}><Text tone="tertiary">no lines match the filters</Text></li>}
          {shown.map((l) => (
            <li key={l.id} className={s.row} data-level={l.level}>
              <span className={s.wide}><Time form="precise" at={l.at} now={view.asOf} size="xs" /></span>
              <span className={s.level}><Tag tone={LEVEL_TONE[l.level]}>{l.level}</Tag></span>
              <span className={s.wide}><Who view={view} name={l.actor} /></span>
              <span className={s.msg}>
                <Text size="sm" tone={l.level === 'error' ? 'bad' : 'primary'}>{l.msg}</Text>
                {Object.keys(l.attrs).length > 0 && <Text size="xs" mono tone="tertiary" truncate title={attrLine(l.attrs)}>{attrLine(l.attrs)}</Text>}
              </span>
              <span className={s.stepCol}>{l.step !== undefined ? <a className={s.step} href={href(routes.step(view.head.app, view.head.id, l.step))}>step {l.step}</a> : null}</span>
            </li>
          ))}
        </ol>
      </FollowBox>
    </section>
  );
}

/**
 * The lines' box: opened at its end, so the newest lines are above the fold,
 * and following new ones while the reader is at the end (the Ledger's tail).
 */
function FollowBox({ count, kind, full, children }: { count: number; kind: 'logs' | 'exchanges'; full: boolean; children: ReactNode }) {
  const box = useRef<HTMLDivElement>(null);
  const atEnd = useRef(true);
  useLayoutEffect(() => {
    const el = box.current;
    if (!full && el && atEnd.current) el.scrollTop = el.scrollHeight;
  }, [count, full]);
  const onScroll = () => {
    const el = box.current;
    if (el) atEnd.current = el.scrollHeight - el.scrollTop - el.clientHeight <= 8;
  };
  return <div className={cn(s.box, kind === 'exchanges' && s.exchangesBox, full && s.boxFull)} ref={box} onScroll={onScroll} data-scroll>{children}</div>;
}

const attrLine = (attrs: Record<string, string>) => Object.entries(attrs).map(([k, v]) => `${k}=${v}`).join(' ');

/* Exchanges: the model and HTTP calls, then the outbound deliveries. */

function Exchanges({ view, full }: { view: SessionDiagnosticsView; full: boolean }) {
  const q = useQueryState();
  return (
    <div className={s.exchangesStack}>
      <section className={s.panel} aria-label="Exchanges">
        <FollowBox count={view.exchanges.length} kind="exchanges" full={full}>
          <ol className={cn(s.rows, s.exchangeRows)}>
            <li className={s.columns} aria-hidden="true">
              <Label>Call</Label><span className={s.wide}><Label>Actor</Label></span><span className={s.wide}><Label>Tokens in · out</Label></span><Label>Latency</Label><span className={s.wide}><Label>Cost</Label></span><Label>Status</Label><span className={cn(s.wide, s.num)}><Label>Step</Label></span>
            </li>
            {view.exchanges.map((x) => (
              <li key={x.ref} className={cn(s.row, s.clickableRow)} data-exchange={x.ref} data-kind={x.kind} data-status={x.status} onClick={(e) => { if (!(e.target as HTMLElement).closest('a, button')) q.set({ [PEEK]: `exchange:${x.ref}` }); }}>
                <button type="button" className={s.callName} onClick={() => q.set({ [PEEK]: `exchange:${x.ref}` })}>
                  <Tag mono>{x.kind}</Tag>
                  {x.kind === 'model'
                    ? <><Text size="sm" mono>{x.model}</Text>{x.provider && <Text size="xs" tone="tertiary">via {x.provider}</Text>}</>
                    : <><Text size="xs" mono weight="medium">{x.method}</Text><Text size="sm" mono truncate title={x.url}>{hostPath(x.url)}</Text></>}
                </button>
                <span className={s.wide}><Who view={view} name={x.actor} /></span>
                <span className={s.wide}>{x.tokens ? <Text size="xs" tnum tone="secondary">{x.tokens.input.toLocaleString('en')} · {x.tokens.output.toLocaleString('en')}</Text> : <Text size="xs" tone="tertiary">—</Text>}</span>
                {x.latency !== undefined ? <Duration ms={x.latency} size="sm" /> : <Text size="xs" tone="tertiary">—</Text>}
                <span className={s.wide}>{x.cost > 0 ? <Money micros={x.cost} size="xs" /> : <Text size="xs" tone="tertiary">—</Text>}</span>
                <span className={s.status}>{x.status === undefined ? null : x.status === 'error' ? <Status tone="bad" size="sm">{x.code ? String(x.code) : 'Failed'}</Status> : <Status tone="ok" size="sm">{x.code ? String(x.code) : 'Ok'}</Status>}</span>
                <span className={cn(s.wide, s.stepCol)}><a className={s.step} href={href(routes.step(view.head.app, view.head.id, x.step))}>step {x.step}</a></span>
              </li>
            ))}
          </ol>
        </FollowBox>
      </section>
      <Deliveries view={view} />
    </div>
  );
}

const hostPath = (url?: string) => (url ?? '').replace(/^https?:\/\//, '');

function Deliveries({ view }: { view: SessionDiagnosticsView }): ReactNode {
  return (
    <section className={s.panel} aria-label="Outbound deliveries">
      <div className={s.panelHead}>
        <Label as="h2">Outbound deliveries</Label>
        <Text size="xs" tone="tertiary" tnum>{view.deliveries.length} {view.deliveries.length === 1 ? 'target' : 'targets'}</Text>
      </div>
      {view.deliveries.length === 0 ? <div className={s.panelBody}><Text as="p" size="sm" tone="tertiary">No outbound target pushes this session&apos;s outbox.</Text></div> : (
        <ul className={s.deliveries}>
          {view.deliveries.map((d) => (
            <li key={d.target} className={s.delivery}>
              <div className={s.deliveryMain}>
                <span className={s.who}><Text weight="medium">{d.target}</Text>{d.host && <Text size="xs" mono tone="tertiary">{d.host}</Text>}</span>
                <span className={s.deliveryStats}>
                  <Text size="sm" tnum tone="secondary">{d.entries !== undefined ? `${d.delivered} of ${d.entries}` : d.delivered} delivered · {d.attempts} attempts · </Text>
                  <Text size="sm" tnum tone={d.deadLetters > 0 ? 'bad' : 'secondary'}>{d.deadLetters} dead {d.deadLetters === 1 ? 'letter' : 'letters'}</Text>
                  {d.lastAt && <Text size="xs" tone="tertiary">· last <Time form="relative" at={d.lastAt} now={view.asOf} size="xs" /></Text>}
                </span>
              </div>
              {d.lastError && <Text as="p" size="xs" tone="tertiary">{d.lastError}</Text>}
            </li>
          ))}
        </ul>
      )}
    </section>
  );
}

function ExchangePeek({ view, x }: { view: SessionDiagnosticsView; x: DiagExchange }) {
  return (
    <>
      <DrawerHead
        kind={x.kind === 'model' ? 'Model call' : 'HTTP call'}
        title={x.kind === 'model' ? `Model call at step ${x.step}` : `HTTP call at step ${x.step}`}
        state={x.status === undefined ? undefined : x.status === 'error' ? <Status tone="bad" size="sm">Failed</Status> : <Status tone="ok" size="sm">Ok</Status>}
        page={{ href: href(routes.step(view.head.app, view.head.id, x.step)), label: `Open step ${x.step}` }}
      />
      <DrawerBody>
        <DrawerSection>
          <Text as="p" mono weight="medium">{x.kind === 'model' ? x.model : `${x.method} ${hostPath(x.url)}`}</Text>
          {x.error && <Text as="p" size="sm" tone="bad">{x.error}</Text>}
        </DrawerSection>
        <DrawerSection title="Facts">
          <DrawerFacts>
            <DrawerFact name="Actor"><Who view={view} name={x.actor} /></DrawerFact>
            <DrawerFact name="When"><Time form="precise" at={x.at} now={view.asOf} /></DrawerFact>
            {x.latency !== undefined && <DrawerFact name="Latency"><Duration ms={x.latency} /></DrawerFact>}
            {x.provider && <DrawerFact name="Provider"><Text size="sm">{x.provider}{x.purpose ? ` · ${x.purpose}` : ''}</Text></DrawerFact>}
            {x.tokens && <DrawerFact name="Tokens"><Text size="sm" tnum>{x.tokens.input.toLocaleString('en')} in · {x.tokens.output.toLocaleString('en')} out</Text></DrawerFact>}
            {x.cost > 0 && <DrawerFact name="Cost"><Money micros={x.cost} /></DrawerFact>}
            {x.code !== undefined && <DrawerFact name="Status"><Text size="sm" tnum>{x.code}</Text></DrawerFact>}
            <DrawerFact name="Ref"><Text size="sm" mono>{x.ref}</Text></DrawerFact>
          </DrawerFacts>
          {x.redacted && x.redacted.length > 0 && (
            <Text as="p" size="xs" tone="tertiary">Redacted on every read: {x.redacted.join(', ')} (a credential is stored as its reference or not at all).</Text>
          )}
        </DrawerSection>
        {x.request !== undefined && <DrawerDocument label="Request" value={x.request} />}
        {x.response !== undefined ? <DrawerDocument label="Response" value={x.response} /> : x.request !== undefined && <DrawerSection title="Response"><Text as="p" size="sm" tone="tertiary">no response recorded</Text></DrawerSection>}
      </DrawerBody>
    </>
  );
}
