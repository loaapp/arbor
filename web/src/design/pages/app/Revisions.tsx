/*
 * An app's Revisions (docs/2026-11-07-design-console-pages.md §3.7.4): what the app runs, what
 * is about to change, what changed before. One lifecycle on one page:
 *   head        PageHead (`App · Revisions`), app name, fact chips (`environment
 *               · latest → rN · M revisions · draft → rK`), `Releases →` and
 *               `How do I change this?` (`?peek=change:draft`).
 *   the draft   Framed working-copy card (`Draft · N staged changes`) with its
 *               own `Draft actions` (`Inspect tree`, `Discard`, `Publish as rN`)
 *               spaced cleanly in context, single-line staged key rows (`before
 *               → after`, who/how/when), pre-publish blocks/warnings/ingress
 *               moves, and an attached unpinned-release strip when a build has
 *               not yet been pinned to any revision.
 *   blueprint   Live `Bundle architecture` schematic (`Roles & schedules →
 *               Actors → Capabilities & endpoints`, via `ReleaseBlueprint`)
 *               with an inline segmented release switcher across pinned and
 *               unpinned releases plus `Files →` (`?peek=release:<version>`).
 *   history     Framed single-line `History` ledger (`Pick · Revision · Release
 *               · Summary & diff · Serving · Sessions · Benchmarks · Published`)
 *               with integrated `find key in draft…` search popover, `Compare`
 *               drawer trigger (`?peek=compare:rA..rB`), and proportional SVG
 *               benchmark meter.
 */
import { useMemo, useState, type MouseEvent } from 'react';
import {
  Button, ChangeGuide, Cyanotype, Drawer, DrawerBody, DrawerHead, EntityRef,
  Icon, IconButton, JsonInput, Label, PageHead as KitPageHead, PageIntro,
  Segmented, Tag, Text, TextInput, Time,
} from '../..';
import { Alert, Check, ChevronDown, ChevronRight, Search, Trash } from '../../icons';
import { cn } from '../../cn';
import { formatRelative } from '../../values/format';
import { useQueryState } from '../../console/query';
import { useView } from '../../data/useView';
import { compareLoaders, releaseManifestLoaders, revisionsLoaders } from '../../data/revisions';
import type {
  CompareView, DraftSummary, KeyChange, RevisionRow, RevisionsView,
} from '../../data/revisionsViews';
import { href, routes } from '../../console/paths';
import { ViewFailed, ViewLoading } from '../../console/ViewState';
import { changeLine, changedValue, isLong, jsonOf, shortValue } from './configTree';
import { ReleaseBlueprint } from './ReleaseBlueprint';
import { ReleaseDrawer } from './Releases';
import {
  DiscardForm, Fact, PEEK, Parts, PublishForm, RouteLink, revisionsRoutes, stageSteps,
} from './RevisionsCommon';
import s from './Revisions.module.css';

/** The page's intro (docs/2026-11-07-design-console-pages.md §2, owner review 2026-11-10). */
export const INTRO = 'A revision is a published snapshot of the app: a release of its code and its configuration, numbered r1, r2 and on. A change is staged in the draft first and published as the next revision.';

const MARK: Record<KeyChange['kind'], { sign: string; word: string }> = {
  added: { sign: '+', word: 'added' },
  changed: { sign: '~', word: 'changed' },
  removed: { sign: '−', word: 'removed' },
};

/** What staged a change, in words. */
function viaOf(c: DraftSummary['changes'][number]): string {
  if (c.via === 'promote' && c.promote) return `promote of ${c.promote.candidate} of “${c.promote.experiment}”`;
  return c.via === 'release' ? 'arbor ingress set' : 'arbor settings set';
}

function stopClick(e: MouseEvent) {
  e.stopPropagation();
}

export function Revisions({ name }: { name: string }) {
  const q = useView(['app.revisions', name], revisionsLoaders(name));
  if (q.isPending) return <ViewLoading what="the revisions" />;
  if (q.isError) return <ViewFailed what="The app's revisions" error={q.error} source={q.source} />;
  return <RevisionsBody view={q.data} />;
}

