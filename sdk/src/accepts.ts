// What a root accepts on a user message (`.accepts()`, docs/2026-12-26-design-attachments.md §4): the
// media types, how large one attachment may be and how many a message may carry. The node's door
// reads it (domain.AgentDef.Accepts) and holds its own ceiling list of types over it; a root that
// declares none takes no attachments.

/** What a root accepts as attachments on a user message. */
export interface Accepts {
  /** Media types: exact (`'application/pdf'`) or a family (`'image/*'`), lower-case; at least one. */
  types: string[];
  /** The most bytes one attachment may have; absent: the node's upload ceiling. */
  maxBytes?: number;
  /** The most attachments one message may carry, 1 to 32; absent: 32. */
  maxCount?: number;
}

/** One attachment on a user message (`m.body.attachments[i]`): a blob of the session, named by the person's file. */
export interface Attachment {
  /** The blob's ref, as its upload returned it. */
  ref: string;
  /** The person's filename: no path, at most 255 bytes. */
  name: string;
  /** A display hint; the blob's recorded type decides. */
  mime?: string;
}

/**
 * One file an actor offered, as `ctx.attach` answers it and an outbox entry names it
 * (`entry.body.attachments[i]`): the blob's ref, the file's name, and the type and size the node
 * recorded. A participant downloads it from `GET …/artifacts/{ref}` while the blob stays offered.
 */
export interface OfferedAttachment {
  ref: string;
  name: string;
  mime: string;
  bytes: number;
}

/** The wire form of a declaration (domain.AcceptsDecl). */
export interface AcceptsWire {
  types: string[];
  max_bytes?: number;
  max_count?: number;
}

/** The most attachments a message may carry (domain.MaxMessageAttachments). */
export const maxMessageAttachments = 32;

const typePattern = /^[a-z][a-z0-9!#$&^_.+-]*\/([a-z0-9][a-z0-9!#$&^_.+-]*|\*)$/;

/** A declaration as given, checked and copied. Throws on a shape the manifest refuses. */
export function checkAccepts(a: Accepts, at: string): Accepts {
  if (a === null || typeof a !== 'object' || Array.isArray(a)) throw new Error(`${at}: accepts is { types, maxBytes?, maxCount? }`);
  for (const k of Object.keys(a)) {
    if (!['types', 'maxBytes', 'maxCount'].includes(k)) throw new Error(`${at}: unknown field "${k}" (accepts is { types, maxBytes, maxCount })`);
  }
  if (!Array.isArray(a.types) || a.types.some((t) => typeof t !== 'string')) throw new Error(`${at}: types is a list of media types ('image/*', 'application/pdf')`);
  if (a.types.length === 0) throw new Error(`${at}: types names at least one media type; declare no accepts to refuse attachments`);
  const seen = new Set<string>();
  for (const t of a.types) {
    if (t !== t.toLowerCase()) throw new Error(`${at}: ${JSON.stringify(t)} must be lower-case`);
    if (!typePattern.test(t)) throw new Error(`${at}: ${JSON.stringify(t)} is not a media type (type/subtype) or a family (image/*)`);
    if (seen.has(t)) throw new Error(`${at}: ${JSON.stringify(t)} is listed twice`);
    seen.add(t);
  }
  const out: Accepts = { types: [...a.types] };
  if (a.maxBytes !== undefined) {
    if (!Number.isSafeInteger(a.maxBytes) || a.maxBytes < 0) throw new Error(`${at}: maxBytes is a whole number of bytes, 0 or more`);
    out.maxBytes = a.maxBytes;
  }
  if (a.maxCount !== undefined) {
    if (!Number.isInteger(a.maxCount) || a.maxCount < 0 || a.maxCount > maxMessageAttachments) throw new Error(`${at}: maxCount is a whole number from 0 to ${maxMessageAttachments}`);
    out.maxCount = a.maxCount;
  }
  return out;
}

/** A declaration as the manifest carries it. */
export function acceptsWire(a: Accepts): AcceptsWire {
  return { types: [...a.types], ...(a.maxBytes ? { max_bytes: a.maxBytes } : {}), ...(a.maxCount ? { max_count: a.maxCount } : {}) };
}
