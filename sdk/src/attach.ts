// What an actor offers: `ctx.attach` stores a file it produced (or names a blob of the session) and
// offers it to the session's participants; an entry it emits names what it offered
// (`ctx.emit(type, body, { attachments })`). docs/2026-12-26-design-attachments.md §8.

import type { OfferedAttachment } from './accepts';
import type { Json, JsonResult } from './types';

/** What `ctx.attach` is given: text, bytes, or the ref of a blob of this session. */
export type AttachContent = string | Uint8Array | { readonly ref: string };

/** `ctx.attach`'s options: the file's name (no path) and the type of bytes or text given. */
export interface AttachOptions {
  /** The file's name as a person sees it: `report.csv`. Required; the node keeps the last path element. */
  name: string;
  /** The media type. Required for bytes; text is `text/plain` unless stated; a ref's is the blob's own. */
  mime?: string;
}

/** The host op behind `ctx.attach`, as the SDK's `call` makes it. */
export type AttachCall = (op: 'blob.attach', args: JsonResult) => Promise<Json>;

const b64 = 'ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/';

/** Standard base64 (RFC 4648, padded) of bytes; the sandbox has no `btoa`. */
export function base64Of(bytes: Uint8Array): string {
  let out = '';
  for (let i = 0; i < bytes.length; i += 3) {
    const a = bytes[i]!;
    const b = i + 1 < bytes.length ? bytes[i + 1]! : 0;
    const c = i + 2 < bytes.length ? bytes[i + 2]! : 0;
    out += b64[a >> 2]! + b64[((a & 3) << 4) | (b >> 4)]!;
    out += i + 1 < bytes.length ? b64[((b & 15) << 2) | (c >> 6)]! : '=';
    out += i + 2 < bytes.length ? b64[c & 63]! : '=';
  }
  return out;
}

/** `ctx.attach`: checks its arguments (an error that starts `attach(`), then asks the host. */
export function attachOf(call: AttachCall): (content: AttachContent, opts: AttachOptions) => Promise<OfferedAttachment> {
  return async (content, opts) => {
    if (opts === null || typeof opts !== 'object' || Array.isArray(opts)) throw new Error("attach(content, { name, mime? }): the options name the file: { name: 'report.csv' }");
    for (const k of Object.keys(opts)) {
      if (k !== 'name' && k !== 'mime') throw new Error(`attach(content, { name, mime? }): unknown option "${k}"`);
    }
    if (typeof opts.name !== 'string' || opts.name.trim() === '') throw new Error("attach(content, { name }): name the file, 'report.csv'");
    if (opts.mime !== undefined && (typeof opts.mime !== 'string' || !opts.mime.includes('/'))) throw new Error("attach(content, { mime }): mime is a media type, 'image/png'");
    const args: { [k: string]: JsonResult } = {};
    if (typeof content === 'string') {
      args['text'] = content;
    } else if (content instanceof Uint8Array) {
      if (opts.mime === undefined) throw new Error("attach(bytes, { name, mime }): bytes need their media type, 'image/png'");
      args['base64'] = base64Of(content);
    } else if (content !== null && typeof content === 'object' && !Array.isArray(content)) {
      const keys = Object.keys(content);
      const ref = (content as { ref?: unknown }).ref;
      if (keys.length !== 1 || typeof ref !== 'string' || ref === '') throw new Error('attach({ ref }, { name }): a blob of this session is { ref: "art_…" }');
      args['ref'] = ref;
    } else {
      throw new Error('attach(content, { name }): content is text, bytes (a Uint8Array) or { ref } of a blob of this session');
    }
    args['name'] = opts.name;
    if (opts.mime !== undefined) args['mime'] = opts.mime;
    return (await call('blob.attach', args)) as unknown as OfferedAttachment;
  };
}

/** The wire form of an entry's `attachments` option: each file's ref and name (the host adds the type and the size). Throws on a list that is not one. */
export function attachmentsWire(list: readonly OfferedAttachment[]): { ref: string; name: string }[] {
  if (!Array.isArray(list)) throw new Error('emit(type, body, { attachments }): attachments is the list ctx.attach returned');
  return list.map((a, i) => {
    if (a === null || typeof a !== 'object' || typeof a.ref !== 'string' || a.ref === '' || typeof a.name !== 'string' || a.name === '') {
      throw new Error(`emit(type, body, { attachments }): attachments[${i}] is what ctx.attach returned, { ref, name, … }`);
    }
    return { ref: a.ref, name: a.name };
  });
}