export function RevisionsBody({ view }: { view: RevisionsView }) {
  const q = useQueryState();
  const peek = q.get(PEEK) ?? '';
  const app = view.app.name;
  const latest = view.revisions.find((r) => r.labels.includes('latest')) ?? view.revisions[0];
  const d = view.draft;
  const close = () => q.close(PEEK);
  const compare = /^compare:([^.]+)\.\.(.+)$/.exec(peek);
  const peekRelease = /^release:(.+)$/.exec(peek)?.[1];

  return (
    <div className={s.page}>
      <KitPageHead
        banner={<Cyanotype page="app.revisions" />}
        eyebrow="App · Revisions"
        title={app}
        actions={(
          <span className={s.headActions}>
            <Button size="sm" onClick={() => q.navigate(revisionsRoutes.releases(app))}>
              Releases →
            </Button>
            <ChangeGuide
              title={`Change ${app}'s configuration`}
              how={(
                <>
                  A key is changed by staging it into the draft with the Arbor CLI, then publishing the draft as the next revision; your coding agent can do both. A key the environment sets is changed on{' '}
                  <RouteLink to={routes.appPage(app, 'settings')}>Settings</RouteLink> instead.
                </>
              )}
              steps={stageSteps(app, view.app.environment)}
              open={peek === 'change:draft'}
              onOpen={() => q.set({ [PEEK]: 'change:draft' })}
              onClose={close}
            />
          </span>
        )}
        intro={<PageIntro>{INTRO}</PageIntro>}
        facts={(
          <Text as="p" tone="secondary">
            <Parts>
              <span>environment <Fact>{view.app.environment}</Fact></span>
              {latest && <span>latest <Fact>→ {latest.number}</Fact></span>}
              <span><Fact>{view.revisions.length}</Fact> {view.revisions.length === 1 ? 'revision' : 'revisions'}</span>
              {d && <span>draft <Fact>→ {d.next}</Fact> ({d.changes.length} staged)</span>}
              <span><RouteLink to={revisionsRoutes.releases(app)}>Releases</RouteLink></span>
            </Parts>
          </Text>
        )}
      />

      <DraftWorkbenchCard
        view={view}
        onPublish={() => q.set({ [PEEK]: 'publish' })}
        onDiscard={() => q.set({ [PEEK]: 'discard' })}
        onPeekRelease={(v) => q.set({ [PEEK]: `release:${v}` })}
      />

      <LiveBundleBlueprintCard
        view={view}
        onPeekRelease={(v) => q.set({ [PEEK]: `release:${v}` })}
      />

      <HistoryLedgerCard
        view={view}
        onCompare={(a, b) => q.set({ [PEEK]: `compare:${a}..${b}` })}
        onPeekRelease={(v) => q.set({ [PEEK]: `release:${v}` })}
        onOpenRevision={(n) => q.navigate(revisionsRoutes.revision(app, n))}
      />

      <ReleaseDrawer app={app} version={peekRelease} onClose={close} />

      <Drawer open={peek === 'publish' && !!d} onClose={close}>
        <DrawerHead kind="Draft" title={`Publish the draft as ${d?.next ?? ''}`} />
        {d && peek === 'publish' && (
          <PublishForm
            app={app}
            next={d.next}
            changes={d.changes.length}
            route={view.routes.publish}
            onDone={close}
          />
        )}
      </Drawer>

      <Drawer open={peek === 'discard' && !!d} onClose={close}>
        <DrawerHead kind="Draft" title="Discard the draft" />
        {d && peek === 'discard' && (
          <DiscardForm
            app={app}
            changes={d.changes.length}
            route={view.routes.discard}
            onDone={close}
          />
        )}
      </Drawer>

      <Drawer open={!!compare} onClose={close}>
        <DrawerHead kind="Revisions" title={compare ? `Compare ${compare[1]} → ${compare[2]}` : 'Compare'} />
        <DrawerBody>
          {compare && <CompareBody app={app} a={compare[1]!} b={compare[2]!} />}
        </DrawerBody>
      </Drawer>
    </div>
  );
}

