/*
 * Releases, a child of Revisions (docs/2026-11-07-design-console-pages.md §3.7.4:
 * `…/revisions/releases` and `…/revisions/releases/{version}`), read-only: a
 * release is a semver on a build, and a revision pins one. It reads
 * view/revisions/releases, …/releases/{v}, plus releases.source and
 * releases.manifest on the live API so operators can inspect both the bundle
 * architecture blueprint and every file's source code in Monaco.
 */
import { useState } from 'react';
import {
  Button, CodeView, CopyButton, Drawer, DrawerBody, DrawerHead, Icon, Label,
  Tag, Text, Time, Title, languageOfPath,
} from '../..';
import { Alert } from '../../icons';
import { cn } from '../../cn';
import { formatBytes, formatRelative } from '../../values/format';
import { useQueryState } from '../../console/query';
import { useView } from '../../data/useView';
import {
  releaseLoaders, releaseManifestLoaders, releaseSourcesLoaders, releasesLoaders,
} from '../../data/revisions';
import type { ReleaseRow, ReleaseView, ReleasesView } from '../../data/revisionsViews';
import { href } from '../../console/paths';
import { ViewFailed, ViewLoading } from '../../console/ViewState';
import { Fact, PEEK, PageHead, Parts, RouteLink, revisionsRoutes } from './RevisionsCommon';
import { ReleaseBlueprint } from './ReleaseBlueprint';
import s from './Revisions.module.css';

const digestOf = (build: string) => build.replace(/^sha256:/, '');
const shortDigest = (build: string) => digestOf(build).slice(0, 8);

export function Releases({ name }: { name: string }) {
  const q = useView(['app.releases', name], releasesLoaders(name));
  if (q.isPending) return <ViewLoading what="the releases" />;
  if (q.isError) return <ViewFailed what="The app's releases" error={q.error} source={q.source} />;
  return <ReleasesBody view={q.data} />;
}

/** The pages' intros (docs/2026-11-07-design-console-pages.md §2, owner review 2026-11-10). */
export const INTRO = 'A release is a version of the app\'s code, built from its project and tagged when it is deployed. A revision pins one release together with a configuration.';
export const RELEASE_INTRO = 'One version of the app\'s code: what it declares and the files it was built from. The revisions that pin it run exactly this.';

export function ReleasesBody({ view }: { view: ReleasesView }) {
  const q = useQueryState();
  const app = view.app.name;
  const open = /^release:(.+)$/.exec(q.get(PEEK) ?? '')?.[1];
  const unpinned = view.releases.filter((r) => r.revisions?.length === 0).length;
  return (
    <div className={s.page}>
      <PageHead
        plate="app.releases"
        eyebrow="App · Releases"
        title={app}
        facts={<>
          <span><Fact>{view.releases.length}</Fact> {view.releases.length === 1 ? 'release' : 'releases'}</span>
          {unpinned > 0 && <span><Fact>{unpinned}</Fact> not in a revision</span>}
          <span>a child of <RouteLink to={revisionsRoutes.list(app)}>Revisions</RouteLink></span>
        </>}
        intro={INTRO}
      />
      <section className={s.revCard} aria-labelledby="rel-list">
        <div className={s.revCardHead}>
          <span className={s.headCluster}>
            <Title level="section" id="rel-list">Releases</Title>
            <Text size="xs" tone="tertiary" tnum>
              {view.releases.length} {view.releases.length === 1 ? 'release' : 'releases'}
              {unpinned > 0 ? ` · ${unpinned} unpinned` : ''}
            </Text>
          </span>
        </div>
        {view.releases.length === 0 ? (
          <div className={s.emptyBox}><Text tone="tertiary">nothing released yet</Text></div>
        ) : (
          <div className={s.releasesWrap}>
            <div className={s.releasesGrid}>
              <div className={s.releasesHead} aria-hidden="true">
                <Label>Release</Label>
                <Label>Pinned in</Label>
                <Label>Changes & declarations</Label>
                <Label>Artifact</Label>
                <span className={s.end}><Label>Built</Label></span>
                <span />
              </div>
              <ol className={s.releases}>
                {view.releases.map((r) => (
                  <ReleaseItem
                    key={r.version}
                    app={app}
                    row={r}
                    now={view.asOf}
                    onOpen={() => q.set({ [PEEK]: `release:${r.version}` })}
                  />
                ))}
              </ol>
            </div>
          </div>
        )}
      </section>
      <ReleaseDrawer app={app} version={open} onClose={() => q.close(PEEK)} />
    </div>
  );
}

