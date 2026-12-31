/*
 * Structured bundle specification parsed from a node's capability sheet
 * (`sheet.markdown` via `useAboutParts`). Shared by `App › Overview` (Spec Rail
 * & inspector drawers) and `AppBlueprint` (the visual architecture diagram).
 */
import type { ActorKind } from '../..';
import { actorKind } from '../../data/api/words';
import type { AppOverviewView } from '../../data/appViews';
import type { SheetRow, SheetSection } from '../../data/sheet';
import type { useAboutParts } from './aboutParts';

export type AboutParts = NonNullable<ReturnType<typeof useAboutParts>>;

export interface ParsedActor {
  name: string;
  kind: ActorKind;
  instanced: boolean;
  place: string;
  isRoot: boolean;
  exposed: boolean;
  spawnedBy?: string;
  peers: string[];
  description?: string;
  instructions?: string;
  model?: string;
  participants?: string;
  approvers: { role: string; tools: string[] }[];
  prompts: { name: string; source: string }[];
  children: ParsedActor[];
}

export interface ParsedRole {
  name: string;
  raw: string;
  principal: boolean;
  selfJoin: boolean;
  joinsAt?: string;
  approves: string[];
  admits?: string;
  summary: string;
}

export interface ParsedBundle {
  readme: string;
  roles: ParsedRole[];
  actors: ParsedActor[];
  roots: ParsedActor[];
  flatTree: { actor: ParsedActor; depth: number; last: boolean }[];
  budget: string;
  partition: string;
  labels: { name: string; type: string }[];
  requirementsMet: boolean;
  unmetCount: number;
  requirementsRows: SheetRow[];
  requirementsProse: string;
  configOverrides: SheetRow[];
  prompts: SheetRow[];
}

function cleanReadme(raw: string, appName: string): string {
  const lines = raw.trim().split('\n');
  if (lines.length > 0) {
    const first = lines[0]!.trim();
    const m = /^#{1,4}\s+(.+)$/.exec(first);
    if (m && m[1]!.trim().toLowerCase() === appName.toLowerCase()) {
      return lines.slice(1).join('\n').trim();
    }
  }
  return raw.trim();
}

function parseRole(row: SheetRow): ParsedRole {
  const parts = row.text.split(' · ').map((s) => s.trim()).filter(Boolean);
  const principal = parts.some((p) => p === 'principal');
  const selfJoin = parts.some((p) => p === 'self join');
  let joinsAt: string | undefined;
  let approves: string[] = [];
  let admits: string | undefined;

  for (const p of parts) {
    const jm = /joins any session at ([a-z0-9_-]+)/i.exec(p);
    if (jm) joinsAt = jm[1]!;
    const am = /^approves (.+)$/i.exec(p);
    if (am) approves = am[1]!.split(/\s*(?:,|\band\b)\s*/).map((x) => x.trim()).filter(Boolean);
    const adm = /^admits (.+)$/i.exec(p);
    if (adm) admits = adm[1]!.trim();
  }

  const tags: string[] = [];
  if (principal) tags.push('principal');
  if (selfJoin) tags.push('self-join');
  if (joinsAt) tags.push(`joins @ ${joinsAt}`);
  if (approves.length > 0) tags.push(`approves ${approves.length} ${approves.length === 1 ? 'tool' : 'tools'}`);
  if (tags.length === 0 && admits) tags.push(`admits ${admits}`);

  return {
    name: row.label,
    raw: row.text,
    principal,
    selfJoin,
    ...(joinsAt ? { joinsAt } : {}),
    approves,
    ...(admits ? { admits } : {}),
    summary: tags.join(' · ') || row.text,
  };
}