/* ============================================================================
 * DRAFT WORKING COPY CARD (Publish & Discard spaced cleanly inside Draft context)
 * ============================================================================ */
function DraftWorkbenchCard({
  view,
  onPublish,
  onDiscard,
  onPeekRelease,
}: {
  view: RevisionsView;
  onPublish: () => void;
  onDiscard: () => void;
  onPeekRelease: (version: string) => void;
}) {
  const d = view.draft;
  const app = view.app.name;

  if (!d) {
    return (
      <section className={s.revCard} data-slot="setting-card" aria-labelledby="rev-draft">
        <div className={s.revCardHead}>
          <span className={s.headCluster}>
            <span id="rev-draft" className={s.draftHeading}>Draft</span>
            <Text size="xs" tone="tertiary">nothing staged</Text>
          </span>
        </div>
        {view.unpublished.length > 0 && (
          <UnpublishedStrip view={view} onPeekRelease={onPeekRelease} />
        )}
      </section>
    );
  }

  return (
    <section className={cn(s.revCard, s.draftCard)} data-staged="" aria-labelledby="rev-draft">
      <div className={s.revCardHead}>
        <div className={s.draftTitleCol}>
          <span className={s.headCluster}>
            <span id="rev-draft" className={s.draftHeading}>Draft</span>
            <Tag tone="accent">{d.changes.length} staged {d.changes.length === 1 ? 'change' : 'changes'}</Tag>
            {d.baseMoved && <Tag tone="warn">stale</Tag>}
          </span>
          <Text size="xs" tone="secondary">
            based on <EntityRef kind="revision" app={app} id={d.base} weight="medium" />
            {d.release && (
              <>
                {' · '}release{' '}
                <EntityRef
                  kind="release"
                  app={app}
                  id={d.release}
                  weight="medium"
                  peek={() => onPeekRelease(d.release!)}
                />
              </>
            )}
            {' · '}last staged{d.stagedBy ? ` by ${d.stagedBy}` : ''} {formatRelative(new Date(d.stagedAt), new Date(view.asOf))}
          </Text>
        </div>

        {/* Draft verbs rendered directly on the Draft card with crisp 8px spacing */}
        <div className={s.draftActions} role="group" aria-label="Draft actions">
          <a className={s.ghostLinkBtn} href={href(revisionsRoutes.revision(app, 'draft'))}>
            Inspect tree
          </a>
          <Button size="sm" danger icon={Trash} onClick={onDiscard}>
            Discard
          </Button>
          <Button
            size="sm"
            variant="primary"
            icon={Check}
            disabled={d.blocks.length > 0}
            onClick={onPublish}
          >
            Publish as {d.next}
          </Button>
        </div>
      </div>

      <div className={s.draftBody}>
        <ul className={s.changesList} aria-label="Staged changes">
          {d.changes.map((c) => (
            <li key={c.key} className={s.changeRow}>
              <span className={cn(s.sign, s[c.kind])} title={MARK[c.kind].word} aria-label={MARK[c.kind].word}>
                {MARK[c.kind].sign}
              </span>
              <a
                className={s.keyLink}
                href={href(`${revisionsRoutes.revision(app, 'draft')}?key=${encodeURIComponent(c.key)}`)}
              >
                <Text mono size="xs" weight="medium">{c.key}</Text>
              </a>
              <ChangeValues change={c} />
              {c.via && c.at && (
                <span className={s.changeMeta}>
                  <Text size="2xs" tone="tertiary">
                    {c.by ? `${c.by} · ` : ''}{viaOf(c)} · <Time form="relative" at={c.at} now={view.asOf} size="xs" />
                  </Text>
                </span>
              )}
            </li>
          ))}
        </ul>

        {(d.blocks.length > 0 || d.warnings.length > 0 || d.ingressMoves.length > 0) && (
          <ul className={s.draftNotices} aria-label="Before publishing">
            {d.blocks.map((b) => (
              <li key={b} className={s.noticeLine}>
                <Tag tone="bad">blocked</Tag>
                <Text size="xs" tone="bad">Refuses to publish: {b}</Text>
              </li>
            ))}
            {d.warnings.map((w) => (
              <li key={w} className={s.noticeLine}>
                <span className={s.warnIcon}><Icon icon={Alert} size="xs" /></span>
                <Text size="xs" tone="secondary">{w}</Text>
              </li>
            ))}
            {d.ingressMoves.map((m) => (
              <li key={m.ingress} className={s.noticeLine}>
                <Tag tone="accent">ingress move</Tag>
                <Text size="xs" tone="secondary">
                  Publishing moves the ingress <EntityRef kind="ingress" app={app} id={m.ingress} weight="medium" />{' '}
                  {m.from ?? 'nothing'} → {m.to ?? 'removed'}
                </Text>
              </li>
            ))}
          </ul>
        )}
      </div>

      {view.unpublished.length > 0 && (
        <UnpublishedStrip view={view} onPeekRelease={onPeekRelease} />
      )}
    </section>
  );
}

