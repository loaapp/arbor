// Rich model exchange artifacts and production-density tool payloads for the
// support-main mock session (steps 5..N). Steps 1..4 intentionally omit kept
// exchanges so step 4 continues to exercise the `NotKept` tunable notice.
import type {
  ExchangeItem, LedgerStepDetail, LedgerStepDetailRead, ModelCallRead, ModelExchange, RecordedCallRead, SessionLedgerView, StepTrace,
} from '../ledgerViews';

export const SUPPORT_EXCHANGE_PREFIX = 'art_support_';

const PROMPTS: Record<string, string> = {
  front: [
    'You are front, the customer-facing support coordinator for Arbor Care.',
    '',
    'Operating contract:',
    '1. Principal isolation: Once bound to an external customer principal (e.g. Ana), refuse inbound messages from internal employee roles at the inbox door and act solely on the bound customer\'s orders connection.',
    '2. Delegation topology:',
    '   - Spawn or message `triage` for intent classification, KB retrieval, and durable customer memory.',
    '   - Spawn `lookup-order` when a parcel exceeds 48h without a carrier scan; live carrier traces require human operator approval.',
    '   - Spawn `draft-reply` for multi-policy summaries, and bind `@root:archivist` whenever a child actor faults or a turn settles.',
    '3. Keep replies concise, factual, and warm. Never fabricate tracking scans or promise refunds before carrier confirmation.',
  ].join('\n'),
  triage: [
    'You are triage, the background classification and policy-retrieval agent for Arbor Care.',
    '',
    'Responsibilities:',
    '- Inspect customer order history (`read_history`) and query the shipping/returns knowledge base (`search_kb`).',
    '- Run `classify_intent` once order IDs and symptoms are known, attach structured topic labels, and persist durable facts with `memory.remember`.',
    '- Report structured findings back to `front` via `child_report` without messaging the customer outbox directly.',
  ].join('\n'),
  'draft-reply': [
    'You are draft-reply, a short-lived synthesis worker spawned by `front`.',
    '',
    'Given an order ID, tone target, and active carrier hold status, you MUST invoke `submit_draft` with a structured customer update and citation list (`tool_choice = required`). Do not answer with plain text alone.',
  ].join('\n'),
};

const ACTOR_TOOLS: Record<string, { name: string; description: string }[]> = {
  front: [
    { name: 'reply_customer', description: 'Write a customer-visible message to the session outbox' },
    { name: 'spawn_actor', description: 'Spawn a supervised child actor (triage, lookup-order, draft-reply) with an initial message' },
    { name: 'send_actor', description: 'Send a typed message to a running child or bound peer actor' },
    { name: 'bind_peer', description: 'Bind and subscribe to a root or peer actor address (e.g. @root:archivist)' },
    { name: 'order_history', description: 'Read order status, line items, and warehouse scan history via the customer orders connection' },
    { name: 'search_kb', description: 'Semantic + keyword search over shipping, carrier-trace, and refund runbooks' },
    { name: 'set_label', description: 'Attach an operational routing label (channel, topic, priority) to the session' },
  ],
  triage: [
    { name: 'read_history', description: 'Fetch customer account tier, order count, and recent order IDs' },
    { name: 'search_kb', description: 'Retrieve policy excerpts and SLA thresholds from the support knowledge base' },
    { name: 'classify_intent', description: 'Score intent taxonomy and confidence for routing and eval grading' },
    { name: 'remember_note', description: 'Persist a keyed fact into actor working memory (`memory.remember`)' },
    { name: 'send_report', description: 'Emit `child_report` back to parent `front` with structured triage findings' },
    { name: 'set_label', description: 'Set session topic or severity label' },
  ],
  'draft-reply': [
    { name: 'submit_draft', description: 'Return the structured customer reply draft and policy citations to `front` (required)' },
    { name: 'search_kb', description: 'Look up policy phrasing or carrier SLA language' },
  ],
};

