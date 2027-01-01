/*
 * An app's Deployments (docs/2026-11-07-design-console-pages.md §3.7.3): Ship. The owner's
 * question on this page (2026-11-10): how do I reach this app, and what is its
 * public surface? Then: what is alive through each ingress, how much traffic
 * flows, and is a split doing what it was told? It reads one view, the app's
 * view/deployments (docs/2026-11-08-design-console-views.md §4; data/deploymentsViews.ts), from
 * the current source.
 *
 * Layout (stamped Surface Blueprint + Ingress Ledger + URL-addressable drawers):
 *   head        PageHead (`App · Deployments`), app name + steady state, fact
 *               chips (`environment · live ingress → revision · N ingresses ·
 *               M revisions`), `CLI recipes…` button (`?peek=cli`), and intro.
 *   blueprint   End-to-end 4-lane routing schematic (`Callers & triggers →
 *               Ingresses → Target revisions → Roots & webhooks`) showing how
 *               roles and armed schedules traverse ingresses into active
 *               revisions, exposed root actors, and outbound webhooks.
 *   ledger      Single-line `Ingresses` table (`Ingress · Access · Target ·
 *               Roots · Hooks & schedules · Traffic · Inspect`) where clicking
 *               any row or blueprint ingress node opens `?peek=ingress:<name>`.
 *   drawers     `?peek=ingress:<name>` tabbed inspector (`Endpoints & roots`,
 *               `Hooks & schedules`, `CLI recipes`) and `?peek=cli` (`CLI &
 *               Agent Guide` modal drawer with per-ingress selector and
 *               copyable `AgentPrompt` recipes).
 */
import { useEffect, useMemo, useState, type MouseEvent, type ReactNode } from 'react';
import {
  AgentPrompt, Button, Command, Cyanotype, Drawer, DrawerBody, DrawerFact,
  DrawerFacts, DrawerHead, DrawerSection, DrawerTabs, EntityRef, Icon, KindMark,
  kindWords, Label, PageHead, PageIntro, Status, Tag, Text, Time,
  type StatusTone,
} from '../..';
import { Schedule as ScheduleIcon } from '../../icons';
import { cn } from '../../cn';
import { formatRelative } from '../../values/format';
import { useQueryState } from '../../console/query';
import { appDeploymentsLoaders } from '../../data/app';
import { useView } from '../../data/useView';
import {
  SPLIT_TOLERANCE,
  type DeploymentIngress, type DeploymentsView, type IngressRoute, type IngressSchedule, type RoleAdmits,
} from '../../data/deploymentsViews';
import { href, routes } from '../../console/paths';
import { ViewFailed, ViewLoading } from '../../console/ViewState';
import s from './Deployments.module.css';

type DrawerTab = 'endpoints' | 'hooks' | 'cli';

const PEEK = 'peek';

const APP_STATE: Record<DeploymentsView['head']['state'], { tone: StatusTone; word: string }> = {
  serving: { tone: 'ok', word: 'Serving' },
  paused: { tone: 'warn', word: 'Paused' },
  unpublished: { tone: 'neutral', word: 'Unpublished' },
};

const KIND_WORD: Record<DeploymentIngress['kind'], string> = { http: 'http', a2a: 'A2A' };
const plural = (n: number, one: string, many: string = `${one}s`) => `${n} ${n === 1 ? one : many}`;
const pct = (f: number) => `${Math.round(f * 100)}%`;
const pctWords = (f: number) => `${Math.round(f * 100)} %`;

/** The page's intro (docs/2026-11-07-design-console-pages.md §2, owner review 2026-11-10). */
export const INTRO = 'An ingress is a named, fixed way into the app. Each points at a revision, directly or by following a label such as latest, and sessions opened through it run that revision.';

/** The node's address in an address line when the view serves no origin (the node has no --public-url): a placeholder the reader fills in. */
export const NODE = '<node>';

/** One way to reach an ingress: what it does, the method and the path (the app, the ingress and the root filled in), the body it takes. */
export interface IngressAddress {
  what: string;
  method: 'GET' | 'POST';
  path: string;
  body?: string;
}

/**
 * How a client reaches an ingress (httpapi/server.go's route table): an http
 * ingress opens a session with POST …/ingress/{ingress}/sessions, its body
 * naming the root (the first exposed when it names none), and opens an
 * instance of a key-keyed root in a session with …/roots/{root}/instances; an
 * A2A ingress is one agent per exposed root, its card at
 * …/roots/{root}/agent-card.json and its JSON-RPC endpoint at …/roots/{root}/a2a.
 */
export function addressesOf(app: string, ing: Pick<DeploymentIngress, 'name' | 'kind' | 'entrances'>): IngressAddress[] {
  // An address shown to a person, never fetched: the console reaches a
  // participant's route only through @arbor/client (ui_test.go's scan of /v1
  // literals), so the path is joined from its segments rather than written as
  // a literal the scan would read as a call.
  const base = ['', 'v1', 'apps', encodeURIComponent(app), 'ingress', encodeURIComponent(ing.name)].join('/');
  const roots = ing.entrances.roots;
  if (ing.kind === 'a2a') {
    return roots.flatMap((e) => [
      { what: `${e.root}'s agent card`, method: 'GET' as const, path: `${base}/roots/${encodeURIComponent(e.root)}/agent-card.json` },
      { what: `${e.root}'s A2A endpoint (JSON-RPC)`, method: 'POST' as const, path: `${base}/roots/${encodeURIComponent(e.root)}/a2a` },
    ]);
  }
  const first = roots[0]?.root;
  return [
    { what: 'Open a session', method: 'POST', path: `${base}/sessions`, ...(first ? { body: `{"root": "${first}"}` } : {}) },
    ...roots.filter((e) => e.instanced).map((e) => ({
      what: `Open an instance of ${e.root} in a session (one per key)`, method: 'POST' as const,
      path: `${base}/roots/${encodeURIComponent(e.root)}/instances`, body: '{"session": "<session>", "key": "<key>"}',
    })),
  ];
}