function UnpublishedStrip({
  view,
  onPeekRelease,
}: {
  view: RevisionsView;
  onPeekRelease: (version: string) => void;
}) {
  const app = view.app.name;
  return (
    <div className={s.unpinnedBar}>
      <span className={s.headCluster}>
        <Tag tone="warn">unpinned release</Tag>
        {view.unpublished.map((u, idx) => (
          <span key={u.version} className={s.headCluster}>
            {idx > 0 && <Text size="xs" tone="tertiary">·</Text>}
            <a
              className={s.inlineLink}
              href={href(`${revisionsRoutes.releases(app)}?${PEEK}=${encodeURIComponent(`release:${u.version}`)}`)}
              onClick={(e) => {
                if (e.metaKey || e.ctrlKey || e.shiftKey || e.altKey || e.button !== 0) return;
                e.preventDefault();
                onPeekRelease(u.version);
              }}
            >
              {u.version}
            </a>
            <Text size="xs" tone="tertiary">
              released{u.by ? ` by ${u.by}` : ''} {formatRelative(new Date(u.at), new Date(view.asOf))}, not in a revision
            </Text>
          </span>
        ))}
      </span>
      {view.unpublished[0] && (
        <Button size="sm" variant="tertiary" onClick={() => onPeekRelease(view.unpublished[0]!.version)}>
          Inspect release →
        </Button>
      )}
    </div>
  );
}

/* ============================================================================
 * LIVE BUNDLE ARCHITECTURE BLUEPRINT CARD (Switchable across releases)
 * ============================================================================ */
function LiveBundleBlueprintCard({
  view,
  onPeekRelease,
}: {
  view: RevisionsView;
  onPeekRelease: (version: string) => void;
}) {
  const app = view.app.name;
  const availableReleases = useMemo(() => {
    const out: { version: string; label: string }[] = [];
    const seen = new Set<string>();
    const activeRel = view.draft?.release ?? view.revisions[0]?.release;
    if (activeRel) {
      seen.add(activeRel);
      out.push({ version: activeRel, label: `${activeRel} (pinned)` });
    }
    for (const u of view.unpublished) {
      if (!seen.has(u.version)) {
        seen.add(u.version);
        out.push({ version: u.version, label: `${u.version} (unpinned)` });
      }
    }
    for (const r of view.revisions) {
      if (!seen.has(r.release)) {
        seen.add(r.release);
        out.push({ version: r.release, label: r.release });
      }
    }
    return out;
  }, [view]);

  const [selected, setSelected] = useState<string | undefined>(availableReleases[0]?.version);
  const currentVersion = selected && availableReleases.some((r) => r.version === selected)
    ? selected
    : availableReleases[0]?.version;

  if (!currentVersion) return null;

  return (
    <BundleBlueprintLoader
      app={app}
      version={currentVersion}
      options={availableReleases}
      onSelect={setSelected}
      onPeekRelease={onPeekRelease}
    />
  );
}