function richToolPayload(step: number, tool: string, args: unknown, result: unknown): { arguments: unknown; result?: unknown } {
  switch (tool) {
    case 'read_history':
      return {
        arguments: { customer: 'Ana', lookback_days: 90, include_line_items: true },
        result: {
          customer_id: 'c_1042',
          name: 'Ana Morales',
          tier: 'standard',
          orders_count: 3,
          latest_order: {
            id: 'A-20481',
            placed_at: '2026-11-03T14:22:10Z',
            carrier: 'UPS Ground',
            status: 'in_transit_delayed',
            promised_by: '2026-11-06',
          },
          prior_orders: ['A-19804', 'A-18412'],
        },
      };
    case 'search_kb': {
      const q = (args as { query?: string } | undefined)?.query ?? 'carrier trace';
      return {
        arguments: { query: q, collection: 'shipping-ops-v4', top_k: 2, min_score: 0.72 },
        result: {
          query: q,
          hits: [
            {
              doc_id: 'kb.shipping.late-delivery',
              score: 0.94,
              title: 'Late Delivery & Hub Delay Handling',
              rule: 'If a parcel has no scan for >36h past its hub departure window, open a carrier trace before offering replacement.',
            },
            {
              doc_id: 'kb.shipping.carrier-trace',
              score: 0.89,
              title: 'Carrier Trace Approval Gate',
              rule: 'Live carrier API trace filings (`lookup_order`) hold for operator approval and notify the customer by email when the parcel scans.',
            },
          ],
        },
      };
    }
    case 'classify_intent':
      return {
        arguments: { text: 'order not arrived, A-20481', channel: 'web', candidate_labels: ['order-status', 'refund-dispute', 'address-change', 'damaged-item'] },
        result: {
          intent: 'order-status',
          confidence: 0.92,
          scores: { 'order-status': 0.92, 'refund-dispute': 0.05, 'address-change': 0.02, 'damaged-item': 0.01 },
          entities: { order_id: 'A-20481', symptom: 'stalled_in_transit' },
          recommended_workflow: 'spawn_lookup_order',
        },
      };
    case 'fetch_customer':
      return {
        arguments: { customer: 'Ana', fields: ['id', 'tier', 'email_verified', 'shipping_region'] },
        result: {
          id: 'c_1042',
          tier: 'standard',
          email_verified: true,
          shipping_region: 'US-Midwest',
          notification_prefs: { email_on_carrier_scan: true, sms: false },
        },
      };
    case 'lookup_order':
      return {
        arguments: {
          order: 'A-20481',
          customer_id: 'c_1042',
          carrier: 'ups',
          tracking: '1Z999AA10123456784',
          action: 'open_carrier_trace',
        },
        ...(result !== undefined ? { result } : {}),
      };
    case 'order_history':
      return {
        arguments: { order: 'A-20481', include_scans: true, principal: 'Ana' },
        ...(result !== undefined ? {
          result: {
            order: 'A-20481',
            placed: '2026-11-03T14:22:10Z',
            status: 'in_transit',
            carrier: 'UPS Ground',
            tracking: '1Z999AA10123456784',
            items: [{ sku: 'ARB-4410', name: 'Field Sensor Kit (Rev C)', qty: 1, unit_usd: 148.0 }],
            scans: [
              { at: '2026-11-03T19:08:00Z', hub: 'Columbus, OH', event: 'Origin scan' },
              { at: '2026-11-04T06:41:00Z', hub: 'Louisville, KY', event: 'Arrival scan' },
              { at: '2026-11-05T03:14:00Z', hub: 'Louisville, KY', event: 'Weather delay — awaiting next trailer dispatch' },
            ],
          },
        } : {}),
      };
    default:
      return { arguments: args ?? { step }, ...(result !== undefined ? { result } : {}) };
  }
}