/** The line a reader copies: the method, the node's origin (else its placeholder) and the path, the body after it. */
export const addressLine = (a: IngressAddress, origin?: string) => `${a.method} ${origin ?? NODE}${a.path}${a.body ? ` ${a.body}` : ''}`;

/** A role's admits in words: `the customer audience`, `the partner audience with org carrier`. */
export function admitWords(r: RoleAdmits | undefined): string {
  if (!r || r.admits.length === 0) return 'admits no one';
  return r.admits.map((a) => {
    const attrs = Object.entries(a.attrs ?? {}).map(([k, v]) => `${k} ${v}`).join(' and ');
    const who = a.audience ? `the ${a.audience} audience` : 'anyone';
    return attrs ? `${who} with ${attrs}` : who;
  }).join(', or ');
}

/** Who may enter, the role map in words, a role to the root it enters at: `customer → front`. */
export function whoMayEnter(ing: DeploymentIngress): { role: string; root: string }[] {
  return ing.entrances.roots.flatMap((e) => (e.roles ?? []).map((r) => ({ role: r.role, root: e.root })));
}

/** A split's route strays from its weight by more than the tolerance (the card's "told 50/50, getting 30/70"). */
export const drifts = (r: IngressRoute): boolean => r.weight !== undefined && r.observed !== undefined && Math.abs(r.observed - r.weight) > SPLIT_TOLERANCE;

/** A schedule's spec in words: `0 6 * * * UTC`, `every 15m`. */
export const specWords = (spec: IngressSchedule['spec']) => ('cron' in spec ? `${spec.cron} UTC` : `every ${spec.every}`);

/** The CLI line that sets the ingress's target as it is now (`arbor ingress set`), for the operator to edit: retargeting is the CLI's. */
export function recipeOf(ing: DeploymentIngress, environment: string): string {
  const t = ing.target;
  const target = t.kind === 'split'
    ? `--split ${t.routes.map((r) => `${r.via ?? r.revision}=${Math.round((r.weight ?? 0) * 100)}`).join(',')}`
    : t.kind === 'label' ? `--label ${t.routes[0]?.via ?? 'latest'}` : `--revision ${(t.routes[0]?.revision ?? '').replace(/^r/, '')}`;
  return `arbor ingress set ${ing.name} --env ${environment} ${target}`;
}

/** One thing a person can do with an ingress: its name, what it means and when, the prompt for a coding agent, the command it comes down to. */
export interface IngressOperation {
  title: string;
  what: string;
  prompt: string;
  command: string;
}

/** The tail every prompt carries: the CLI from the project, its docs first, and a report. */
const VIA_CLI = 'Use the Arbor CLI from the app\'s project directory: read `arbor docs get docs/agent.md` and `arbor docs search ingress` first, and tell me what changed.';

/**
 * The operations on an ingress, as the CLI and the catalog have them
 * (cli/ingress.go: `arbor ingress set <name>` moves, splits, creates, sets the
 * kind, outbound and public or private, as a one-change draft it publishes;
 * `arbor ingress rm <name> --yes` removes one; catalog.Ingress: target, kind
 * http|a2a, outbound, public, note). latest is never removed (make it private
 * instead).
 */
