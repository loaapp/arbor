/*
 * Bundle Declaration Blueprint (`ReleaseBlueprint`): visualizes what a code
 * release declares (`Roles & schedules → Actors → Capabilities & endpoints`,
 * plus an attached `Exposed roots · Session labels · Imports` strip) instead of
 * a flat 9-row `<dl>` wall of text.
 */
import type { ReactNode } from 'react';
import { KindMark, Label, Tag, Text } from '../..';
import type { ReleaseView } from '../../data/revisionsViews';
import s from './ReleaseBlueprint.module.css';

export interface ReleaseBlueprintProps {
  manifest: NonNullable<ReleaseView['manifest']>;
  compact?: boolean;
  headerRight?: ReactNode;
}

export function ReleaseBlueprint({
  manifest: m,
  compact = false,
  headerRight,
}: ReleaseBlueprintProps) {
  const rootsSet = new Set(m.roots);
  const exposedSet = new Set(m.exposed);

  return (
    <section className={s.deck} data-slot="blueprint-deck" aria-label="Declares">
      <div className={s.head}>
        <span className={s.headStart}>
          <Label>Bundle architecture</Label>
          <Text size="xs" tone="tertiary">
            {m.actors.length} {m.actors.length === 1 ? 'actor' : 'actors'}
            {' · '}
            {m.roles.length} {m.roles.length === 1 ? 'role' : 'roles'}
            {m.schedules.length > 0 && ` · ${m.schedules.length} ${m.schedules.length === 1 ? 'schedule' : 'schedules'}`}
          </Text>
        </span>
        {headerRight}
      </div>

      <div className={compact ? s.canvasCompact : s.canvas}>
        {/* Col 1: Roles & Schedules */}
        <div className={s.lane}>
          <Label>Roles &amp; schedules</Label>
          {m.roles.length > 0 ? (
            <div className={s.node}>
              <span className={s.nodeTop}>
                <Text size="xs" weight="medium">Roles</Text>
                <Tag>{m.roles.length}</Tag>
              </span>
              <span className={s.chips}>
                {m.roles.map((role) => (
                  <Tag key={role} mono>{role}</Tag>
                ))}
              </span>
            </div>
          ) : (
            <div className={s.node}>
              <Text size="xs" tone="tertiary">No roles declared</Text>
            </div>
          )}

          {m.schedules.length > 0 && (
            <div className={s.node}>
              <span className={s.nodeTop}>
                <Text size="xs" weight="medium">Schedules</Text>
                <Tag>cron</Tag>
              </span>
              {m.schedules.map((sc) => (
                <Text key={sc.name} size="2xs" tone="secondary" mono>
                  {sc.name}{sc.posts ? ` (${sc.posts})` : ''}
                </Text>
              ))}
            </div>
          )}
        </div>

        <span className={s.arrow} aria-hidden="true"><span className={s.wire} />▶</span>

        {/* Col 2: Declared Actors (keeps exact `Actors` -> `<name> <kind> on <model> · <tools>` text order) */}
        <div className={s.lane}>
          <Label>Actors</Label>
          {m.actors.map((a) => {
            const isRoot = rootsSet.has(a.name);
            const isExposed = exposedSet.has(a.name);
            return (
              <div key={a.name} className={s.node} data-slot="actor-node">
                <span className={s.nodeTop}>
                  <span className={s.actorTitle}>
                    <KindMark kind={a.kind} />
                    <Text size="sm" mono weight="medium">{a.name}</Text>
                  </span>
                </span>
                {' '}
                <Text size="xs" tone="secondary">
                  {a.kind}{a.model ? ` on ${a.model}` : ''}{a.tools.length > 0 ? ` · ${a.tools.join(', ')}` : ''}
                </Text>
                {(isExposed || isRoot) && (
                  <span className={s.chips}>
                    {isExposed ? <Tag tone="accent">exposed root</Tag> : <Tag>root</Tag>}
                  </span>
                )}
              </div>
            );
          })}
        </div>

        <span className={s.arrow} aria-hidden="true"><span className={s.wire} />▶</span>

        {/* Col 3: Capabilities & HTTP Endpoints */}
        <div className={s.lane}>
          <Label>Capabilities &amp; endpoints</Label>
          {m.http.length > 0 && (
            <div className={s.node}>
              <span className={s.nodeTop}>
                <Text size="xs" weight="medium">HTTP endpoints</Text>
                <Tag mono>http</Tag>
              </span>
              <span className={s.chips}>
                {m.http.map((ep) => (
                  <Tag key={ep} mono>{ep}</Tag>
                ))}
              </span>
            </div>
          )}

          {m.uses.length > 0 && (
            <div className={s.node}>
              <span className={s.nodeTop}>
                <Text size="xs" weight="medium">Runtime modules</Text>
                <Tag>uses</Tag>
              </span>
              <Text size="2xs" tone="secondary" mono>{m.uses.join(', ')}</Text>
            </div>
          )}
        </div>
      </div>

      <div className={s.foot}>
        <span className={s.footItem}>
          <Label>Roots</Label>
          <Text size="xs" mono tone="secondary">{m.roots.join(', ') || 'none'}</Text>
        </span>
        {m.labels.length > 0 && (
          <span className={s.footItem}>
            <Label>Labels</Label>
            <Text size="xs" mono tone="secondary">
              {m.labels.map((l) => `${l.name}:${l.type}${l.required ? '*' : ''}`).join(', ')}
            </Text>
          </span>
        )}
        {m.imports.length > 0 && (
          <span className={s.footItem}>
            <Label>Imports</Label>
            <Text size="xs" mono tone="secondary">{m.imports.join(', ')}</Text>
          </span>
        )}
      </div>
    </section>
  );
}
