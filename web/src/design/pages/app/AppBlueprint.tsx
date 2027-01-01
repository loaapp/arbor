/*
 * Reusable App Architecture Blueprint diagram (`Ingresses & Participants →
 * Root Actors → Spawned Sub-Actors`, with optional attached Guardrails footer).
 * Extracted from the O1 Overview exploration so it can anchor bundle/deployment
 * views (`Deployments`, `Revision`, `Release`) without crowding long READMEs on
 * `App › Overview`.
 */
import type { ReactNode } from 'react';
import { Button, EntityRef, KindMark, Label, Status, Tag, Text } from '../..';
import type { AppOverviewView } from '../../data/appViews';
import type { ParsedActor, ParsedBundle } from './bundleSpec';
import s from './AppBlueprint.module.css';

export interface AppBlueprintProps {
  appName: string;
  ingresses?: AppOverviewView['ingresses'];
  bundle: ParsedBundle;
  showGuardrails?: boolean;
  onActor?: (name: string) => void;
  onRole?: (name: string) => void;
  onSetup?: () => void;
}

export function AppBlueprint({
  appName,
  ingresses = [],
  bundle,
  showGuardrails = true,
  onActor,
  onRole,
  onSetup,
}: AppBlueprintProps) {
  return (
    <section className={s.deck} data-slot="blueprint-deck" aria-label="App architecture blueprint">
      <div className={s.head}>
        <span className={s.headStart}>
          <Label>Architecture blueprint</Label>
          <Text size="xs" tone="tertiary">
            {bundle.actors.length} {bundle.actors.length === 1 ? 'actor' : 'actors'}
            {ingresses.length > 0 && ` · ${ingresses.length} ${ingresses.length === 1 ? 'ingress' : 'ingresses'}`}
            {onActor && ' · click any node to inspect'}
          </Text>
        </span>
        {onSetup && (
          <Button size="sm" variant="tertiary" onClick={onSetup}>
            Config &amp; prompts ({bundle.configOverrides.length + bundle.prompts.length})
          </Button>
        )}
      </div>

      <div className={s.canvas}>
        {(ingresses.length > 0 || bundle.roles.length > 0) && (
          <>
            <div className={s.entryCol}>
              {ingresses.length > 0 && (
                <div className={s.laneBlock}>
                  <Label>Ingresses</Label>
                  {ingresses.map((ing) => (
                    <div key={ing.name} className={s.entryCard}>
                      <span className={s.inlineGroup}>
                        <EntityRef kind="ingress" app={appName} id={ing.name} weight="medium" />
                        <Tag mono>{ing.kind}</Tag>
                      </span>
                      <Text size="xs" tone="tertiary" mono>→ {ing.target}</Text>
                    </div>
                  ))}
                </div>
              )}

              {bundle.roles.length > 0 && (
                <div className={s.laneBlock}>
                  <Label>Participants</Label>
                  {bundle.roles.map((role) => (
                    <button
                      key={role.name}
                      type="button"
                      className={s.roleCard}
                      onClick={() => onRole?.(role.name)}
                    >
                      <span className={s.roleTop}>
                        <Text size="sm" weight="medium">{role.name}</Text>
                        {role.approves.length > 0 ? (
                          <Tag tone="warn">approver</Tag>
                        ) : role.principal ? (
                          <Tag tone="accent">principal</Tag>
                        ) : null}
                      </span>
                      <Text size="xs" tone="tertiary">{role.summary}</Text>
                    </button>
                  ))}
                </div>
              )}
            </div>

            <span className={s.busArrow} aria-hidden="true">
              <span className={s.busLine} />▶
            </span>
          </>
        )}

        <div className={s.rootsStack}>
          {bundle.roots.map((root) => (
            <BlueprintTreeBranch key={root.name} actor={root} onActor={onActor} />
          ))}
        </div>
      </div>

      {showGuardrails && (
        <div className={s.guardrailsBar}>
          <div className={s.guardrailsList}>
            <span className={s.guardrailItem}>
              <Label>Budget</Label>
              <Text size="xs" weight="medium" tnum>{bundle.budget}</Text>
            </span>
            <span className={s.guardrailItem}>
              <Label>Partition</Label>
              <Text size="xs" tone="secondary">{bundle.partition}</Text>
            </span>
            {bundle.labels.length > 0 && (
              <span className={s.guardrailItem}>
                <Label>Labels</Label>
                <Text size="xs" tone="secondary" mono>{bundle.labels.map((l) => l.name).join(', ')}</Text>
              </span>
            )}
            <span className={s.guardrailItem}>
              <Label>Requirements</Label>
              {bundle.requirementsMet ? (
                <Status tone="ok" size="sm">All met</Status>
              ) : (
                <Status tone="warn" size="sm">{bundle.unmetCount} unmet</Status>
              )}
            </span>
            {bundle.prompts.length > 0 && (
              <span className={s.guardrailItem}>
                <Label>Store prompts</Label>
                <Text size="xs" tone="secondary" tnum>{bundle.prompts.length}</Text>
              </span>
            )}
          </div>
          {onSetup && <Button size="sm" variant="tertiary" onClick={onSetup}>Inspect guardrails →</Button>}
        </div>
      )}
    </section>
  );
}

function BlueprintTreeBranch({
  actor,
  onActor,
}: {
  actor: ParsedActor;
  onActor?: (name: string) => void;
}): ReactNode {
  return (
    <div className={s.treeBranch}>
      <button
        type="button"
        className={s.actorNode}
        data-slot="actor-node"
        onClick={() => onActor?.(actor.name)}
      >
        <span className={s.actorNodeTop}>
          <span className={s.actorNodeName}>
            <KindMark kind={actor.kind} instanced={actor.instanced} />
            <Text size="sm" weight="heavy" mono>{actor.name}</Text>
          </span>
          <Tag>{actor.instanced ? 'instanced' : actor.kind}</Tag>
        </span>
        {(actor.description ?? actor.instructions) && (
          <Text size="xs" tone="secondary" truncate>
            {actor.description ?? actor.instructions}
          </Text>
        )}
        <span className={s.actorNodeBadges}>
          {actor.exposed && <Tag tone="accent">root</Tag>}
          {actor.approvers.map((ap) => (
            <Tag key={ap.role} tone="warn">{ap.role} gate ({ap.tools.length})</Tag>
          ))}
          {actor.peers.map((peer) => (
            <Tag key={peer} mono>⇢ {peer}</Tag>
          ))}
          {actor.prompts.length > 0 && <Tag>{actor.prompts.length} prompt</Tag>}
        </span>
      </button>

      {actor.children.length > 0 && (
        <>
          <span className={s.spawnConnector} aria-hidden="true" title="spawns">
            <span className={s.spawnWire} />▶
          </span>
          <div className={s.childrenCol}>
            {actor.children.map((child) => (
              <BlueprintTreeBranch key={child.name} actor={child} onActor={onActor} />
            ))}
          </div>
        </>
      )}
    </div>
  );
}
