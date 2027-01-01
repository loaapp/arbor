// What a root accepts on a user message (`.accepts()`, docs/2026-12-26-design-attachments.md §4): a
// declaration the manifest carries and the node's door reads. Declaring none refuses attachments.
import { describe, expect, it } from 'vitest';

import { actor, agent, bundle, extend, type Payloads } from '../src/index';

describe('accepts()', () => {
  it('lands on the manifest for an agent and an actor, in the wire names', () => {
    const front = agent('front', { instructions: 'help' }).accepts({ types: ['image/*', 'application/pdf'], maxBytes: 8 << 20, maxCount: 5 });
    const desk = actor('desk', { receive: () => {} }).accepts({ types: ['text/plain'] });
    const m = bundle({ app: 'a', roots: [front, desk], session: { exposed: [front, desk] } }).manifest();
    expect(m.agents['front']!.accepts).toEqual({ types: ['image/*', 'application/pdf'], max_bytes: 8388608, max_count: 5 });
    expect(m.agents['desk']!.accepts).toEqual({ types: ['text/plain'] });
  });

  it('is absent when not called (the root takes no attachments), and survives extend()', () => {
    const plain = agent('plain', { instructions: 'x' });
    const taking = plain.accepts({ types: ['image/png'] });
    const m = bundle({ app: 'a', roots: [plain, extend(taking, { name: 'copy' })], session: { exposed: [plain] } }).manifest();
    expect(m.agents['plain']!.accepts).toBeUndefined();
    expect(m.agents['copy']!.accepts).toEqual({ types: ['image/png'] });
  });

  it('refuses a second call and a bad shape', () => {
    const a = agent('a', { instructions: 'x' }).accepts({ types: ['image/*'] });
    expect(() => a.accepts({ types: ['image/png'] })).toThrow(/called twice/);
    expect(() => agent('b').accepts({} as never)).toThrow(/types/);
    expect(() => agent('b').accepts({ types: [] })).toThrow(/at least one/);
    expect(() => agent('b').accepts({ types: ['image'] })).toThrow(/media type/);
    expect(() => agent('b').accepts({ types: ['*/*'] })).toThrow(/media type/);
    expect(() => agent('b').accepts({ types: ['Image/PNG'] })).toThrow(/lower-case/);
    expect(() => agent('b').accepts({ types: ['image/png', 'image/png'] })).toThrow(/twice/);
    expect(() => agent('b').accepts({ types: ['image/png'], maxBytes: -1 })).toThrow(/maxBytes/);
    expect(() => agent('b').accepts({ types: ['image/png'], maxCount: 33 })).toThrow(/maxCount/);
    expect(() => agent('b').accepts({ types: ['image/png'], maxCount: 1.5 })).toThrow(/maxCount/);
    expect(() => actor('c').accepts({ types: ['image/png'], size: 1 } as never)).toThrow(/unknown field "size"/);
  });

  it('types the user message body with attachments', () => {
    const body: Payloads['user_msg'] = { text: 'look', attachments: [{ ref: 'art_1', name: 'a.png', mime: 'image/png' }] };
    expect(body.attachments![0]!.name).toBe('a.png');
    // @ts-expect-error the old field is gone
    const old: Payloads['user_msg'] = { text: 'x', artifacts: ['art_1'] };
    expect(old).toBeDefined();
  });
});