function BundleBlueprintLoader({
  app,
  version,
  options,
  onSelect,
  onPeekRelease,
}: {
  app: string;
  version: string;
  options: { version: string; label: string }[];
  onSelect: (version: string) => void;
  onPeekRelease: (version: string) => void;
}) {
  const q = useView(['app.release.manifest', app, version], releaseManifestLoaders(app, version));

  const controls = (
    <span className={s.headCluster}>
      {options.length > 1 && (
        <Segmented
          size="sm"
          label="Inspect release bundle"
          value={version}
          onChange={onSelect}
          options={options.map((o) => ({ value: o.version, label: o.label }))}
        />
      )}
      <Button size="sm" variant="tertiary" onClick={() => onPeekRelease(version)}>
        Files →
      </Button>
    </span>
  );

  // When a node lacks manifest read support, omit the empty card cleanly
  if (q.isError) return null;

  if (q.isPending) {
    return (
      <section className={s.revCard} data-slot="setting-card" aria-label="Bundle architecture">
        <div className={s.revCardHead}>
          <Label>Bundle architecture · {version}</Label>
          {controls}
        </div>
        <div className={s.emptyBox}>
          <Text size="xs" tone="tertiary">Loading release {version}…</Text>
        </div>
      </section>
    );
  }

  return (
    <ReleaseBlueprint
      manifest={q.data}
      compact
      headerRight={controls}
    />
  );
}

/* ============================================================================
 * FRAMED SINGLE-LINE HISTORY LEDGER (with integrated Key Search & Compare)
 * ============================================================================ */
const SUGGESTED = 8;

function HistoryLedgerCard({
  view,
  onCompare,
  onPeekRelease,
  onOpenRevision,
}: {
  view: RevisionsView;
  onCompare: (a: string, b: string) => void;
  onPeekRelease: (version: string) => void;
  onOpenRevision: (number: string) => void;
}) {
  const [picked, setPicked] = useState<string[]>([]);
  const [query, setQuery] = useState('');
  const { navigate } = useQueryState();
  const app = view.app.name;

  const order = view.revisions.map((r) => r.number);
  const toggle = (n: string) =>
    setPicked((p) => (p.includes(n) ? p.filter((x) => x !== n) : [...p.slice(-1), n]));
  const pair = [...picked].sort((a, b) => order.indexOf(b) - order.indexOf(a));

  const trimmed = query.trim().toLowerCase();
  const hits = useMemo(
    () => (trimmed ? view.keys.keys.filter((k) => k.toLowerCase().includes(trimmed)).slice(0, SUGGESTED) : []),
    [trimmed, view.keys.keys],
  );
  const keyTarget = (key: string) => `${revisionsRoutes.revision(app, view.keys.in)}?key=${encodeURIComponent(key)}`;

  return (
    <section className={s.revCard} data-slot="setting-card" aria-labelledby="rev-history">
      <div className={s.revCardHead}>
        <span className={s.headCluster}>
          <Label id="rev-history">History</Label>
          <Text size="2xs" tone="tertiary">
            {view.revisions.length} {view.revisions.length === 1 ? 'revision' : 'revisions'} ·{' '}
            {picked.length < 2
              ? 'pick two to compare'
              : `comparing ${pair[0]} → ${pair[1]}`}
          </Text>
        </span>

        <div className={s.historyTools}>
          <form
            className={s.keySearchWrap}
            role="search"
            aria-label="Find a key"
            onSubmit={(e) => {
              e.preventDefault();
              if (hits[0]) navigate(keyTarget(hits[0]));
            }}
          >
            <TextInput
              size="sm"
              icon={Search}
              mono
              placeholder={`find key in ${view.keys.in}…`}
              aria-label={`Find a key in the ${view.keys.in}`}
              value={query}
              onChange={(e) => setQuery(e.target.value)}
            />
            {trimmed && (
              <div className={s.keyPopover}>
                {hits.length === 0 ? (
                  <Text size="xs" tone="tertiary">no key has “{query.trim()}”</Text>
                ) : (
                  <ul className={s.hitsList} aria-label="Matching keys">
                    {hits.map((k) => (
                      <li key={k}>
                        <a className={s.hitItem} href={href(keyTarget(k))}>
                          <Text mono size="xs">{k}</Text>
                        </a>
                      </li>
                    ))}
                  </ul>
                )}
              </div>
            )}
          </form>

          <Button
            size="sm"
            disabled={picked.length < 2}
            onClick={() => onCompare(pair[0]!, pair[1]!)}
          >
            Compare
          </Button>
        </div>
      </div>

      {view.revisions.length === 0 ? (
        <div className={s.emptyBox}>
          <Text size="sm" tone="tertiary">nothing published yet</Text>
        </div>
      ) : (
        <div className={s.tableWrap}>
          <table className={s.historyTable}>
            <thead>
              <tr>
                <th className={s.colPick} scope="col"><span className={s.srOnly}>Pick</span></th>
                <th scope="col"><Label>Revision</Label></th>
                <th scope="col"><Label>Release</Label></th>
                <th scope="col"><Label>Summary &amp; diff</Label></th>
                <th scope="col"><Label>Serving</Label></th>
                <th className={s.end} scope="col"><Label>Sessions</Label></th>
                <th className={s.end} scope="col"><Label>Benchmarks</Label></th>
                <th className={s.end} scope="col"><Label>Published</Label></th>
              </tr>
            </thead>
            <tbody>
              {view.revisions.map((r) => (
                <HistoryRow
                  key={r.number}
                  app={app}
                  row={r}
                  now={view.asOf}
                  picked={picked.includes(r.number)}
                  onPick={() => toggle(r.number)}
                  onPeekRelease={onPeekRelease}
                  onOpen={() => onOpenRevision(r.number)}
                />
              ))}
            </tbody>
          </table>
        </div>
      )}
    </section>
  );
}