/** The revisions pinning a release as links, or "not in a revision", marked. */
function Pinned({ app, revisions }: { app: string; revisions: string[] }) {
  if (revisions.length === 0) return <Tag tone="warn">not in a revision</Tag>;
  return (
    <span className={s.pinned}>
      <Text size="xs" tone="tertiary">in</Text>
      {revisions.map((n, i) => <span key={n}>{i > 0 && ', '}<RouteLink to={revisionsRoutes.revision(app, n)}>{n}</RouteLink></span>)}
    </span>
  );
}

/** What a release declares, in a line. */
function declaresLine(d: NonNullable<ReleaseRow['declares']>): string {
  const part = (word: string, xs: string[]) => (xs.length > 0 ? `${word} ${xs.join(', ')}` : `no ${word}`);
  return [part('roots', d.roots), part('schedules', d.schedules), part('uses', d.uses)].join(' · ');
}

function ReleaseItem({ app, row: r, now, onOpen }: { app: string; row: ReleaseRow; now: string; onOpen: () => void }) {
  const buildMeta = [
    r.bytes !== undefined ? formatBytes(r.bytes) : '',
    r.sdk ? `sdk ${r.sdk}` : '',
  ].filter(Boolean).join(' · ');
  const declares = r.declares ? declaresLine(r.declares) : undefined;
  return (
    <li className={s.rel}>
      <span className={s.relVersion}>
        <button type="button" className={s.versionButton} onClick={onOpen} aria-label={`Open release ${r.version}`}>
          <Text size="sm" weight="medium" mono>{r.version}</Text>
        </button>
      </span>
      <span className={s.relPinned}>
        {r.revisions ? <Pinned app={app} revisions={r.revisions} /> : <Text size="xs" tone="tertiary">—</Text>}
      </span>
      <span className={s.relMain}>
        <span className={s.relSummaryLine}>
          {r.contractChanged && <Tag tone="warn">contract changed</Tag>}
          {(r.change || r.declares)
            ? <span className={s.noteText}>{r.change ? r.change.line : 'the first release'}</span>
            : <Text size="xs" tone="tertiary">—</Text>}
        </span>
        {declares && (
          <span className={s.declaresWhisper} title={declares}>{declares}</span>
        )}
      </span>
      <span className={s.relBuild}>
        <Tag mono>{shortDigest(r.build)}</Tag>
        {buildMeta && <Text size="xs" tone="tertiary" tnum>{buildMeta}</Text>}
      </span>
      <span className={s.revWhen}>
        {r.at && <Time form="relative" at={r.at} now={now} size="xs" />}
        {r.by && <Text size="xs" tone="tertiary">{r.at ? ' · ' : ''}by {r.by}</Text>}
      </span>
      <span className={s.relAction}>
        <a className={s.ghostLinkBtn} href={href(revisionsRoutes.release(app, r.version))} aria-label={`Browse ${r.version} source`}>
          Code →
        </a>
      </span>
    </li>
  );
}

/* A release: the drawer stops at the file list; the page mounts the Split Monaco Source Explorer. */

export function ReleaseDrawer({ app, version, onClose }: { app: string; version?: string; onClose: () => void }) {
  return (
    <Drawer open={!!version} onClose={onClose}>
      {version && (
        <>
          <DrawerHead kind="Release" title={version} page={{ href: href(revisionsRoutes.release(app, version)) }} />
          <DrawerBody><ReleaseDrawerBody app={app} version={version} /></DrawerBody>
        </>
      )}
    </Drawer>
  );
}

export function ReleaseDrawerBody({ app, version }: { app: string; version: string }) {
  const q = useView(['app.release', app, version], releaseLoaders(app, version));
  if (q.isPending) return <ViewLoading what={`release ${version}`} />;
  if (q.isError) return <ViewFailed what={`Release ${version}`} error={q.error} source={q.source} />;
  return <ReleaseSummary view={q.data} />;
}

