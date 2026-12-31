/*
 * An app's Overview (docs/2026-11-07-design-console-pages.md §3.7.1): Watch the app.
 * Question: what is this app, what is it made of, and how is it set up? It reads one
 * view, the app's view/overview (data/appViews.ts), from the current source. How it is
 * running right now (what needs a person, the live sessions, spend) is Operations.tsx;
 * Overview carries only OpsBar.tsx summing it up and linking there.
 *
 *   intro     Unified PageHead across the content's width: the name large with its state
 *             as a steady dot and word, Open a session at the row's right (?peek=open),
 *             the fact line (AppFacts.tsx), and the summary the node serves.
 *   bar       OpsBar.tsx flush under the head: needs you, spend today with its hours,
 *             sessions, steps and errors, and the link to Operations.
 *   left      Framed bundle README / Runbook (Markdown with headings under the page's,
 *             with the intro sentence and redundant app-name title stripped so long
 *             READMEs read cleanly without repetition).
 *   specRail  Compact right specification sidebar: Ingresses (with Deployments link),
 *             Actors (chips with KindMark, ?peek=actor:<name>), Participants
 *             (?peek=role:<name>), and Guardrails & Config (budget, partitioning,
 *             requirements status, overrides & store prompts, ?peek=setup).
 *   help      Section info buttons open the reference drawer (?help=).
 */
import { useMemo, useState } from 'react';
import {
  Button, Drawer, DrawerBody, DrawerFact, DrawerFacts, DrawerFoot, DrawerForm, DrawerHead,
  DrawerSection, EntityRef, KatakanaMark, KindMark, kindWords, Label, Markdown, PageHead,
  PageIntro, Segmented, Status, Tag, Text,
} from '../..';
import { Plus } from '../../icons';
import { useQueryState } from '../../console/query';
import { appOverviewLoaders } from '../../data/app';
import { useView } from '../../data/useView';
import type { AppOverviewView } from '../../data/appViews';
import { href, routes } from '../../console/paths';
import { ViewFailed, ViewLoading } from '../../console/ViewState';
import { HelpButton, HelpDrawer } from '../../console/Help';
import { FactLine, STATE } from './AppFacts';
import { useAboutParts } from './aboutParts';
import { parseBundle, type ParsedActor, type ParsedBundle, type ParsedRole } from './bundleSpec';
import { OpsBar } from './OpsBar';
import { OVERVIEW_HELP } from './overviewHelp';
import s from './Overview.module.css';

export function AppOverview({ name }: { name: string }) {
  const q = useView(['app.overview', name], appOverviewLoaders(name));
  if (q.isPending) return <ViewLoading what="the app" />;
  if (q.isError) return <ViewFailed what="The app's overview" error={q.error} source={q.source} />;
  return <AppOverviewBody view={q.data} />;
}

/** A verb's stand-in until it is wired: logs what it would call. */
function would(route: string, what: string, args: Record<string, unknown> = {}) {
  console.info(`[console] ${what} → ${route}`, args);
}

/** The query key of Overview's drawers (`open`, `actor:<name>`, `role:<name>`, `setup`). */
export const PEEK = 'peek';

/** The intro where the node serves no summary for the app. */
export const INTRO = 'What this app is, what its sessions are doing now and what they cost today, and anything in it that is waiting on a person.';