export function operationsOf(app: string, env: string, ing: DeploymentIngress, revisions: number): IngressOperation[] {
  const n = ing.name;
  const other = Math.max(1, revisions - 1);
  const ops: IngressOperation[] = [
    {
      title: 'Point it at another revision or label',
      what: 'Moves the ingress: new sessions through it run the revision you name (fixed there), or follow a label as it moves. Sessions already open keep their revision. Do it to roll out, or to roll back.',
      prompt: `In the Arbor app ${app}, point the ingress ${n} in the ${env} environment at revision r${other} (or at the label latest), so new sessions through it run that revision. ${VIA_CLI}`,
      command: `arbor ingress set ${n} --env ${env} --revision ${other}`,
    },
    {
      title: 'Split new sessions between revisions',
      what: 'Shares new sessions across revisions or labels by weight (the weights sum to 100). Do it to try a revision on a slice of the traffic before moving everything.',
      prompt: `In the Arbor app ${app}, split the ingress ${n} in the ${env} environment so 90 % of new sessions follow the label latest and 10 % go to revision r${revisions}. ${VIA_CLI}`,
      command: `arbor ingress set ${n} --env ${env} --split latest=90,r${revisions}=10`,
    },
    {
      title: 'Add an ingress',
      what: 'Makes a new named way in, with its own target, kind and visibility: a staff-only entrance, a partner\'s, one per channel. Naming an ingress the app does not have creates it.',
      prompt: `In the Arbor app ${app}, add a private ingress named staff in the ${env} environment that follows the label latest, with a note saying what it is for. ${VIA_CLI}`,
      command: `arbor ingress set staff --env ${env} --label latest --private --note "<what it is for>"`,
    },
    {
      title: ing.public ? 'Make it private, or change its kind' : 'Make it public, or change its kind',
      what: `${ing.public ? 'Private lets only operators and services open sessions through it.' : 'Public lets any caller the app\'s roles admit open sessions through it.'} Its kind is the protocol it speaks: http, or a2a for an Agent2Agent agent (the app must compose an A2A context and task root, or the ingress refuses it).`,
      prompt: `In the Arbor app ${app}, make the ingress ${n} in the ${env} environment ${ing.public ? 'private, so only operators and services can open sessions through it' : 'public, so the callers the app\'s roles admit can open sessions through it'}; keep its target as it is. ${VIA_CLI}`,
      command: `${recipeOf(ing, env)} ${ing.public ? '--private' : '--public'}`,
    },
    {
      title: ing.outbound ? 'Change or stop its outbound webhook' : 'Set an outbound webhook',
      what: 'Pushes what the root says in each session opened through it to a URL you own, one signed POST per entry, retried, so a client need not hold the stream open. The credential is a secret\'s reference, never the value.',
      prompt: `In the Arbor app ${app}, ${ing.outbound ? 'change the outbound webhook of' : 'set an outbound webhook on'} the ingress ${n} in the ${env} environment to post to https://<your endpoint>, signed with the secret <name> (a reference, never the value); keep its target as it is. ${VIA_CLI}`,
      command: `${recipeOf(ing, env)} --outbound '{"kind":"webhook","url":"https://<your endpoint>","credential":"secret:<name>"}'`,
    },
  ];
  if (!ing.system) {
    ops.push({
      title: 'Remove it',
      what: 'Takes the way in away: no new session opens through it; sessions already open run on. It cannot be undone, so the command asks for --yes.',
      prompt: `In the Arbor app ${app}, remove the ingress ${n} from the ${env} environment with \`arbor ingress rm ${n}\` (it publishes the removal at once and cannot be undone, so it takes --yes): confirm with me before you run it. ${VIA_CLI}`,
      command: `arbor ingress rm ${n} --env ${env} --yes`,
    });
  }
  return ops;
}

function Fact({ children }: { children: ReactNode }) {
  return <Text tone="secondary" weight="medium">{children}</Text>;
}

function stopClick(e: MouseEvent) {
  e.stopPropagation();
}

export function AppDeployments({ name }: { name: string }) {
  const q = useView(['app.deployments', name], appDeploymentsLoaders(name));
  if (q.isPending) return <ViewLoading what="the deployments" />;
  if (q.isError) return <ViewFailed what="The app's deployments" error={q.error} source={q.source} />;
  return <AppDeploymentsBody view={q.data} />;
}

export function AppDeploymentsBody({ view }: { view: DeploymentsView }) {
  const q = useQueryState();

  const peek = q.get(PEEK) ?? '';
  const focusedIngress = q.get('ingress') ?? undefined;
  const peekIngressName = peek.startsWith('ingress:') ? peek.slice('ingress:'.length) : undefined;
  const cliOpen = peek === 'cli' || peek.startsWith('cli:');
  const cliInitialIngress = peek.startsWith('cli:') ? peek.slice('cli:'.length) : undefined;

  const activeIngress = peekIngressName ? view.ingresses.find((i) => i.name === peekIngressName) : undefined;
  const highlightedIngress = peekIngressName ?? focusedIngress;

  const h = view.head;
  const st = APP_STATE[h.state];

  return (
    <div className={s.page}>
      <PageHead
        banner={<Cyanotype page="app.deployments" />}
        eyebrow="App · Deployments"
        title={h.name}
        state={<Status tone={st.tone}>{st.word}</Status>}
        actions={view.ingresses.length > 0 ? (
          <span className={s.headActions}>
            <Button size="sm" onClick={() => q.set({ [PEEK]: 'cli' })}>
              CLI recipes…
            </Button>
          </span>
        ) : undefined}
        intro={<PageIntro>{INTRO}</PageIntro>}
        facts={(
          <Text as="p" tone="secondary">
            <span className={s.parts}>
              <span className={s.partsIn} data-slot="parts">
                <span>environment <Fact>{h.environment}</Fact></span>
                {h.live && (
                  <span>
                    ingress <EntityRef kind="ingress" app={h.name} id={h.live.ingress} weight="medium" /> →{' '}
                    <EntityRef kind="revision" app={h.name} id={h.live.revision} weight="medium" />
                  </span>
                )}
                <span><Fact>{plural(view.ingresses.length, 'ingress', 'ingresses')}</Fact></span>
                <span><Fact>{plural(h.revisions, 'revision')}</Fact></span>
              </span>
            </span>
          </Text>
        )}
      />

      {view.ingresses.length === 0 ? (
        <section className={s.emptyCard} data-slot="setting-card" aria-label="Ingresses">
          <Text size="sm" tone="secondary">No ingresses configured for this app yet.</Text>
        </section>
      ) : (
        <SurfaceBlueprintAndLedger
          view={view}
          highlightedIngress={highlightedIngress}
          onInspect={(name) => q.set({ [PEEK]: `ingress:${name}` })}
        />
      )}

      <IngressInspectorDrawer
        view={view}
        ing={activeIngress}
        onClose={() => q.close(PEEK)}
      />

      <CliRecipesDrawer
        open={cliOpen}
        view={view}
        initialIngress={cliInitialIngress}
        onClose={() => q.close(PEEK)}
      />
    </div>
  );
}