function synthesizedModelAction(d: LedgerStepDetail): {
  reasoning: string;
  text?: string;
  toolCalls: { name: string; arguments: unknown; callId: string }[];
  error?: { code: string; reason: string };
} {
  const step = d.step;
  const reply = d.sent.find((m) => m.to === null && m.kind === 'reply');
  const replyText = (reply?.payload as { text?: string } | undefined)?.text;
  const actorSends = d.sent.filter((m) => m.to !== null);

  if (step === 32) {
    return {
      reasoning: 'Order A-20481 is awaiting operator approval on lookup_order at step 20. Formulating a warm interim status draft for Ana.',
      text: 'Hi Ana — we have filed a carrier trace on order A-20481 with UPS and will email you as soon as the Louisville hub logs the next departure scan.',
      toolCalls: [],
      error: { code: 'model.no_tool_call', reason: 'model returned no tool call (tool_choice=required expected submit_draft)' },
    };
  }

  if (step === 34) {
    return {
      reasoning: 'Received child_event(failed: "model returned no tool call") from draft-reply (step 32), while lookup-order remains held at step 20 awaiting operator approval for order A-20481. Re-spawning draft-reply before the carrier trace clears adds token burn without new facts. I will prune draft-reply from waitingOn, keep waitingOn=["lookup-order"], and bind @root:archivist so the fault and transcript state are recorded.',
      text: 'Pruned faulted child `draft-reply` from `waitingOn` while `lookup-order` awaits approval on `A-20481`; binding `@root:archivist` to capture turn 5 recovery state.',
      toolCalls: [
        {
          name: 'bind_peer',
          callId: 'call_34_bind',
          arguments: {
            address: '@root:archivist',
            alias: 'archivist',
            subscribe_outbox: true,
            reason: 'record child fault (draft-reply step 32) and pending approval state for support-main',
          },
        },
      ],
    };
  }

  const toolCalls: { name: string; arguments: unknown; callId: string }[] = [];
  if (d.call) {
    const rich = richToolPayload(step, d.call.tool, d.call.arguments, d.call.result);
    toolCalls.push({ name: d.call.tool, callId: `call_${step}`, arguments: rich.arguments });
  }
  for (let i = 0; i < actorSends.length; i++) {
    const m = actorSends[i]!;
    toolCalls.push({
      name: m.spawn ? 'spawn_actor' : d.actor === 'triage' && m.kind === 'child_report' ? 'send_report' : 'send_actor',
      callId: `call_${step}_send_${i + 1}`,
      arguments: {
        to: m.via ?? m.to,
        kind: m.kind,
        ...(m.spawn ? { spawn: true } : {}),
        payload: m.payload,
      },
    });
  }
  for (let i = 0; i < d.notes.length; i++) {
    const n = d.notes[i]!;
    toolCalls.push({
      name: 'remember_note',
      callId: `call_${step}_note_${i + 1}`,
      arguments: n.body,
    });
  }

  const inSummary = d.consumed.length > 0
    ? `Consumed ${d.consumed.map((c) => `${c.kind} from ${c.from ?? c.speaker ?? 'outside'}`).join(', ')}. `
    : `Continuing ${d.actor} turn ${d.epoch} (step ${d.turnStep}). `;
  const actionSummary = d.call
    ? `Invoking \`${d.call.tool}\` to verify order and policy details before committing state updates.`
    : actorSends.length > 0
      ? `Coordinating across actors via ${actorSends.map((m) => `\`${m.kind}\` → \`${m.via ?? m.to}\``).join(', ')}.`
      : replyText
        ? 'All required context for this turn is in hand; sending a concise status update to Ana on the outbox.'
        : 'Updating actor working memory and state checkpoint.';

  return {
    reasoning: `${inSummary}${actionSummary}`,
    ...(replyText
      ? { text: replyText }
      : !toolCalls.length
        ? { text: `Completed ${d.actor} checkpoint at step ${step}.` }
        : {}),
    toolCalls,
  };
}

/** Build the realistic accumulated conversation window an agent saw up to `step`. */
function buildSupportWindow(view: SessionLedgerView, d: LedgerStepDetail, detailAt: (step: number) => LedgerStepDetail | undefined): ExchangeItem[] {
  const items: ExchangeItem[] = [];
  const actorRows = view.rows.filter((r) => r.actor === d.actor && r.step <= d.step);
  // take up to the last 6 steps of this actor so the prompt window has 6–11 realistic items
  const slice = actorRows.slice(-6);
  for (const r of slice) {
    const sd = r.step === d.step ? d : detailAt(r.step);
    if (!sd) continue;
    for (const c of sd.consumed) {
      const text = typeof (c.payload as { text?: unknown })?.text === 'string'
        ? `${c.speaker ? `[${c.speaker}] ` : ''}${(c.payload as { text: string }).text}`
        : `${c.kind} from ${c.from ?? c.speaker ?? 'session'}: ${JSON.stringify(c.payload)}`;
      items.push({ role: 'user', text });
    }
    if (r.step === d.step) break;
    const reply = sd.sent.find((m) => m.to === null && m.kind === 'reply');
    const replyText = (reply?.payload as { text?: string } | undefined)?.text;
    if (replyText) items.push({ role: 'assistant', text: replyText });
    if (sd.call) {
      const rich = richToolPayload(r.step, sd.call.tool, sd.call.arguments, sd.call.result);
      items.push({ role: 'call', name: sd.call.tool, value: rich.arguments });
      if (rich.result !== undefined) {
        items.push({ role: 'result', name: sd.call.tool, value: rich.result });
      } else if (sd.call.state === 'denied') {
        items.push({ role: 'result', name: sd.call.tool, value: { error: 'policy_denied', detail: 'duplicate rapid lookup throttled while trace hold call_20 is open' } });
      }
    }
    for (const m of sd.sent.filter((x) => x.to !== null)) {
      items.push({ role: 'call', name: m.spawn ? 'spawn_actor' : 'send_actor', value: { to: m.via ?? m.to, kind: m.kind, payload: m.payload } });
    }
  }
  if (items.length === 0) {
    items.push({ role: 'user', text: `Resume ${d.actor} turn ${d.epoch}, step ${d.turnStep} for order A-20481.` });
  }
  return items;
}

export function enrichSupportStepDetail(
  _view: SessionLedgerView,
  d: LedgerStepDetail,
  trace?: StepTrace,
): LedgerStepDetailRead {
  const llmSpan = trace?.spans.find((sp) => sp.name === 'arbor.llm.generate' && sp.parent === trace.stepSpan);
  let enrichedCall: RecordedCallRead | undefined;
  if (d.call) {
    const rich = richToolPayload(d.step, d.call.tool, d.call.arguments, d.call.result);
    enrichedCall = {
      ...d.call,
      callId: `call_${d.step}`,
      open: d.marks.some((m) => m.kind === 'held' && m.open),
      arguments: rich.arguments,
      ...(rich.result !== undefined ? { result: rich.result } : {}),
    };
  }

  // Keep steps 1..4 without exchange artifacts so step 4 continues to test NotKept.
  if (!d.model || d.step <= 4) {
    return {
      ...d,
      ...(enrichedCall ? { call: enrichedCall, calls: [enrichedCall] } : {}),
    };
  }

  const synth = synthesizedModelAction(d);
  const cached = Math.round(d.model.tokens.input * 0.58);
  const modelRead: ModelCallRead = {
    name: d.model.name,
    provider: d.model.provider,
    api: 'openai-responses',
    tokens: { input: d.model.tokens.input + cached, output: Math.max(d.model.tokens.output, synth.error ? 28 : 84) },
    tokensCached: cached,
    cost: d.model.cost,
    latency: llmSpan?.duration ?? 840,
    purpose: 'generate',
    exchange: `${SUPPORT_EXCHANGE_PREFIX}${d.step}`,
    ...(synth.text ? { text: synth.text } : {}),
    toolCalls: synth.toolCalls,
  };

  return {
    ...d,
    ...(enrichedCall ? { call: enrichedCall, calls: [enrichedCall] } : {}),
    models: [modelRead],
  };
}

export function supportExchangeOf(
  view: SessionLedgerView,
  ref: string,
  detailAt: (step: number) => LedgerStepDetail | undefined,
  traceAt: (step: number) => StepTrace | undefined,
): ModelExchange | undefined {
  if (!ref.startsWith(SUPPORT_EXCHANGE_PREFIX)) return undefined;
  const step = Number(ref.slice(SUPPORT_EXCHANGE_PREFIX.length));
  if (!Number.isFinite(step) || step <= 4) return undefined;
  const d = detailAt(step);
  if (!d?.model) return undefined;
  const trace = traceAt(step);
  const llmSpan = trace?.spans.find((sp) => sp.name === 'arbor.llm.generate' && sp.parent === trace.stepSpan);
  const latency = llmSpan?.duration ?? 840;
  const synth = synthesizedModelAction(d);
  const items = buildSupportWindow(view, d, detailAt);
  const cached = Math.round(d.model.tokens.input * 0.58);
  const inputTokens = d.model.tokens.input + cached;
  const reasoningTokens = Math.max(36, Math.round(synth.reasoning.length / 3.4));
  const outputTokens = Math.max(d.model.tokens.output, synth.error ? 28 : 84);
  const finishDetail = synth.error ? 'stop' : synth.toolCalls.length > 0 ? 'tool_use' : 'end_turn';

  const responseItems: ExchangeItem[] = [
    { role: 'reasoning', text: synth.reasoning },
    ...(synth.text ? [{ role: 'assistant' as const, text: synth.text }] : []),
    ...synth.toolCalls.map((tc) => ({ role: 'call' as const, name: tc.name, value: tc.arguments })),
  ];

  const base: Omit<ModelExchange, 'raw'> = {
    ref,
    at: new Date(Date.parse(d.at) - latency).toISOString(),
    purpose: 'generate',
    model: d.model.name,
    provider: d.model.provider,
    instructions: PROMPTS[d.actor] ?? PROMPTS.front!,
    items,
    tools: ACTOR_TOOLS[d.actor] ?? ACTOR_TOOLS.front!,
    response: {
      ...(synth.text ? { text: synth.text } : {}),
      items: responseItems,
      toolCalls: synth.toolCalls,
      finish: synth.toolCalls.length > 0 ? 'tool_calls' : 'stop',
      finishDetail,
    },
    usage: {
      input: inputTokens,
      output: outputTokens,
      cacheRead: cached,
      reasoning: reasoningTokens,
    },
    cost: d.model.cost,
    latency,
    ...(synth.error ? { error: synth.error } : {}),
  };

  return {
    ...base,
    raw: {
      v: 1,
      ref,
      session_id: view.head.id,
      actor: d.actor,
      epoch: d.epoch,
      step: d.step,
      served: { provider: d.model.provider, model: d.model.name },
      request: {
        instructions: base.instructions,
        items: base.items,
        tools: base.tools,
        stream: true,
      },
      response: base.response,
      usage: base.usage,
      cost: { priced: true, total_micros: d.model.cost },
      latency_ms: latency,
      ...(synth.error ? { error: synth.error } : {}),
    },
  };
}