export function parseBundle(view: Pick<AppOverviewView, 'head'>, parts: AboutParts): ParsedBundle {
  const findSec = (title: string): SheetSection | undefined => parts.under.find((x) => x.title === title);
  const sessionSec = findSec('A session');
  const needsSec = findSec('Needs');
  const configSec = findSec('Configuration');
  const promptsSec = findSec('Prompts');

  const roles = (parts.people?.rows ?? [])
    .filter((r) => !r.label.toLowerCase().startsWith('exposed '))
    .map(parseRole);

  const promptRows = promptsSec?.rows ?? [];

  const byName = new Map<string, ParsedActor>();
  for (const r of parts.actors) {
    const cell = (k: string) => r.cells.find((c) => c.key === k)?.value;
    const kind = actorKind(cell('kind') ?? 'agent');
    const instanced = r.cells.some((c) => c.key === 'instance' && c.value === 'key');
    const place = cell('place') ?? r.text;
    const sm = /spawned by ([a-z0-9_-]+)/i.exec(place);
    const spawnedBy = sm ? sm[1]! : undefined;
    const peersRaw = cell('peers') ?? (/may send to ([^·]+)/i.exec(r.text)?.[0]);
    const pm = peersRaw ? /may send to (.+)$/i.exec(peersRaw) : null;
    const peers = pm ? pm[1]!.split(/\s*(?:,|\band\b)\s*/).map((x) => x.trim()).filter(Boolean) : [];
    const description = parts.described.get(r.label) ?? cell('description');
    const instructions = cell('instructions');
    const approvers = roles
      .filter((role) => role.joinsAt === r.label && role.approves.length > 0)
      .map((role) => ({ role: role.name, tools: role.approves }));
    const boundPrompts = promptRows
      .filter((pr) => pr.label === r.label || pr.label.startsWith(`${r.label}.`))
      .map((pr) => ({ name: pr.label, source: pr.text }));

    byName.set(r.label, {
      name: r.label,
      kind,
      instanced,
      place,
      isRoot: !spawnedBy,
      exposed: /exposed/i.test(place),
      ...(spawnedBy ? { spawnedBy } : {}),
      peers,
      ...(description ? { description } : {}),
      ...(instructions ? { instructions } : {}),
      ...(cell('model') ? { model: cell('model')! } : {}),
      ...(cell('participants') ? { participants: cell('participants')! } : {}),
      approvers,
      prompts: boundPrompts,
      children: [],
    });
  }

  const roots: ParsedActor[] = [];
  for (const actor of byName.values()) {
    if (actor.spawnedBy && byName.has(actor.spawnedBy)) {
      byName.get(actor.spawnedBy)!.children.push(actor);
    } else {
      roots.push(actor);
    }
  }

  const flatTree: { actor: ParsedActor; depth: number; last: boolean }[] = [];
  const walk = (nodes: ParsedActor[], depth: number) => {
    nodes.forEach((node, idx) => {
      flatTree.push({ actor: node, depth, last: idx === nodes.length - 1 });
      if (node.children.length > 0) walk(node.children, depth + 1);
    });
  };
  walk(roots, 0);

  const budgetRow = sessionSec?.rows.find((r) => r.label === 'budget')
    ?? configSec?.rows.find((r) => r.label.includes('budget'));
  const budgetMatch = budgetRow ? /\$[0-9.]+/.exec(budgetRow.text) : null;
  const budget = budgetMatch ? `${budgetMatch[0]} / session` : budgetRow ? budgetRow.text : 'No cap';

  const partRow = sessionSec?.rows.find((r) => r.label === 'partition');
  const partition = !partRow || /^none\b/i.test(partRow.text) ? 'Unpartitioned' : partRow.text;

  const labels = (sessionSec?.rows ?? [])
    .filter((r) => r.label.startsWith('label '))
    .map((r) => ({ name: r.label.slice('label '.length), type: r.text }));

  const reqRows = needsSec?.rows ?? [];
  const unmetCount = reqRows.filter((r) => r.ok === false).length;

  const configOverrides = (configSec?.rows ?? []).filter((r) => r.label !== 'everything else');

  return {
    readme: cleanReadme(parts.rest, view.head.name),
    roles,
    actors: [...byName.values()],
    roots,
    flatTree,
    budget,
    partition,
    labels,
    requirementsMet: unmetCount === 0,
    unmetCount,
    requirementsRows: reqRows,
    requirementsProse: needsSec?.prose ?? '',
    configOverrides,
    prompts: promptRows,
  };
}