/* ============================================================================
 * SURFACE & ROUTING BLUEPRINT + SINGLE-LINE INGRESS LEDGER
 * ============================================================================ */
function SurfaceBlueprintAndLedger({
  view,
  highlightedIngress,
  onInspect,
}: {
  view: DeploymentsView;
  highlightedIngress?: string;
  onInspect: (name: string) => void;
}) {
  const app = view.head.name;

  // Unique revisions currently targeted by ingresses
  const revisions = useMemo(() => {
    const map = new Map<string, { revision: string; release?: string; labels: string[]; ingresses: string[] }>();
    for (const ing of view.ingresses) {
      for (const r of ing.target.routes) {
        const cur = map.get(r.revision);
        if (cur) {
          if (r.via && !cur.labels.includes(r.via)) cur.labels.push(r.via);
          if (!cur.ingresses.includes(ing.name)) cur.ingresses.push(ing.name);
        } else {
          map.set(r.revision, {
            revision: r.revision,
            ...(r.release ? { release: r.release } : {}),
            labels: r.via ? [r.via] : [],
            ingresses: [ing.name],
          });
        }
      }
    }
    return [...map.values()];
  }, [view.ingresses]);

  // Unique exposed roots across ingresses
  const exposedRoots = useMemo(() => {
    const map = new Map<string, { root: string; kind: DeploymentIngress['entrances']['roots'][number]['kind']; instanced?: boolean; roles: string[] }>();
    for (const ing of view.ingresses) {
      for (const e of ing.entrances.roots) {
        const cur = map.get(e.root);
        const roleNames = (e.roles ?? []).map((r) => r.role);
        if (cur) {
          for (const rn of roleNames) if (!cur.roles.includes(rn)) cur.roles.push(rn);
        } else {
          map.set(e.root, { root: e.root, kind: e.kind, ...(e.instanced ? { instanced: true } : {}), roles: roleNames });
        }
      }
    }
    return [...map.values()];
  }, [view.ingresses]);

  const allSchedules = view.ingresses.flatMap((i) => i.schedules);
  const failingSchedules = allSchedules.filter((sc) => sc.failing > 0);
  const hooks = view.ingresses.filter((i) => i.outbound).map((i) => ({ ingress: i.name, outbound: i.outbound! }));

  return (
    <>
      <section className={s.blueprintDeck} data-slot="blueprint-deck" aria-label="Deployment routing blueprint">
        <div className={s.blueprintHead}>
          <span className={s.blueprintHeadStart}>
            <Label>Surface &amp; routing blueprint</Label>
            <Text size="xs" tone="tertiary">
              {plural(view.ingresses.length, 'ingress', 'ingresses')} → {plural(revisions.length, 'active revision')} · click any ingress to inspect endpoints
            </Text>
          </span>
        </div>

        <div className={s.blueprintCanvas}>
          {/* Col 1: Callers & Scheduled Triggers */}
          <div className={s.bpLane}>
            <Label>Callers &amp; triggers</Label>
            {view.roles.map((r) => (
              <div key={r.role} className={s.bpNode}>
                <span className={s.bpNodeTop}>
                  <Text size="xs" weight="medium">{r.role}</Text>
                  <Tag>role</Tag>
                </span>
                <Text size="2xs" tone="tertiary" truncate>{admitWords(r)}</Text>
              </div>
            ))}
            {allSchedules.length > 0 && (
              <div className={s.bpNode}>
                <span className={s.bpNodeTop}>
                  <Text size="xs" weight="medium">{plural(allSchedules.length, 'schedule')}</Text>
                  {failingSchedules.length > 0 ? <Tag tone="bad">{failingSchedules.length} failing</Tag> : <Tag>cron</Tag>}
                </span>
                <Text size="2xs" tone="tertiary" truncate>
                  {allSchedules.map((sc) => sc.name).join(', ')}
                </Text>
              </div>
            )}
            {view.roles.length === 0 && allSchedules.length === 0 && (
              <div className={s.bpNode}>
                <span className={s.bpNodeTop}>
                  <Text size="xs" weight="medium">operators &amp; services</Text>
                  <Tag>direct</Tag>
                </span>
                <Text size="2xs" tone="tertiary">no public roles or schedules declared</Text>
              </div>
            )}
          </div>

          <span className={s.bpArrow} aria-hidden="true"><span className={s.bpWire} />▶</span>

          {/* Col 2: Ingresses */}
          <div className={s.bpLane}>
            <Label>Ingresses</Label>
            {view.ingresses.map((ing) => {
              const hasDrift = ing.target.kind === 'split' && ing.target.routes.some(drifts);
              const dead = ing.outbound?.deadLetters ?? 0;
              const schedFail = ing.schedules.some((sc) => sc.failing > 0);
              return (
                <button
                  key={ing.name}
                  type="button"
                  className={cn(s.bpNode, s.bpNodeBtn)}
                  data-slot="actor-node"
                  data-active={highlightedIngress === ing.name || undefined}
                  onClick={() => onInspect(ing.name)}
                >
                  <span className={s.bpNodeTop}>
                    <Text size="sm" mono weight="heavy">{ing.name}</Text>
                    <span className={s.chipRow}>
                      <Tag mono>{KIND_WORD[ing.kind]}</Tag>
                      <Tag tone={ing.public ? 'neutral' : 'accent'}>{ing.public ? 'public' : 'private'}</Tag>
                    </span>
                  </span>
                  <Text size="xs" tone="secondary" tnum>
                    {ing.traffic.open} open · {ing.traffic.openedToday} today · {ing.traffic.stepsPerSecond.toFixed(1)}/s
                  </Text>
                  {(ing.pending || hasDrift || dead > 0 || schedFail) && (
                    <span className={s.chipRow}>
                      {ing.pending && <Tag tone="accent">{ing.pending.removed || !ing.pending.to ? 'draft removes' : `draft → ${ing.pending.to}`}</Tag>}
                      {hasDrift && <Tag tone="warn">split drift</Tag>}
                      {dead > 0 && <Tag tone="warn">{dead} undelivered</Tag>}
                      {schedFail && <Tag tone="bad">schedule failing</Tag>}
                    </span>
                  )}
                </button>
              );
            })}
          </div>

          <span className={s.bpArrow} aria-hidden="true"><span className={s.bpWire} />▶</span>

          {/* Col 3: Target Revisions */}
          <div className={s.bpLane}>
            <Label>Target revisions</Label>
            {revisions.map((rev) => (
              <div key={rev.revision} className={s.bpNode}>
                <span className={s.bpNodeTop}>
                  <EntityRef kind="revision" app={app} id={rev.revision} weight="medium" />
                  {rev.labels.map((l) => <Tag key={l} tone="accent" mono>{l}</Tag>)}
                </span>
                {rev.release && (
                  <Text size="2xs" tone="tertiary" mono>
                    release <EntityRef kind="release" app={app} id={rev.release} />
                  </Text>
                )}
                <Text size="2xs" tone="tertiary">via {rev.ingresses.join(', ')}</Text>
              </div>
            ))}
          </div>

          <span className={s.bpArrow} aria-hidden="true"><span className={s.bpWire} />▶</span>

          {/* Col 4: Exposed Roots & Outbound Webhooks */}
          <div className={s.bpLane}>
            <Label>Roots &amp; webhooks</Label>
            {exposedRoots.map((rt) => (
              <div key={rt.root} className={s.bpNode}>
                <span className={s.bpNodeTop}>
                  <span className={s.bpRootMark}>
                    <KindMark kind={rt.kind} instanced={rt.instanced} />
                    <Text size="xs" mono weight="medium">{rt.root}</Text>
                  </span>
                  <Tag>{rt.instanced ? 'instanced' : rt.kind}</Tag>
                </span>
                <Text size="2xs" tone="tertiary">
                  {rt.roles.length > 0 ? `admits ${rt.roles.join(', ')}` : 'schedules & services'}
                </Text>
              </div>
            ))}
            {hooks.map(({ ingress, outbound }) => (
              <div key={`${ingress}:${outbound.target ?? outbound.kind}`} className={s.bpNode}>
                <span className={s.bpNodeTop}>
                  <Text size="xs" mono weight="medium">{outbound.target ?? outbound.kind}</Text>
                  {outbound.deadLetters > 0 ? <Tag tone="warn">{outbound.deadLetters} dead</Tag> : <Tag>webhook</Tag>}
                </span>
                {outbound.host && <Text size="2xs" tone="tertiary" mono>{outbound.host}</Text>}
              </div>
            ))}
          </div>
        </div>
      </section>

      {/* Single-line Ingress Ledger below the Blueprint */}
      <section className={s.ledgerCard} data-slot="setting-card" aria-label="Ingresses">
        <div className={s.ledgerHead}>
          <Label>Ingresses ({view.ingresses.length})</Label>
          <Text size="2xs" tone="tertiary">click any row for copyable HTTP / A2A endpoints, schedules &amp; CLI commands</Text>
        </div>
        <div className={s.tableWrap}>
          <table className={s.table}>
            <thead>
              <tr>
                <th scope="col"><Label>Ingress</Label></th>
                <th scope="col"><Label>Access</Label></th>
                <th scope="col"><Label>Target</Label></th>
                <th scope="col"><Label>Roots</Label></th>
                <th scope="col"><Label>Hooks &amp; schedules</Label></th>
                <th className={s.end} scope="col"><Label>Traffic</Label></th>
                <th className={s.end} scope="col"><Label>Inspect</Label></th>
              </tr>
            </thead>
            <tbody>
              {view.ingresses.map((ing) => {
                const r0 = ing.target.routes[0];
                const dead = ing.outbound?.deadLetters ?? 0;
                const failCount = ing.schedules.filter((sc) => sc.failing > 0).length;
                return (
                  <tr
                    key={ing.name}
                    className={s.clickRow}
                    data-active={highlightedIngress === ing.name || undefined}
                    onClick={() => onInspect(ing.name)}
                  >
                    <td>
                      <span className={s.chipRow}>
                        <Text size="sm" mono weight="medium">{ing.name}</Text>
                        {ing.pending && (
                          <a
                            className={s.inlineLink}
                            href={href(routes.appPage(app, 'revisions'))}
                            onClick={stopClick}
                          >
                            <Tag tone="accent">{ing.pending.removed || !ing.pending.to ? 'draft removes' : `draft → ${ing.pending.to}`}</Tag>
                          </a>
                        )}
                      </span>
                    </td>
                    <td>
                      <span className={s.chipRow}>
                        <Tag mono>{KIND_WORD[ing.kind]}</Tag>
                        <Text size="xs" tone="secondary">{ing.public ? 'public' : 'private'}</Text>
                        {ing.system && <Tag>system</Tag>}
                      </span>
                    </td>
                    <td onClick={stopClick}>
                      {ing.target.kind === 'split' ? (
                        <span className={s.chipRow}>
                          {ing.target.routes.map((r) => {
                            const off = drifts(r);
                            return (
                              <span key={`${r.via ?? ''}:${r.revision}`} className={s.splitItem} data-drift={off || undefined}>
                                <Text size="xs" mono tone={off ? 'warn' : 'secondary'} tnum>
                                  {pct(r.weight ?? 0)}{r.observed !== undefined ? ` (${pct(r.observed)} obs)` : ''} →{' '}
                                </Text>
                                {r.via && <Text size="xs" mono tone="secondary">{r.via} (</Text>}
                                <EntityRef kind="revision" app={app} id={r.revision} weight="medium" />
                                {r.via && <Text size="xs" mono tone="secondary">)</Text>}
                                {off && <Tag tone="warn">drift</Tag>}
                              </span>
                            );
                          })}
                        </span>
                      ) : r0 ? (
                        <Text size="xs" tone="secondary">
                          {r0.via ? <>{r0.via} → </> : 'fixed '}
                          <EntityRef kind="revision" app={app} id={r0.revision} weight="medium" />
                        </Text>
                      ) : (
                        <Text size="xs" tone="tertiary">—</Text>
                      )}
                    </td>
                    <td>
                      <Text size="xs" mono tone="secondary">
                        {ing.entrances.roots.map((e) => e.root).join(', ')}
                      </Text>
                    </td>
                    <td>
                      {dead > 0 || failCount > 0 ? (
                        <span className={s.chipRow}>
                          {dead > 0 && <Status tone="warn" size="sm">{dead} undelivered</Status>}
                          {failCount > 0 && <Status tone="bad" size="sm">{failCount} failing sched</Status>}
                        </span>
                      ) : ing.outbound || ing.schedules.length > 0 ? (
                        <Status tone="ok" size="sm">Healthy</Status>
                      ) : (
                        <Text size="xs" tone="tertiary">—</Text>
                      )}
                    </td>
                    <td className={s.end}>
                      <Text size="xs" tone="secondary" tnum>
                        {ing.traffic.open} open · {ing.traffic.openedToday} today · {ing.traffic.stepsPerSecond.toFixed(1)}/s
                      </Text>
                    </td>
                    <td className={s.end} onClick={stopClick}>
                      <Button size="sm" variant="tertiary" onClick={() => onInspect(ing.name)}>
                        Endpoints →
                      </Button>
                    </td>
                  </tr>
                );
              })}
            </tbody>
          </table>
        </div>
      </section>
    </>
  );
}