function HistoryRow({
  app,
  row: r,
  now,
  picked,
  onPick,
  onPeekRelease,
  onOpen,
}: {
  app: string;
  row: RevisionRow;
  now: string;
  picked: boolean;
  onPick: () => void;
  onPeekRelease: (version: string) => void;
  onOpen: () => void;
}) {
  const b = r.benchmarks;

  return (
    <tr className={s.clickRow} data-picked={picked || undefined} onClick={onOpen}>
      <td className={s.colPick} onClick={stopClick}>
        <input
          type="checkbox"
          className={s.checkbox}
          checked={picked}
          onChange={onPick}
          aria-label={`Pick ${r.number} to compare`}
        />
      </td>
      <td>
        <span className={s.cellInline}>
          <a
            className={s.revNumber}
            href={href(revisionsRoutes.revision(app, r.number))}
            onClick={stopClick}
          >
            <Text size="sm" mono weight="heavy">{r.number}</Text>
          </a>
          {r.labels.map((l) => (
            <Tag key={l} tone={l === 'latest' ? 'accent' : 'neutral'} mono>{l}</Tag>
          ))}
        </span>
      </td>
      <td onClick={stopClick}>
        <button
          type="button"
          className={s.inlineBtn}
          onClick={() => onPeekRelease(r.release)}
        >
          {r.release}
        </button>
      </td>
      <td className={s.summaryCell}>
        <div className={s.summaryInline}>
          {r.note ? (
            <span className={s.noteText} title={r.note}>“{r.note}”</span>
          ) : (
            <Text size="xs" tone="tertiary">no note</Text>
          )}
          <span className={s.diffBadge} title={changeLine(r.changes)}>{shortDiffSummary(r)}</span>
          {r.warnings > 0 && (
            <Tag tone="warn">{r.warnings} {r.warnings === 1 ? 'warning' : 'warnings'}</Tag>
          )}
        </div>
      </td>
      <td>
        {r.ingresses.length > 0 ? (
          <span className={s.cellInline} title={`Serving: ${r.ingresses.join(', ')}`}>
            {r.ingresses.slice(0, 2).map((i) => (
              <Tag key={i} tone="accent">{i}</Tag>
            ))}
            {r.ingresses.length > 2 && <Tag>+{r.ingresses.length - 2}</Tag>}
          </span>
        ) : (
          <Text size="xs" tone="tertiary">—</Text>
        )}
      </td>
      <td className={s.end}>
        <Text size="xs" tone="secondary" tnum>
          {r.sessions.pinned}
          {r.sessions.running > 0 && (
            <> · <Text size="xs" tone="warn" weight="medium" tnum>{r.sessions.running} live</Text></>
          )}
        </Text>
      </td>
      <td className={s.end} onClick={stopClick}>
        {b ? (
          <BenchmarkBadge app={app} revision={r.number} benchmarks={b} />
        ) : (
          <Text size="xs" tone="tertiary">—</Text>
        )}
      </td>
      <td className={s.end}>
        <Text size="xs" tone="tertiary">
          <Time form="relative" at={r.publishedAt} now={now} size="xs" />
          {r.publishedBy ? ` · by ${r.publishedBy}` : ''}
        </Text>
      </td>
    </tr>
  );
}