export function AppOverviewBody({ view }: { view: AppOverviewView }) {
  const q = useQueryState();
  const parts = useAboutParts(view);
  const bundle = useMemo(() => (parts ? parseBundle(view, parts) : undefined), [view, parts]);

  const peek = q.get(PEEK) ?? '';
  const opening = peek === 'open';
  const actorName = peek.startsWith('actor:') ? peek.slice('actor:'.length) : undefined;
  const roleName = peek.startsWith('role:') ? peek.slice('role:'.length) : undefined;
  const setupOpen = peek === 'setup';

  const activeActor = actorName ? bundle?.actors.find((a) => a.name === actorName) : undefined;
  const activeRole = roleName ? bundle?.roles.find((r) => r.name === roleName) : undefined;

  return (
    <div className={s.page}>
      <div className={s.top}>
        <Intro view={view} onOpen={() => q.set({ [PEEK]: 'open' })} />
        <OpsBar view={view} />
      </div>

      {view.sheetUnread ? null : !bundle ? (
        <Text as="p" tone="tertiary">Nothing is published yet, so there is nothing to describe.</Text>
      ) : (
        <SpecRailBody
          view={view}
          bundle={bundle}
          onActor={(name) => q.set({ [PEEK]: `actor:${name}` })}
          onRole={(name) => q.set({ [PEEK]: `role:${name}` })}
          onSetup={() => q.set({ [PEEK]: 'setup' })}
        />
      )}

      <HelpDrawer topics={OVERVIEW_HELP} />

      <Drawer open={opening} onClose={() => q.close(PEEK)}>
        <DrawerHead kind="Session" title={`Open a session in ${view.head.name}`} />
        {opening && <OpenForm view={view} onDone={() => q.close(PEEK)} />}
      </Drawer>

      <ActorPeekDrawer
        actor={activeActor}
        onClose={() => q.close(PEEK)}
        onSelectActor={(next) => q.set({ [PEEK]: `actor:${next}` })}
      />
      <RolePeekDrawer role={activeRole} onClose={() => q.close(PEEK)} />
      {bundle && <SetupPeekDrawer open={setupOpen} bundle={bundle} onClose={() => q.close(PEEK)} />}
    </div>
  );
}

function Intro({ view, onOpen }: { view: AppOverviewView; onOpen: () => void }) {
  const h = view.head;
  const st = STATE[h.state];
  return (
    <section className={s.introSection} aria-label="Introduction">
      <PageHead
        banner={<KatakanaMark />}
        eyebrow="App"
        title={h.name}
        state={<Status tone={st.tone}>{st.word}</Status>}
        actions={<Button size="sm" icon={Plus} onClick={onOpen}>Open a session</Button>}
        facts={<FactLine view={view} />}
        intro={<PageIntro>{h.summary ?? INTRO}</PageIntro>}
      />
    </section>
  );
}