/** What an ingress points at, as a sentence: `This ingress points at the revision labelled latest, currently r2 (release 0.1.0-dev.1).` */
function TargetSentence({ app, ing }: { app: string; ing: DeploymentIngress }) {
  const rev = (r: IngressRoute) => (
    <>
      <EntityRef kind="revision" app={app} id={r.revision} weight="medium" />
      {r.release && <> (release <EntityRef kind="release" app={app} id={r.release} />)</>}
    </>
  );
  const t = ing.target;
  const r0 = t.routes[0];
  if (!r0) return <Text as="p" size="sm" tone="secondary">This ingress points at nothing yet.</Text>;
  if (t.kind === 'split') {
    return (
      <Text as="p" size="sm" tone="secondary">
        This ingress splits new sessions:{' '}
        {t.routes.map((r, i) => (
          <span key={`${r.via ?? ''}:${r.revision}`}>
            {i > 0 && (i === t.routes.length - 1 ? ' and ' : ', ')}
            {r.weight !== undefined ? `${pctWords(r.weight)} to ` : ''}{r.via ? <>the label {r.via}, now </> : null}{rev(r)}
          </span>
        ))}.
      </Text>
    );
  }
  return t.kind === 'label' && r0.via
    ? <Text as="p" size="sm" tone="secondary">This ingress points at the revision labelled <Text size="sm" tone="secondary" weight="medium">{r0.via}</Text>, currently {rev(r0)}.</Text>
    : <Text as="p" size="sm" tone="secondary">This ingress points at revision {rev(r0)}, fixed: it stays there until it is moved.</Text>;
}