function shortDiffSummary(r: RevisionRow): string {
  const c = r.changes;
  if (c.first) return `the first revision · ${c.added} keys`;
  const parts: string[] = [];
  if (c.added > 0) parts.push(`+${c.added}`);
  if (c.changed > 0) parts.push(`~${c.changed}`);
  if (c.removed > 0) parts.push(`−${c.removed}`);
  if (c.release) {
    parts.push(c.release.files !== undefined ? `${c.release.files} files` : `release ${c.release.from} → ${c.release.to}`);
  }
  return parts.length > 0 ? parts.join(' · ') : changeLine(c);
}

function BenchmarkBadge({
  app,
  revision,
  benchmarks: b,
}: {
  app: string;
  revision: string;
  benchmarks: NonNullable<RevisionRow['benchmarks']>;
}) {
  const total = Math.max(1, b.green + b.yellow + b.red + b.notRun);
  const wGreen = (b.green / total) * 40;
  const wYellow = (b.yellow / total) * 40;
  const wRed = (b.red / total) * 40;
  const wIdle = 40 - wGreen - wYellow - wRed;

  return (
    <a
      className={s.benchPill}
      href={href(routes.appPage(app, 'quality/benchmarks'))}
      aria-label={`benchmarks on ${revision}: ${b.green} green, ${b.yellow} yellow, ${b.red} red, ${b.notRun} not run`}
    >
      <svg className={s.benchBar} viewBox="0 0 40 6" aria-hidden="true">
        {wGreen > 0 && <rect className={s.segOk} x={0} y={0} width={wGreen} height={6} />}
        {wYellow > 0 && <rect className={s.segWarn} x={wGreen} y={0} width={wYellow} height={6} />}
        {wRed > 0 && <rect className={s.segBad} x={wGreen + wYellow} y={0} width={wRed} height={6} />}
        {wIdle > 0 && <rect className={s.segIdle} x={wGreen + wYellow + wRed} y={0} width={wIdle} height={6} />}
      </svg>
      <Text size="xs" tone="ok" tnum>{b.green}✓</Text>
      {b.yellow > 0 && <Text size="xs" tone="warn" tnum>{b.yellow}⚠</Text>}
      {b.red > 0 && <Text size="xs" tone="bad" tnum>{b.red}✕</Text>}
    </a>
  );
}