function SpecRailBody({
  view,
  bundle,
  onActor,
  onRole,
  onSetup,
}: {
  view: AppOverviewView;
  bundle: ParsedBundle;
  onActor: (name: string) => void;
  onRole: (name: string) => void;
  onSetup: () => void;
}) {
  return (
    <div className={s.mainGrid}>
      <div className={s.mainCol}>
        <section className={s.docCard} data-slot="setting-card" aria-label="About">
          <div className={s.cardHeader}>
            <Label>About &amp; Runbook</Label>
            <Text size="2xs" tone="tertiary">from bundle README</Text>
          </div>
          {bundle.readme ? (
            <div className={s.prose}><Markdown source={bundle.readme} from={3} /></div>
          ) : (
            <Text size="sm" tone="tertiary">This release ships no additional README documentation.</Text>
          )}
        </section>
      </div>

      <aside className={s.specRail} data-slot="setting-card" aria-label="App specification">
        <div className={s.railBlock} role="group" aria-label="Ingresses">
          <span className={s.railHead}>
            <span className={s.railTitle}>
              <Label>Ingresses</Label>
              <HelpButton topic="deployments" title="Recent deployments" />
            </span>
            <a className={s.link} href={href(routes.appPage(view.head.name, 'deployments'))}>Deployments →</a>
          </span>
          {view.ingresses.length === 0 ? (
            <Text size="xs" tone="tertiary">Nothing deployed yet.</Text>
          ) : (
            <ul className={s.list}>
              {view.ingresses.map((ing) => (
                <li key={ing.name} className={s.listRow}>
                  <span className={s.inlineGroup}>
                    <EntityRef kind="ingress" app={view.head.name} id={ing.name} weight="medium" />
                    <Tag mono>{ing.kind}</Tag>
                  </span>
                  <Text size="xs" tone="secondary" mono>→ {ing.target}</Text>
                </li>
              ))}
            </ul>
          )}
        </div>

        {bundle.actors.length > 0 && (
          <div className={s.railBlock} role="group" aria-label="Actors">
            <span className={s.railHead}>
              <span className={s.railTitle}>
                <Label>Actors ({bundle.actors.length})</Label>
                <HelpButton topic="actors" title="Actors" />
              </span>
              <Text size="2xs" tone="tertiary">click to inspect</Text>
            </span>
            <div className={s.chipWrap}>
              {bundle.actors.map((a) => (
                <button key={a.name} type="button" className={s.actorChip} onClick={() => onActor(a.name)}>
                  <KindMark kind={a.kind} instanced={a.instanced} />
                  <span>{a.name}</span>
                </button>
              ))}
            </div>
          </div>
        )}

        {bundle.roles.length > 0 && (
          <div className={s.railBlock} role="group" aria-label="Participants">
            <span className={s.railHead}>
              <span className={s.railTitle}>
                <Label>Participants ({bundle.roles.length})</Label>
                <HelpButton topic="participants" title="Participants" />
              </span>
            </span>
            <ul className={s.list}>
              {bundle.roles.map((r) => (
                <li key={r.name} className={s.listRow}>
                  <button type="button" className={s.roleBtn} onClick={() => onRole(r.name)}>
                    <Text size="sm" weight="medium">{r.name}</Text>
                    <Text size="xs" tone="tertiary">{r.summary}</Text>
                  </button>
                </li>
              ))}
            </ul>
          </div>
        )}

        <div className={s.railBlock} role="group" aria-label="Guardrails and configuration">
          <span className={s.railHead}>
            <span className={s.railTitle}>
              <Label>Guardrails &amp; Config</Label>
              <HelpButton topic="configuration" title="Configuration" />
            </span>
            <Button size="sm" variant="tertiary" onClick={onSetup}>Inspect…</Button>
          </span>
          <ul className={s.list}>
            <li className={s.listRow}>
              <Text size="xs" tone="secondary">Session budget</Text>
              <Text size="xs" weight="medium" tnum>{bundle.budget}</Text>
            </li>
            <li className={s.listRow}>
              <Text size="xs" tone="secondary">Partitioning</Text>
              <Text size="xs" tone="tertiary">{bundle.partition}</Text>
            </li>
            <li className={s.listRow}>
              <Text size="xs" tone="secondary">Requirements</Text>
              {bundle.requirementsMet ? (
                <Status tone="ok" size="sm">All met</Status>
              ) : (
                <Status tone="warn" size="sm">{bundle.unmetCount} unmet</Status>
              )}
            </li>
            <li className={s.listRow}>
              <Text size="xs" tone="secondary">Overrides &amp; prompts</Text>
              <Text size="xs" tone="tertiary" tnum>
                {bundle.configOverrides.length} {bundle.configOverrides.length === 1 ? 'key' : 'keys'} · {bundle.prompts.length} {bundle.prompts.length === 1 ? 'prompt' : 'prompts'}
              </Text>
            </li>
          </ul>
        </div>
      </aside>
    </div>
  );
}

/* ============================================================================
 * INSPECTOR DRAWERS (?peek=actor:<name> | role:<name> | setup | open)
 * ============================================================================ */