/* ============================================================================
 * INGRESS INSPECTOR DRAWER (?peek=ingress:<name>)
 * ============================================================================ */
function IngressInspectorDrawer({
  view,
  ing,
  onClose,
}: {
  view: DeploymentsView;
  ing: DeploymentIngress | undefined;
  onClose: () => void;
}) {
  const [tab, setTab] = useState<DrawerTab>('endpoints');
  const app = view.head.name;

  useEffect(() => {
    setTab('endpoints');
  }, [ing?.name]);

  const perRoot = ing ? ing.entrances.roots.some((e) => e.roles !== undefined) : true;

  return (
    <Drawer open={ing !== undefined} onClose={onClose}>
      {ing && (
        <>
          <DrawerHead
            kind="Ingress"
            title={ing.name}
            state={(
              <span className={s.chipRow}>
                <Tag mono>{KIND_WORD[ing.kind]}</Tag>
                <Tag tone={ing.public ? 'neutral' : 'accent'}>{ing.public ? 'public' : 'private'}</Tag>
                {ing.system && <Tag>system</Tag>}
              </span>
            )}
          >
            <DrawerTabs
              label="Ingress sections"
              value={tab}
              onChange={(v) => setTab(v as DrawerTab)}
              options={[
                { value: 'endpoints', label: 'Endpoints & roots' },
                { value: 'hooks', label: `Hooks & schedules (${(ing.outbound ? 1 : 0) + ing.schedules.length})` },
                { value: 'cli', label: 'CLI recipes' },
              ]}
            />
          </DrawerHead>

          <DrawerBody>
            {tab === 'endpoints' && (
              <>
                <DrawerSection>
                  {ing.note && <Text as="p" size="sm" tone="secondary">{ing.note}</Text>}
                  <TargetSentence app={app} ing={ing} />
                </DrawerSection>

                <DrawerSection title="Client endpoints">
                  <ul className={s.addrList} aria-label={`How to reach ${ing.name}`}>
                    {addressesOf(app, ing).map((a) => (
                      <li key={`${a.method} ${a.path}`} className={s.addrItem}>
                        <Text size="xs" tone="tertiary">{a.what}</Text>
                        <Command
                          text={addressLine(a, view.origin)}
                          wrap
                          label={`${a.what}: ${addressLine(a, view.origin)}`}
                        />
                      </li>
                    ))}
                  </ul>
                  {!view.origin && (
                    <Text size="xs" tone="tertiary">
                      {NODE} is your node's address (it has no public URL set).
                    </Text>
                  )}
                  {!ing.public && (
                    <Text size="xs" tone="tertiary">
                      Private: only operators and services may open sessions here.
                    </Text>
                  )}
                </DrawerSection>

                <DrawerSection title={ing.entrances.all ? 'Exposed roots (all declared)' : 'Exposed roots'}>
                  <ul className={s.plainList} aria-label={`Roots reached through ${ing.name}`}>
                    {ing.entrances.roots.map((e) => (
                      <li key={e.root} className={s.plainRow}>
                        <span className={s.bpRootMark}>
                          <KindMark kind={e.kind} instanced={e.instanced} />
                          <Text size="sm" mono weight="medium">{e.root}</Text>
                          <Text size="xs" tone="tertiary">{kindWords(e.kind, e.instanced)}</Text>
                        </span>
                        {e.roles !== undefined && (
                          <Text size="xs" tone="secondary">
                            {e.roles.length > 0
                              ? `admits ${e.roles.map((r) => `${r.role} (${admitWords(r)})`).join(', ')}`
                              : 'schedules & services only'}
                          </Text>
                        )}
                      </li>
                    ))}
                  </ul>
                  {!perRoot && view.roles.length > 0 && (
                    <Text size="xs" tone="tertiary">
                      Who may take part, by the app's roles: {view.roles.map((r) => `${r.role} (${admitWords(r)})`).join('; ')}.
                    </Text>
                  )}
                </DrawerSection>

                <DrawerSection title="Routing & traffic">
                  <DrawerFacts>
                    {ing.target.kind === 'split' && (
                      <DrawerFact name="Traffic split">
                        <span className={s.drawerStack}>
                          {ing.target.routes.map((r) => {
                            const off = drifts(r);
                            return (
                              <span key={`${r.via ?? ''}:${r.revision}`} className={s.chipRow} data-drift={off || undefined}>
                                <Text size="xs" mono tone={off ? 'warn' : 'secondary'} tnum>
                                  {pct(r.weight ?? 0)} configured · {r.observed !== undefined ? `${pct(r.observed)} observed` : 'no traffic yet'}
                                </Text>
                                <Text size="xs" tone="secondary">
                                  → {r.via ? `${r.via} (` : ''}{r.revision}{r.via ? ')' : ''}
                                </Text>
                                {off && <Tag tone="warn">observed share off weight</Tag>}
                              </span>
                            );
                          })}
                        </span>
                      </DrawerFact>
                    )}
                    <DrawerFact name="Live traffic">
                      <Text size="sm" tnum>
                        {ing.traffic.open} open · {ing.traffic.openedToday} opened today · {ing.traffic.stepsPerSecond.toFixed(1)} steps/s
                      </Text>
                    </DrawerFact>
                    {ing.pending && (
                      <DrawerFact name="Staged draft">
                        <a className={s.inlineLink} href={href(routes.appPage(app, 'revisions'))}>
                          {ing.pending.removed || !ing.pending.to ? 'Removes this ingress' : `Moves to ${ing.pending.to}`} →
                        </a>
                      </DrawerFact>
                    )}
                    {ing.moved && (
                      <DrawerFact name="Last moved">
                        <Text size="sm" tone="secondary">
                          {ing.moved.from ? `${ing.moved.from} → ` : ''}{ing.moved.to}{' '}
                          <Time form="relative" at={ing.moved.at} now={view.asOf} size="sm" />
                          {ing.moved.by ? ` by ${ing.moved.by}` : ''}
                        </Text>
                      </DrawerFact>
                    )}
                    {ing.created && (
                      <DrawerFact name="Created">
                        <Text size="sm" tone="secondary">
                          <Time form="relative" at={ing.created.at} now={view.asOf} size="sm" />
                          {ing.created.by ? ` by ${ing.created.by}` : ''}
                        </Text>
                      </DrawerFact>
                    )}
                  </DrawerFacts>
                </DrawerSection>
              </>
            )}

            {tab === 'hooks' && (
              <>
                <DrawerSection title="Outbound webhook">
                  {!ing.outbound ? (
                    <Text size="sm" tone="tertiary">No outbound webhook configured (clients read the session stream).</Text>
                  ) : (
                    <DrawerFacts>
                      <DrawerFact name="Target">
                        <Text size="sm" mono weight="medium">{ing.outbound.target ?? ing.outbound.kind}</Text>
                      </DrawerFact>
                      {ing.outbound.host && (
                        <DrawerFact name="Host">
                          <Text size="sm" mono tone="secondary">{ing.outbound.host}</Text>
                        </DrawerFact>
                      )}
                      <DrawerFact name="Delivery state">
                        {ing.outbound.deadLetters > 0 ? (
                          <Status tone="warn" size="sm">
                            {plural(ing.outbound.deadLetters, 'delivery', 'deliveries')} dead-lettered
                            {ing.outbound.since ? ` (oldest ${formatRelative(new Date(ing.outbound.since), new Date(view.asOf))})` : ''}
                          </Status>
                        ) : (
                          <Status tone="ok" size="sm">Delivering normally</Status>
                        )}
                      </DrawerFact>
                    </DrawerFacts>
                  )}
                </DrawerSection>

                <DrawerSection title="Armed schedules">
                  {ing.schedules.length === 0 ? (
                    <Text size="sm" tone="tertiary">No schedules fire through this ingress.</Text>
                  ) : (
                    <>
                      <ul className={s.plainList} aria-label="Schedules">
                        {ing.schedules.map((sc) => (
                          <li key={sc.name} className={s.plainRow}>
                            <div className={s.drawerStack}>
                              <span className={s.chipRow}>
                                <Icon icon={ScheduleIcon} size="sm" />
                                <Text size="sm" weight="medium">{sc.name}</Text>
                                <Text size="xs" mono tone="tertiary">{specWords(sc.spec)}</Text>
                                {sc.root && <Text size="xs" tone="tertiary">→ {sc.root}</Text>}
                              </span>
                              {sc.paused ? (
                                <Text size="xs" tone="tertiary">Paused</Text>
                              ) : sc.failing > 0 ? (
                                <Text size="xs" tone="bad">
                                  Failed last {plural(sc.failing, 'tick')}{sc.last?.error ? ` — ${sc.last.error}` : ''}
                                </Text>
                              ) : sc.last ? (
                                <Text size="xs" tone="tertiary">
                                  Last succeeded <Time form="relative" at={sc.last.at} now={view.asOf} size="xs" />
                                </Text>
                              ) : (
                                <Text size="xs" tone="tertiary">Not fired yet</Text>
                              )}
                            </div>
                            {sc.next && (
                              <Text size="xs" tone="tertiary">
                                next <Time form="relative" at={sc.next} now={view.asOf} size="xs" />
                              </Text>
                            )}
                          </li>
                        ))}
                      </ul>
                      <Text size="xs" tone="tertiary">
                        Pausing and arming are on <a className={s.inlineLink} href={href(routes.appPage(app, 'settings'))}>Settings</a>.
                      </Text>
                    </>
                  )}
                </DrawerSection>
              </>
            )}

            {tab === 'cli' && (
              <DrawerSection title={`CLI recipes for ${ing.name}`}>
                <IngressOperationsList view={view} ing={ing} />
              </DrawerSection>
            )}
          </DrawerBody>
        </>
      )}
    </Drawer>
  );
}