/** A change's values on one line: before → after; a long list that changed says how many of its items did. */
function ChangeValues({ change: c }: { change: KeyChange }) {
  if (c.kind === 'changed' && isLong(c.after)) {
    return <span className={s.values}><Text size="xs" weight="medium">{changedValue(c.before, c.after)}</Text></span>;
  }
  return (
    <span className={s.values}>
      {c.kind !== 'added' && <Text mono size="xs" tone="tertiary">{shortValue(c.before)}</Text>}
      {c.kind === 'changed' && <Text size="xs" tone="tertiary">→</Text>}
      {c.kind !== 'removed' && <Text mono size="xs" weight="medium">{shortValue(c.after)}</Text>}
    </span>
  );
}

/* ============================================================================
 * COMPARE DRAWER: KEY-LEVEL & FILE-LEVEL DIFF
 * ============================================================================ */
function CompareBody({ app, a, b }: { app: string; a: string; b: string }) {
  const q = useView(['app.revisions.compare', app, a, b], compareLoaders(app, a, b));
  if (q.isPending) return <ViewLoading what="the diff" />;
  if (q.isError) return <ViewFailed what="The diff" error={q.error} source={q.source} />;
  return <CompareDiff view={q.data} />;
}

export function CompareDiff({ view }: { view: CompareView }) {
  const counts = (k: KeyChange['kind']) => view.keys.filter((c) => c.kind === k).length;
  return (
    <div className={s.compareBody}>
      <Text as="p" tone="secondary">
        <Parts>
          <span><Fact>{counts('added')}</Fact> added</span>
          <span><Fact>{counts('changed')}</Fact> changed</span>
          <span><Fact>{counts('removed')}</Fact> removed</span>
          <span>{view.a.release === view.b.release ? <>release <Fact>{view.a.release}</Fact> unchanged</> : <>release <Fact>{view.a.release} → {view.b.release}</Fact></>}</span>
        </Parts>
      </Text>
      {view.keys.length === 0 ? <Text tone="tertiary">the two configurations are the same</Text> : (
        <ul className={s.diff} aria-label="Keys">
          {view.keys.map((c) => <DiffRow key={c.key} change={c} />)}
        </ul>
      )}
      {view.files && (
        <section className={s.subBlock} aria-label="Files">
          <Label as="h3">Files</Label>
          {view.files.length === 0 && <Text size="sm" tone="tertiary">no file changed between the two releases</Text>}
          <ul className={s.files}>
            {view.files.map((f) => (
              <li key={f.path} className={s.file}>
                <span className={cn(s.sign, s[f.kind])} aria-label={MARK[f.kind].word} title={MARK[f.kind].word}>{MARK[f.kind].sign}</span>
                <Text mono size="xs">{f.path}</Text>
                <Text size="xs" tone="tertiary" tnum>+{f.plus} −{f.minus}</Text>
              </li>
            ))}
          </ul>
        </section>
      )}
    </div>
  );
}

function DiffRow({ change: c }: { change: KeyChange }) {
  const long = isLong(c.before) || isLong(c.after);
  const [open, setOpen] = useState(false);
  return (
    <li className={s.diffRow} data-kind={c.kind}>
      <span className={s.diffHead}>
        <span className={cn(s.sign, s[c.kind])} aria-label={MARK[c.kind].word} title={MARK[c.kind].word}>{MARK[c.kind].sign}</span>
        <Text mono size="sm">{c.key}</Text>
        {long && <IconButton size="sm" icon={open ? ChevronDown : ChevronRight} label={open ? `Hide ${c.key}'s values` : `Show ${c.key}'s values`} onClick={() => setOpen((o) => !o)} aria-expanded={open} />}
      </span>
      <span className={s.diffIndent}><ChangeValues change={c} /></span>
      {long && open && (
        <span className={s.diffJson}>
          {c.kind !== 'added' && <JsonInput label="Before" value={jsonOf(c.before)} onChange={() => {}} readOnly lines={Math.min(12, jsonOf(c.before).split('\n').length)} />}
          {c.kind !== 'removed' && <JsonInput label="After" value={jsonOf(c.after)} onChange={() => {}} readOnly lines={Math.min(12, jsonOf(c.after).split('\n').length)} />}
        </span>
      )}
    </li>
  );
}