function ActorPeekDrawer({
  actor,
  onClose,
  onSelectActor,
}: {
  actor: ParsedActor | undefined;
  onClose: () => void;
  onSelectActor: (name: string) => void;
}) {
  return (
    <Drawer open={actor !== undefined} onClose={onClose}>
      {actor && (
        <>
          <DrawerHead
            kind="Actor"
            title={actor.name}
            mark={<KindMark kind={actor.kind} instanced={actor.instanced} />}
            state={<Tag>{kindWords(actor.kind, actor.instanced)}</Tag>}
          />
          <DrawerBody>
            {actor.description && (
              <DrawerSection>
                <Text as="p" size="sm">{actor.description}</Text>
              </DrawerSection>
            )}
            <DrawerSection>
              <DrawerFacts>
                <DrawerFact name="Placement"><Text size="sm" tone="secondary">{actor.place}</Text></DrawerFact>
                {actor.spawnedBy && (
                  <DrawerFact name="Spawned by">
                    <span className={s.chipWrap}>
                      <button type="button" className={s.actorChip} onClick={() => onSelectActor(actor.spawnedBy!)}>
                        ↖ {actor.spawnedBy}
                      </button>
                    </span>
                  </DrawerFact>
                )}
                {actor.children.length > 0 && (
                  <DrawerFact name="Spawns">
                    <span className={s.chipWrap}>
                      {actor.children.map((ch) => (
                        <button key={ch.name} type="button" className={s.actorChip} onClick={() => onSelectActor(ch.name)}>
                          ↘ {ch.name}
                        </button>
                      ))}
                    </span>
                  </DrawerFact>
                )}
                {actor.model && <DrawerFact name="Model"><Text size="sm" mono tone="secondary">{actor.model}</Text></DrawerFact>}
                {actor.participants && <DrawerFact name="Participants"><Text size="sm" tone="secondary">{actor.participants}</Text></DrawerFact>}
                {actor.peers.length > 0 && (
                  <DrawerFact name="May send to">
                    <span className={s.chipWrap}>
                      {actor.peers.map((peer) => (
                        <button key={peer} type="button" className={s.actorChip} onClick={() => onSelectActor(peer)}>
                          ⇢ {peer}
                        </button>
                      ))}
                    </span>
                  </DrawerFact>
                )}
              </DrawerFacts>
            </DrawerSection>

            {actor.approvers.length > 0 && (
              <DrawerSection title="Human approval gates">
                <ul className={s.list}>
                  {actor.approvers.map((ap) => (
                    <li key={ap.role} className={s.listRow}>
                      <Text size="sm" weight="medium">{ap.role}</Text>
                      <Text size="xs" tone="warn" mono>approves {ap.tools.join(', ')}</Text>
                    </li>
                  ))}
                </ul>
              </DrawerSection>
            )}

            {actor.prompts.length > 0 && (
              <DrawerSection title="Bound prompts">
                <ul className={s.list}>
                  {actor.prompts.map((pr) => (
                    <li key={pr.name} className={s.listRow}>
                      <Text size="sm" mono weight="medium">{pr.name}</Text>
                      <Text size="xs" tone="secondary">{pr.source}</Text>
                    </li>
                  ))}
                </ul>
              </DrawerSection>
            )}

            {actor.instructions && (
              <DrawerSection title="Declared instructions">
                <Text as="p" size="sm" tone="secondary">{actor.instructions}</Text>
              </DrawerSection>
            )}
          </DrawerBody>
        </>
      )}
    </Drawer>
  );
}

function RolePeekDrawer({ role, onClose }: { role: ParsedRole | undefined; onClose: () => void }) {
  return (
    <Drawer open={role !== undefined} onClose={onClose}>
      {role && (
        <>
          <DrawerHead
            kind="Participant role"
            title={role.name}
            state={role.principal ? <Tag tone="accent">principal</Tag> : undefined}
          />
          <DrawerBody>
            <DrawerSection>
              <DrawerFacts>
                <DrawerFact name="Join rule">
                  <Text size="sm" tone="secondary">
                    {role.selfJoin ? 'Self-join (opens or joins directly)' : role.joinsAt ? `Joins existing session at ${role.joinsAt}` : 'Admitted by session policy'}
                  </Text>
                </DrawerFact>
                {role.admits && <DrawerFact name="Admits"><Text size="sm" mono tone="secondary">{role.admits}</Text></DrawerFact>}
                {role.approves.length > 0 && (
                  <DrawerFact name="Approves"><Text size="sm" mono tone="warn">{role.approves.join(', ')}</Text></DrawerFact>
                )}
                <DrawerFact name="Access rule"><Text size="xs" tone="tertiary">{role.raw}</Text></DrawerFact>
              </DrawerFacts>
            </DrawerSection>
          </DrawerBody>
        </>
      )}
    </Drawer>
  );
}