/** The release's declarations and files: compact in the drawer, split Monaco Source Explorer on the page. */
export function ReleaseSummary({ view, sources, inPage }: { view: ReleaseView; sources?: boolean; inPage?: boolean }) {
  const r = view.release;
  const app = view.app.name;
  const manifestQuery = useView(['app.release.manifest', app, r.version], releaseManifestLoaders(app, r.version));
  const m = view.manifest ?? (manifestQuery.isSuccess ? manifestQuery.data : undefined);

  return (
    <div className={s.releaseBody}>
      {!inPage && (
        <>
          <Text as="p" tone="secondary">
            <Parts>
              {r.at && <span>built <Fact>{formatRelative(new Date(r.at), new Date(view.asOf))}</Fact>{r.by && <> by <Fact>{r.by}</Fact></>}</span>}
              <span className={s.factTag}>build <Text mono size="xs" tone="secondary">{shortDigest(r.build)}</Text></span>
              {r.sdk && <span>sdk <Fact>{r.sdk}</Fact></span>}
              {r.bytes !== undefined && <span><Fact>{formatBytes(r.bytes)}</Fact></span>}
              {r.revisions && <span><Pinned app={app} revisions={r.revisions} /></span>}
              {view.previous && <span>after <Fact>{view.previous}</Fact></span>}
            </Parts>
          </Text>
          {(r.change || r.contractChanged) && (
            <Text as="p" size="sm" tone="secondary">
              {r.change?.line}
              {r.contractChanged && <> · <Text size="sm" tone="warn">its contract changed: clients bound to the previous one need the new package</Text></>}
            </Text>
          )}
        </>
      )}
      {m && <ReleaseBlueprint manifest={m} />}
      {sources ? (
        <ReleaseSourceExplorer view={view} />
      ) : (
        <section className={s.drawerFilesCard} aria-label="Files">
          <div className={s.drawerFilesHead}>
            <Label as="h3">Files{view.previous ? ` · against ${view.previous}` : ''}</Label>
            <a className={s.ghostLinkBtn} href={href(revisionsRoutes.release(app, r.version))}>Open in code viewer →</a>
          </div>
          <ul className={s.files}>
            {view.files.map((f) => <DrawerFileRow key={f.path} file={f} />)}
          </ul>
        </section>
      )}
    </div>
  );
}

const FILE_MARK = { added: '+', changed: '~', removed: '−' } as const;

function DrawerFileRow({ file: f }: { file: ReleaseView['files'][number] }) {
  return (
    <li className={s.file}>
      <span className={cn(s.sign, f.change && s[f.change])} aria-label={f.change ?? 'unchanged'} title={f.change ?? 'unchanged'}>
        {f.change ? FILE_MARK[f.change] : ''}
      </span>
      <Text mono size="xs" truncate>{f.path}</Text>
      <Text size="xs" tone="tertiary" tnum>{formatBytes(f.bytes)}{f.change ? ` · +${f.plus ?? 0} −${f.minus ?? 0}` : ''}</Text>
    </li>
  );
}

function defaultFilePath(files: ReleaseView['files'], entry?: string): string | undefined {
  if (files.length === 0) return undefined;
  if (entry && files.some((f) => f.path === entry)) return entry;
  const canonical = files.find((f) => f.path === 'app.ts' || f.path === 'index.ts');
  if (canonical) return canonical.path;
  const changed = files.find((f) => f.change && f.change !== 'removed');
  if (changed) return changed.path;
  return files[0]!.path;
}

function ReleaseSourceExplorer({ view }: { view: ReleaseView }) {
  const q = useQueryState();
  const app = view.app.name;
  const r = view.release;
  const sourcesQuery = useView(['app.release.source', app, r.version], releaseSourcesLoaders(app, r.version));
  const remoteFiles = sourcesQuery.isSuccess ? sourcesQuery.data.files : undefined;
  const entry = sourcesQuery.isSuccess ? sourcesQuery.data.entry : undefined;

  const requested = q.get('file');
  const activePath = (requested && view.files.some((f) => f.path === requested))
    ? requested
    : defaultFilePath(view.files, entry);
  const activeFile = view.files.find((f) => f.path === activePath);
  const activeSource = activeFile ? (activeFile.source ?? remoteFiles?.[activeFile.path]) : undefined;
  const langInfo = languageOfPath(activeFile?.path);

  const [wrapByExt, setWrapByExt] = useState<Record<string, boolean>>({});
  const wrapKey = activeFile?.path ?? '';
  const isWrapped = wrapByExt[wrapKey] ?? true;

  const lineCount = activeSource !== undefined
    ? Math.max(16, Math.min(30, activeSource.split('\n').length + 2))
    : 16;

  return (
    <section className={s.revCard} aria-label="Files">
      <div className={s.revCardHead}>
        <span className={s.headCluster}>
          <Title level="section">Files</Title>
          <Text size="xs" tone="tertiary" tnum>
            {view.files.length} {view.files.length === 1 ? 'file' : 'files'}
            {r.bytes !== undefined ? ` · ${formatBytes(r.bytes)}` : ''}
            {view.previous ? ` · against ${view.previous}` : ''}
          </Text>
          {entry && <Tag mono>entry {entry}</Tag>}
        </span>
        {activeFile && (
          <span className={s.headCluster}>
            <Text mono size="xs" weight="medium">{activeFile.path}</Text>
            <Tag mono>{langInfo.language}</Tag>
            {activeSource !== undefined && (
              <Text size="xs" tone="tertiary" tnum>{activeSource.split('\n').length} lines · {formatBytes(activeFile.bytes)}</Text>
            )}
            {activeSource !== undefined && (
              <Button
                size="sm"
                variant="tertiary"
                onClick={() => setWrapByExt((prev) => ({ ...prev, [wrapKey]: !isWrapped }))}
              >
                {isWrapped ? 'No wrap' : 'Wrap'}
              </Button>
            )}
            {activeSource !== undefined && (
              <CopyButton text={activeSource} label={`Copy ${activeFile.path}`} />
            )}
          </span>
        )}
      </div>

      {view.files.length === 0 ? (
        <div className={s.emptyBox}><Text tone="tertiary">This release contains no source files.</Text></div>
      ) : (
        <div className={s.sourceWorkbench}>
          <div className={s.explorerPane}>
            <ul className={s.explorerList}>
              {view.files.map((f) => {
                const active = f.path === activePath;
                return (
                  <li key={f.path} className={s.explorerItem}>
                    <button
                      type="button"
                      className={cn(s.explorerBtn, active && s.explorerBtnActive)}
                      aria-label={`${f.path} source`}
                      aria-current={active ? 'true' : undefined}
                      onClick={() => q.set({ file: f.path }, { replace: true })}
                    >
                      <span className={cn(s.sign, f.change && s[f.change])} aria-label={f.change ?? 'unchanged'} title={f.change ?? 'unchanged'}>
                        {f.change ? FILE_MARK[f.change] : ''}
                      </span>
                      <span className={s.explorerPath}>
                        <Text mono size="xs" weight={active ? 'medium' : 'normal'} truncate>{f.path}</Text>
                      </span>
                      <span className={s.explorerMeta}>
                        <Text size="xs" tone="tertiary" tnum>
                          {formatBytes(f.bytes)}{f.change ? ` · +${f.plus ?? 0} −${f.minus ?? 0}` : ''}
                        </Text>
                      </span>
                    </button>
                  </li>
                );
              })}
            </ul>
          </div>

          <div className={s.viewerPane}>
            {activeFile && activeSource !== undefined ? (
              <CodeView
                key={activeFile.path}
                frameless
                label={`${activeFile.path} source`}
                path={activeFile.path}
                value={activeSource}
                lines={lineCount}
                wrap={isWrapped}
              />
            ) : sourcesQuery.isPending ? (
              <div className={s.viewerEmpty}>
                <Text size="sm" tone="tertiary">Loading bundle source…</Text>
              </div>
            ) : (
              <div className={s.viewerEmpty}>
                <Text size="sm" tone="tertiary">
                  {activeFile?.change === 'removed'
                    ? `${activeFile.path} was removed in this release.`
                    : 'Source text was not stored with this build.'}
                </Text>
              </div>
            )}
          </div>
        </div>
      )}
    </section>
  );
}

