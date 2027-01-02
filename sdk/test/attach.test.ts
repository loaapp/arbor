// ctx.attach and an outbox entry's attachments (docs/2026-12-26-design-attachments.md §8): an actor
// offers a file it produced, and the entry it emits names what it offered.
import { describe, expect, it } from 'vitest';

import { actor, bundle } from '../src/index';
import type { OfferedAttachment } from '../src/index';
import type { EffectKind, Host, HostOp } from '../src/runtime';
import type { Json } from '../src/types';

function fakeHost(answer?: (args: Json) => Json) {
  const effects: { kind: EffectKind; payload: Json }[] = [];
  const calls: { op: HostOp; args: Json }[] = [];
  const host: Host = {
    session: JSON.stringify({ id: 's1', params: {}, vars: {}, inputs: {}, labels: {} }),
    agent: JSON.stringify({ id: 'a1', urn: 'app:maker:1', name: 'maker', parentId: '', status: 'running', phase: '', state: {} }),
    participants: '[]',
    effect(kind, payload) {
      effects.push({ kind, payload: JSON.parse(payload) as Json });
      return '{}';
    },
    async call(op, args) {
      const parsed = JSON.parse(args) as Json;
      calls.push({ op, args: parsed });
      if (op === 'blob.attach') {
        const a = parsed as { name: string; mime?: string; ref?: string };
        return JSON.stringify(answer ? answer(parsed) : { ref: a.ref ?? 'art_made', name: a.name, mime: a.mime ?? 'text/plain', bytes: 3 });
      }
      return '{}';
    },
    log() {},
    journal() {},
  };
  return { host, effects, calls };
}

const wire = { seq: 1, id: 'm1', kind: 'user_msg', from: '', payload: { text: 'go' }, deliverAt: '2026-12-27T12:00:00Z', createdAt: '2026-12-27T12:00:00Z', traceContext: '' };

async function run(receive: (ctx: never) => Promise<void> | void, answer?: (args: Json) => Json) {
  const maker = actor('maker', { receive: receive as never });
  const { host, effects, calls } = fakeHost(answer);
  await bundle({ app: 'x', roots: [maker], session: { exposed: [maker] } }).activate<'actor'>('maker', host).receive(JSON.stringify([wire]));
  return { effects, calls };
}

describe('ctx.attach', () => {
  it('sends text as text and bytes as base64, with the name and the type', async () => {
    const { calls } = await run(async (ctx: { attach: (c: unknown, o: unknown) => Promise<OfferedAttachment> }) => {
      await ctx.attach('a,b\n1,2\n', { name: 'report.csv', mime: 'text/csv' });
      await ctx.attach(new Uint8Array([137, 80, 78, 71, 0, 255]), { name: 'chart.png', mime: 'image/png' });
      await ctx.attach(new Uint8Array([]).slice(0), { name: 'x', mime: 'image/png' }).catch(() => undefined);
    });
    expect(calls[0]).toEqual({ op: 'blob.attach', args: { text: 'a,b\n1,2\n', name: 'report.csv', mime: 'text/csv' } });
    expect(calls[1]).toEqual({ op: 'blob.attach', args: { base64: 'iVBORwD/', name: 'chart.png', mime: 'image/png' } });
  });

  it('names a blob of the session by its ref, and answers what the host recorded', async () => {
    let got: OfferedAttachment | undefined;
    const { calls } = await run(async (ctx: { attach: (c: unknown, o: unknown) => Promise<OfferedAttachment> }) => {
      got = await ctx.attach({ ref: 'art_abc' }, { name: 'mine.txt' });
    }, () => ({ ref: 'art_abc', name: 'mine.txt', mime: 'text/plain', bytes: 14 }));
    expect(calls).toEqual([{ op: 'blob.attach', args: { ref: 'art_abc', name: 'mine.txt' } }]);
    expect(got).toEqual({ ref: 'art_abc', name: 'mine.txt', mime: 'text/plain', bytes: 14 });
  });

  it('refuses what cannot be offered before the host is asked', async () => {
    const errors: string[] = [];
    await run(async (ctx: { attach: (c: unknown, o: unknown) => Promise<OfferedAttachment> }) => {
      for (const [c, o] of [
        [42, { name: 'a' }],
        ['x', undefined],
        ['x', { name: '' }],
        ['x', { name: 'a', mime: 5 }],
        [{ ref: '' }, { name: 'a' }],
        [{ ref: 'art_1', extra: 1 }, { name: 'a' }],
        [new Uint8Array([1]), { name: 'a' }],
        ['x', { name: 'a', extra: 1 }],
      ] as [unknown, unknown][]) {
        try {
          await ctx.attach(c, o);
          errors.push('no error');
        } catch (e) {
          errors.push((e as Error).message);
        }
      }
    });
    expect(errors.every((m) => m.startsWith('attach('))).toBe(true);
    expect(errors).toHaveLength(8);
    expect(errors.some((m) => /mime/.test(m))).toBe(true);
  });
});

describe('an entry with attachments', () => {
  it('names the offered files by ref and name; the host fills in the rest', async () => {
    const { effects } = await run(async (ctx: { attach: (c: unknown, o: unknown) => Promise<OfferedAttachment>; emit: (t: string, b: unknown, o?: unknown) => void }) => {
      const a = await ctx.attach('abc', { name: 'a.txt' });
      ctx.emit('reply', { text: 'here' }, { attachments: [a], for: 'p1' });
    });
    expect(effects).toEqual([{ kind: 'emit', payload: { kind: 'reply', payload: { text: 'here' }, for: 'p1', attachments: [{ ref: 'art_made', name: 'a.txt' }] } }]);
  });

  it('refuses a malformed list', async () => {
    const errors: string[] = [];
    await run((ctx: { emit: (t: string, b: unknown, o?: unknown) => void }) => {
      for (const list of [[{ ref: 'art_1' }], [{ name: 'a' }], 'art_1', [null], []] as unknown[]) {
        try {
          ctx.emit('reply', { text: 'x' }, { attachments: list });
          errors.push('no error');
        } catch (e) {
          errors.push((e as Error).message);
        }
      }
    });
    expect(errors.slice(0, 4).every((m) => /attachments/.test(m))).toBe(true);
    expect(errors[4]).toBe('no error'); // an empty list is no attachments
  });
});