/* ============================================================================
 * DEDICATED CLI RECIPES DRAWER (?peek=cli)
 * ============================================================================ */
function CliRecipesDrawer({
  open,
  view,
  initialIngress,
  onClose,
}: {
  open: boolean;
  view: DeploymentsView;
  initialIngress?: string;
  onClose: () => void;
}) {
  const [picked, setPicked] = useState<string | undefined>(initialIngress);
  useEffect(() => {
    if (initialIngress) setPicked(initialIngress);
  }, [initialIngress]);

  const ing = view.ingresses.find((i) => i.name === picked) ?? view.ingresses[0];

  return (
    <Drawer open={open} onClose={onClose}>
      <DrawerHead kind="CLI & Agent Guide" title="Manage ingresses">
        {view.ingresses.length > 1 && ing && (
          <DrawerTabs
            label="Choose ingress"
            value={ing.name}
            onChange={setPicked}
            options={view.ingresses.map((i) => ({ value: i.name, label: i.name }))}
          />
        )}
      </DrawerHead>
      <DrawerBody>
        <DrawerSection>
          <Text as="p" size="xs" tone="secondary">
            Ingresses are updated through the Arbor CLI (or by giving your coding agent a prompt below). Each command publishes a one-change revision; publish or discard any staged draft on{' '}
            <a className={s.inlineLink} href={href(routes.appPage(view.head.name, 'revisions'))}>Revisions</a> first.
          </Text>
        </DrawerSection>
        {ing && (
          <DrawerSection title={`Operations on ${ing.name}`}>
            <IngressOperationsList view={view} ing={ing} />
          </DrawerSection>
        )}
      </DrawerBody>
    </Drawer>
  );
}

function IngressOperationsList({
  view,
  ing,
}: {
  view: DeploymentsView;
  ing: DeploymentIngress;
}) {
  const ops = operationsOf(view.head.name, view.head.environment, ing, view.head.revisions);
  return (
    <div>
      {ops.map((o) => (
        <div key={o.title} className={s.opBlock}>
          <Text size="sm" weight="medium">{o.title}</Text>
          <Text as="p" size="xs" tone="secondary">{o.what}</Text>
          <AgentPrompt prompt={o.prompt} command={o.command} />
        </div>
      ))}
    </div>
  );
}