function SetupPeekDrawer({ open, bundle, onClose }: { open: boolean; bundle: ParsedBundle; onClose: () => void }) {
  return (
    <Drawer open={open} onClose={onClose}>
      <DrawerHead
        kind="App setup"
        title="Guardrails, config & prompts"
        state={bundle.requirementsMet ? <Status tone="ok">All met</Status> : <Status tone="warn">{bundle.unmetCount} unmet</Status>}
      />
      <DrawerBody>
        <DrawerSection title="Session policy">
          <DrawerFacts>
            <DrawerFact name="Budget"><Text size="sm" weight="medium" tnum>{bundle.budget}</Text></DrawerFact>
            <DrawerFact name="Partition"><Text size="sm" tone="secondary">{bundle.partition}</Text></DrawerFact>
            {bundle.labels.length > 0 && (
              <DrawerFact name="Labels">
                <Text size="sm" mono tone="secondary">{bundle.labels.map((l) => `${l.name} (${l.type})`).join(', ')}</Text>
              </DrawerFact>
            )}
          </DrawerFacts>
        </DrawerSection>

        <DrawerSection title="Requirements">
          {bundle.requirementsRows.length === 0 ? (
            <Text size="sm" tone="secondary">{bundle.requirementsProse || 'No external requirements declared.'}</Text>
          ) : (
            <ul className={s.list}>
              {bundle.requirementsRows.map((r) => (
                <li key={r.label} className={s.listRow}>
                  <Text size="sm" weight="medium" mono>{r.label}</Text>
                  <Status tone={r.ok === false ? 'warn' : 'ok'} size="sm">{r.ok === false ? 'not met' : r.text}</Status>
                </li>
              ))}
            </ul>
          )}
        </DrawerSection>

        {bundle.configOverrides.length > 0 && (
          <DrawerSection title="Configuration overrides">
            <ul className={s.list}>
              {bundle.configOverrides.map((r) => (
                <li key={r.label} className={s.listRow}>
                  <Text size="xs" mono weight="medium">{r.label}</Text>
                  <Text size="xs" tone="secondary"><Markdown source={r.text} inline /></Text>
                </li>
              ))}
            </ul>
          </DrawerSection>
        )}

        {bundle.prompts.length > 0 && (
          <DrawerSection title="Store prompts">
            <ul className={s.list}>
              {bundle.prompts.map((p) => (
                <li key={p.label} className={s.listRow}>
                  <Text size="xs" mono weight="medium">{p.label}</Text>
                  <Text size="xs" tone="secondary">{p.text}</Text>
                </li>
              ))}
            </ul>
          </DrawerSection>
        )}
      </DrawerBody>
    </Drawer>
  );
}

/* Open a session: the page's one verb, a light form (an ingress and a root). */

export function OpenForm({ view, onDone }: { view: AppOverviewView; onDone: () => void }) {
  const [ingress, setIngress] = useState(view.head.live?.ingress ?? view.ingresses[0]?.name ?? '');
  const [root, setRoot] = useState(view.roots[0] ?? '');
  const target = view.ingresses.find((i) => i.name === ingress);
  return (
    <DrawerForm label="Open a session" onSubmit={(e) => {
      e.preventDefault();
      // TODO: sessions.open (through @arbor/client), the root named where the route says gateway
      would('sessions.open', 'open a session', { app: view.head.name, ingress, root });
      onDone();
    }}>
      <DrawerBody>
        {/* a choice of a few, so a Segmented under a label, not a Field (a label around buttons would click the first) */}
        <DrawerSection title="Ingress">
          <span className={s.choice}>
            <Segmented label="Ingress" value={ingress} onChange={setIngress} options={view.ingresses.map((i) => ({ value: i.name, label: i.name }))} />
            {target && <Text size="xs" tone="tertiary">{target.kind} · {target.public ? 'public' : 'private'} · → {target.target}</Text>}
          </span>
        </DrawerSection>
        <DrawerSection title="Root">
          <span className={s.choice}>
            <Segmented label="Root" value={root} onChange={setRoot} options={view.roots.map((r) => ({ value: r, label: r }))} />
          </span>
        </DrawerSection>
      </DrawerBody>
      <DrawerFoot label="Open actions"><Button type="submit" variant="primary" disabled={!root}>Open session</Button></DrawerFoot>
    </DrawerForm>
  );
}