/* The release's page. */

export function Release({ name, version }: { name: string; version: string }) {
  const q = useView(['app.release', name, version], releaseLoaders(name, version));
  if (q.isPending) return <ViewLoading what={`release ${version}`} />;
  if (q.isError) return <ViewFailed what={`Release ${version}`} error={q.error} source={q.source} />;
  return <ReleaseBody view={q.data} />;
}

export function ReleaseBody({ view }: { view: ReleaseView }) {
  const app = view.app.name;
  const r = view.release;
  return (
    <div className={s.page}>
      <PageHead
        plate="app.release"
        eyebrow="App · Release"
        title={r.version}
        marks={(r.revisions || r.contractChanged) ? (
          <>
            {r.revisions && <Pinned app={app} revisions={r.revisions} />}
            {r.contractChanged && <Tag tone="warn">contract changed</Tag>}
          </>
        ) : undefined}
        facts={<>
          <span>of <Fact>{app}</Fact></span>
          <span>in <RouteLink to={revisionsRoutes.releases(app)}>Releases</RouteLink></span>
          {r.at && <span>built <Fact>{formatRelative(new Date(r.at), new Date(view.asOf))}</Fact>{r.by && <> by <Fact>{r.by}</Fact></>}</span>}
          <span>build <Text mono size="xs" tone="secondary">{shortDigest(r.build)}</Text></span>
          {r.bytes !== undefined && <span><Fact>{formatBytes(r.bytes)}</Fact></span>}
          {r.sdk && <span>sdk <Fact>{r.sdk}</Fact></span>}
          {view.previous && <span>after <Fact>{view.previous}</Fact></span>}
        </>}
        intro={RELEASE_INTRO}
      />
      {(r.change || r.contractChanged) && (
        <div className={cn(s.statusRibbon, r.contractChanged && s.warnRibbon)}>
          {r.contractChanged && <span className={s.warnIcon}><Icon icon={Alert} size="sm" /></span>}
          {r.change && <Text size="sm" tone="secondary">{r.change.line}</Text>}
          {r.change && r.contractChanged && <Text size="sm" tone="tertiary">·</Text>}
          {r.contractChanged && (
            <Text size="sm" tone="warn">
              Contract changed: clients bound to the previous release need the updated package.
            </Text>
          )}
        </div>
      )}
      <ReleaseSummary view={view} sources inPage />
    </div>
  );
}
