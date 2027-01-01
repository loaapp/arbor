/*
 * A step's calls as what was asked and what came back (the owner, 2026-11-10:
 * "for an LLM call or a tool call I must be able to see the request and the
 * response"): two panes a call, Request and Response, side by side where the
 * room allows (the step's page), stacked in the drawer.
 *
 *   a model call   Request: the system prompt (folded), the window of items
 *                  sent (the last few shown, or all expanded in place),
 *                  the tools offered (counted, their names and descriptions on request).
 *                  Response: reasoning trace (when recorded), its text (Markdown),
 *                  the tool calls it asked for with their arguments, why it stopped,
 *                  the tokens in, out and cached, the cost, the latency, the model
 *                  and its provider.
 *   a tool call    Request: its arguments (and, for a call another actor
 *                  serves, the message sent to it). Response: its result, or
 *                  that it still waits and on whom; the step that recorded it.
 */
import { useState, type ReactNode } from 'react';
import { Duration, Icon, JsonInput, Label, Markdown, Money, Text } from '../..';
import { ArrowRight, ChevronDown, ChevronRight } from '../../icons';
import { exchangeLoaders } from '../../data/ledger';
import { useView } from '../../data/useView';
import type { ExchangeItem, LedgerSentMessageRead, ModelCallRead, ModelExchange, RecordedCallRead } from '../../data/ledgerViews';
import { ViewFailed } from '../../console/ViewState';
import s from './LedgerExchange.module.css';

/**
 * A held call as the step that holds it tells it (LedgerRow.holdOf, off the
 * served rows): its tool and arguments, the actor that serves it, whether a
 * person must approve it, whether it still waits, and once answered the step
 * that recorded its result and that result in short.
 */
export interface Hold {
  tool: string;
  args?: string;
  by?: string;
  person: boolean;
  open: boolean;
  answeredAt?: number;
  answer?: string;
}

/** A read-only JSON value, as many lines as it has up to `lines` (twelve by default). */
export function Json({ label, value, lines, hideLabel = true }: { label: string; value: unknown; lines?: number; hideLabel?: boolean }) {
  const text = typeof value === 'string' ? value : JSON.stringify(value ?? null, null, 2);
  return <JsonInput label={label} value={text} onChange={() => {}} readOnly hideLabel={hideLabel} lines={lines ?? Math.min(12, Math.max(2, text.split('\n').length))} />;
}

/** Open and closed: a row that shows its content only when opened (nothing mounts while closed). */
export function Disclosure({ summary, children, meta, open: initial = false }: { summary: ReactNode; meta?: ReactNode; children: ReactNode; open?: boolean }) {
  const [open, setOpen] = useState(initial);
  return (
    <div className={s.disclosure} data-open={open || undefined}>
      <button type="button" className={s.toggle} aria-expanded={open} onClick={() => setOpen((o) => !o)}>
        <Icon icon={open ? ChevronDown : ChevronRight} size="sm" />
        <span className={s.toggleText}>{summary}</span>
        {meta}
      </button>
      {open && <div className={s.disclosed}>{children}</div>}
    </div>
  );
}

/** The two panes of one call, with an optional telemetry strip in the call header. */
function Panes({ kind = 'tool', label, title, meta, request, response }: {
  kind?: 'model' | 'tool' | 'hold';
  label: string;
  title: ReactNode;
  meta?: ReactNode;
  request: ReactNode;
  response: ReactNode;
}) {
  return (
    <section className={s.call} data-kind={kind} aria-label={label}>
      <div className={s.callBar}>
        <div className={s.callTitle}>{title}</div>
        {meta && <div className={s.callMeta}>{meta}</div>}
      </div>
      <div className={s.panes}>
        <div className={s.pane} role="group" aria-label="Request">
          <div className={s.paneHead}><Label as="h3">Request</Label></div>
          {request}
        </div>
        <div className={s.pane} role="group" aria-label="Response">
          <div className={s.paneHead}><Label as="h3">Response</Label></div>
          {response}
        </div>
      </div>
    </section>
  );
}

/** Long text, readable: Markdown for a model's words, wrapped plain text for anything else. */
function Words({ text, markdown }: { text: string; markdown?: boolean }) {
  if (markdown) return <div className={s.words}><Markdown source={text} from={5} /></div>;
  return <pre className={s.plain}>{text}</pre>;
}

const ROLE: Record<ExchangeItem['role'], string> = {
  system: 'system', user: 'user', assistant: 'assistant', call: 'tool call', result: 'tool result', reasoning: 'reasoning', other: 'item',
};

function ItemLine({ it, index }: { it: ExchangeItem; index: number }) {
  const who = `${ROLE[it.role]}${it.name ? ` · ${it.name}` : ''}`;
  return (
    <li className={s.item} data-role={it.role}>
      <div className={s.itemHead}>
        <span className={s.itemRole} data-role={it.role}>{who}</span>
        <span className={s.itemIndex}>#{index}</span>
      </div>
      {it.text && <Words text={it.text} markdown={it.role === 'assistant'} />}
      {it.value !== undefined && (
        <Json
          label={who}
          value={it.value}
          lines={Math.min(10, Math.max(2, JSON.stringify(it.value, null, 2).split('\n').length))}
        />
      )}
    </li>
  );
}

/** How many of the window's newest items show before the disclosure. */
const NEWEST_ITEMS = 4;

function firstLinePreview(text: string): string {
  const clean = text.replace(/\s+/g, ' ').trim();
  return clean.length > 110 ? `${clean.slice(0, 110)}…` : clean;
}

function RequestOf({ x }: { x: ModelExchange }) {
  const [showAll, setShowAll] = useState(false);
  const earlier = x.items.slice(0, Math.max(0, x.items.length - NEWEST_ITEMS));
  const newest = x.items.slice(-NEWEST_ITEMS);
  const startIdx = showAll ? 1 : earlier.length + 1;
  const shownItems = showAll ? x.items : newest;
  return (
    <div className={s.stack}>
      {x.instructions && (
        <div className={s.promptCard}>
          <Disclosure summary={<Text size="sm" tone="secondary">System prompt · {x.instructions.length.toLocaleString('en')} characters</Text>}>
            <pre className={s.systemPrompt}>{x.instructions}</pre>
          </Disclosure>
          <span className={s.promptPreview}>{firstLinePreview(x.instructions)}</span>
        </div>
      )}
      <div className={s.windowBar}>
        <Text size="xs" tone="tertiary">
          The window sent: {x.items.length} {x.items.length === 1 ? 'item' : 'items'}{!showAll && earlier.length > 0 ? `, the last ${newest.length} shown` : ''}
        </Text>
        {earlier.length > 0 && (
          <button type="button" className={s.inlineToggle} onClick={() => setShowAll((v) => !v)}>
            {showAll ? `Show last ${NEWEST_ITEMS}` : `Show all ${x.items.length}`}
          </button>
        )}
      </div>
      {!showAll && earlier.length > 0 && (
        <Disclosure summary={<Text size="sm" tone="secondary">{earlier.length} earlier {earlier.length === 1 ? 'item' : 'items'}</Text>}>
          <ol className={s.items}>{earlier.map((it, i) => <ItemLine key={i} it={it} index={i + 1} />)}</ol>
        </Disclosure>
      )}
      <ol className={s.items}>{shownItems.map((it, i) => <ItemLine key={startIdx + i} it={it} index={startIdx + i} />)}</ol>
      {x.tools.length > 0 && (
        <div className={s.toolsCard}>
          <Disclosure summary={<Text size="sm" tone="secondary">{x.tools.length} {x.tools.length === 1 ? 'tool' : 'tools'} offered</Text>}>
            <ul className={s.toolSpecs} aria-label="Tools offered">
              {x.tools.map((t) => (
                <li key={t.name} className={s.toolSpec}>
                  <code className={s.toolSpecName}>{t.name}</code>
                  {t.description && <span className={s.toolSpecDesc}>{t.description}</span>}
                </li>
              ))}
            </ul>
          </Disclosure>
        </div>
      )}
    </div>
  );
}

/** The response's facts in one line: why it stopped, tokens, cost, latency, model and provider. */
function Facts({ finish, tokens, cost, latency, model, provider }: {
  finish?: string; tokens?: { input: number; output: number; cached?: number; reasoning?: number }; cost?: number; latency?: number; model?: string; provider?: string;
}) {
  const parts: ReactNode[] = [];
  if (finish) parts.push(<>stopped: {finish}</>);
  if (tokens) {
    parts.push(
      <>
        {tokens.input.toLocaleString('en')} tokens in{tokens.cached ? ` (${tokens.cached.toLocaleString('en')} cached)` : ''} · {tokens.output.toLocaleString('en')} out{tokens.reasoning ? ` (${tokens.reasoning.toLocaleString('en')} reasoning)` : ''}
      </>,
    );
  }
  if (cost !== undefined) parts.push(<Money micros={cost} size="xs" />);
  if (latency !== undefined) parts.push(<Duration ms={latency} size="xs" tone="tertiary" />);
  if (model) parts.push(<><Text size="xs" mono>{model}</Text>{provider ? ` via ${provider}` : ''}</>);
  return (
    <Text as="p" size="xs" tone="tertiary" tnum>
      {parts.map((p, i) => <span key={i}>{i > 0 && ' · '}{p}</span>)}
    </Text>
  );
}

function ModelTelemetry({ finish, failed, tokens, latency, cost }: {
  finish?: string;
  failed?: boolean;
  tokens?: { input: number; output: number; cached?: number; reasoning?: number };
  latency?: number;
  cost?: number;
}) {
  return (
    <span className={s.telemetry}>
      {finish && (
        <span className={s.statePill} data-tone={failed ? 'bad' : 'ok'}>
          {failed ? 'failed' : finish}
        </span>
      )}
      {tokens && (
        <span className={s.statChip}>
          <span className={s.statKey}>in</span> {tokens.input.toLocaleString('en')}
          {tokens.cached ? <span className={s.statSub}>({tokens.cached.toLocaleString('en')} cached)</span> : null}
        </span>
      )}
      {tokens && (
        <span className={s.statChip}>
          <span className={s.statKey}>out</span> {tokens.output.toLocaleString('en')}
          {tokens.reasoning ? <span className={s.statSub}>({tokens.reasoning.toLocaleString('en')} think)</span> : null}
        </span>
      )}
      {latency !== undefined && <span className={s.statChip}><Duration ms={latency} size="xs" tone="secondary" /></span>}
      {cost !== undefined && <span className={s.statChip}><Money micros={cost} size="xs" /></span>}
    </span>
  );
}

function ToolCalls({ calls }: { calls: { name: string; arguments?: unknown; callId?: string }[] }) {
  if (calls.length === 0) return null;
  return (
    <div className={s.stack}>
      <Text size="xs" tone="tertiary">It asked for {calls.length === 1 ? 'a tool' : `${calls.length} tools`}:</Text>
      {calls.map((c, i) => (
        <div key={i} className={s.toolAsk}>
          <div className={s.toolAskHead}>
            <Text size="sm" mono weight="medium">{c.name}</Text>
            {c.callId && <Text size="xs" tone="tertiary" mono>{c.callId}</Text>}
          </div>
          {c.arguments !== undefined && (
            <Json
              label={`${c.name}'s arguments`}
              value={c.arguments}
              lines={Math.min(14, Math.max(2, JSON.stringify(c.arguments, null, 2).split('\n').length))}
            />
          )}
        </div>
      ))}
    </div>
  );
}

/** Why there is no request: the node kept no exchange for the call, and how to have it kept. */
export function NotKept() {
  return (
    <div className={s.notKept} role="note">
      <Text as="p" size="sm">The node did not keep this call&apos;s request: model exchanges are off where it ran, or the record could not be written.</Text>
      <Text as="p" size="xs" tone="secondary">
        To keep them, set the <code className={s.code}>exchanges</code> tunable to <code className={s.code}>artifacts</code> (Settings › Tunables, or <code className={s.code}>PUT /v1/admin/config/exchanges</code>; at boot, <code className={s.code}>--exchanges artifacts</code>). Model calls made after that keep their request and response.
      </Text>
    </div>
  );
}

/** A model call: its exchange's request and response when kept, else the step's own record of the response. */
export function ModelPanes({ app, session, m, index }: { app: string; session: string; m: ModelCallRead; index: number }) {
  const title = (
    <span className={s.titleRow}>
      <Text size="sm" weight="medium">Model call{index > 0 ? ` ${index + 1}` : ''}</Text>
      <Text size="sm" tone="secondary" mono>{m.name}</Text>
      {m.provider && <Text size="xs" tone="tertiary">via {m.provider}</Text>}
    </span>
  );
  const tokens = m.tokens ? { input: m.tokens.input, output: m.tokens.output, ...(m.tokensCached ? { cached: m.tokensCached } : {}) } : undefined;
  const recorded = (
    <div className={s.stack}>
      {m.text
        ? <div className={s.answerSurface}><Words text={m.text} markdown /></div>
        : <Text size="sm" tone="tertiary">{m.toolCalls?.length ? 'no words, only tool calls' : 'the step records no words of its answer'}</Text>}
      <ToolCalls calls={m.toolCalls ?? []} />
      <Facts {...(tokens ? { tokens } : {})} cost={m.cost} {...(m.latency !== undefined ? { latency: m.latency } : {})} model={m.name} {...(m.provider ? { provider: m.provider } : {})} />
    </div>
  );
  const fallbackMeta = <ModelTelemetry {...(tokens ? { tokens } : {})} {...(m.latency !== undefined ? { latency: m.latency } : {})} cost={m.cost} />;
  if (!m.exchange) return <Panes kind="model" label="Model call" title={title} meta={fallbackMeta} request={<NotKept />} response={recorded} />;
  return <KeptPanes app={app} session={session} m={m} title={title} fallbackMeta={fallbackMeta} fallback={recorded} />;
}

function KeptPanes({ app, session, m, title, fallbackMeta, fallback }: {
  app: string; session: string; m: ModelCallRead; title: ReactNode; fallbackMeta: ReactNode; fallback: ReactNode;
}) {
  const q = useView(['session.ledger.exchange', app, session, m.exchange], exchangeLoaders(app, session, m.exchange!));
  if (q.isPending) return <Panes kind="model" label="Model call" title={title} meta={fallbackMeta} request={<Text size="sm" tone="tertiary">Reading the exchange…</Text>} response={fallback} />;
  if (q.isError) return <Panes kind="model" label="Model call" title={title} meta={fallbackMeta} request={<ViewFailed what="The call's exchange" error={q.error} source={q.source} />} response={fallback} />;
  const x = q.data;
  const finish = x.response.finishDetail ?? x.response.finish;
  const tokens = x.usage ? {
    input: x.usage.input,
    output: x.usage.output,
    ...(x.usage.cacheRead ? { cached: x.usage.cacheRead } : {}),
    ...(x.usage.reasoning ? { reasoning: x.usage.reasoning } : {}),
  } : undefined;
  const thoughts = x.response.items.filter((it) => it.role === 'reasoning' && it.text);
  const meta = (
    <ModelTelemetry
      {...(finish ? { finish } : {})}
      failed={Boolean(x.error)}
      {...(tokens ? { tokens } : {})}
      {...(x.latency !== undefined ? { latency: x.latency } : {})}
      {...(x.cost !== undefined ? { cost: x.cost } : {})}
    />
  );
  return (
    <Panes
      kind="model"
      label="Model call"
      title={title}
      meta={meta}
      request={<RequestOf x={x} />}
      response={(
        <div className={s.stack}>
          {x.error && (
            <div className={s.errorBox}>
              <Text size="sm" tone="bad" weight="medium">{x.error.reason}</Text>
              <Text size="xs" tone="tertiary" mono>{x.error.code}</Text>
            </div>
          )}
          {thoughts.map((th, i) => (
            <div key={i} className={s.reasoningCard}>
              <Disclosure open summary={<Text size="xs" tone="secondary" weight="medium">Reasoning trace{x.usage?.reasoning ? ` · ${x.usage.reasoning.toLocaleString('en')} tokens` : ''}</Text>}>
                <pre className={s.reasoningText}>{th.text}</pre>
              </Disclosure>
            </div>
          ))}
          {x.response.text
            ? <div className={s.answerSurface}><Words text={x.response.text} markdown /></div>
            : <Text size="sm" tone="tertiary">{x.response.toolCalls.length > 0 ? 'no words, only tool calls' : 'no words'}</Text>}
          <ToolCalls calls={x.response.toolCalls} />
          <Facts
            {...(finish ? { finish } : {})}
            {...(tokens ? { tokens } : {})}
            {...(x.cost !== undefined ? { cost: x.cost } : {})} {...(x.latency !== undefined ? { latency: x.latency } : {})}
            {...(x.model ? { model: x.model } : {})} {...(x.provider ? { provider: x.provider } : {})}
          />
          <Disclosure summary={<Text size="sm" tone="secondary">Raw exchange JSON</Text>}>
            <Json label="Raw exchange JSON" value={x.raw} lines={14} />
          </Disclosure>
        </div>
      )}
    />
  );
}

/** A tool call: its arguments (and the message that carried it to the actor serving it), its result or what it waits on. */
export function ToolPanes({ c, sent, onOpenStep, durationMs }: { c: RecordedCallRead; sent?: LedgerSentMessageRead; onOpenStep: (step: number) => void; durationMs?: number }) {
  const waiting = c.result === undefined;
  const by = c.held?.to ?? sent?.to ?? undefined;
  const stateLabel = c.state === 'failed' ? 'failed' : c.state === 'denied' ? 'denied' : waiting ? (c.open ? 'held for approval' : c.state === 'held' ? 'held' : 'pending') : 'answered';
  const stateTone = c.state === 'failed' || c.state === 'denied' ? 'bad' : waiting ? 'warn' : 'ok';
  const argLines = c.arguments !== undefined ? Math.min(16, Math.max(2, JSON.stringify(c.arguments, null, 2).split('\n').length)) : 4;
  const resLines = c.result !== undefined ? Math.min(16, Math.max(2, (typeof c.result === 'string' ? c.result : JSON.stringify(c.result, null, 2)).split('\n').length)) : 4;
  return (
    <Panes
      kind="tool"
      label="Tool call"
      title={(
        <span className={s.titleRow}>
          <Text size="sm" weight="medium">Tool call</Text>
          <Text size="sm" mono>{c.tool}</Text>
          {c.callId && <Text size="xs" tone="tertiary" mono>{c.callId}</Text>}
        </span>
      )}
      meta={(
        <span className={s.telemetry}>
          <span className={s.statePill} data-tone={stateTone}>{stateLabel}</span>
          {durationMs !== undefined && <span className={s.statChip}><Duration ms={durationMs} size="xs" tone="secondary" /></span>}
          {c.attempts !== undefined && c.attempts > 1 && <span className={s.statChip}>{c.attempts} attempts</span>}
        </span>
      )}
      request={(
        <div className={s.stack}>
          {c.arguments !== undefined
            ? <Json label={`${c.tool}'s arguments`} value={c.arguments} lines={argLines} />
            : <Text size="sm" tone="tertiary">its arguments are not on this read</Text>}
          {sent && sent.to && <Text size="xs" tone="tertiary">sent as <Text size="xs" mono>{sent.kind}</Text> to {sent.to}</Text>}
        </div>
      )}
      response={(
        <div className={s.stack}>
          {waiting
            ? <Text size="sm" tone={c.open ? 'warn' : 'tertiary'}>{c.open ? `Waiting for its answer${by ? ` from ${by}` : ''}: it needs you (the Overview answers it).` : c.state === 'held' ? 'No result on this read: a later step records it.' : 'No result recorded.'}</Text>
            : <Json label={`${c.tool}'s result`} value={c.result} lines={resLines} />}
          <Text as="p" size="xs" tone="tertiary" tnum>
            {c.state === 'failed' ? 'failed' : c.state === 'denied' ? 'denied' : waiting ? (c.open ? 'held' : '') : 'answered'}
            {by && !waiting ? ` by ${by}` : ''}
            {durationMs !== undefined && <> · <Duration ms={durationMs} size="xs" tone="tertiary" /></>}
            {c.attempts !== undefined && c.attempts > 1 ? ` · after ${c.attempts} attempts` : ''}
          </Text>
          {c.resultStep !== undefined && (
            <button type="button" className={s.stepLink} onClick={() => onOpenStep(c.resultStep!)}>
              recorded at step {c.resultStep} <Icon icon={ArrowRight} size="xs" />
            </button>
          )}
        </div>
      )}
    />
  );
}

/**
 * A held call, on the step that held it (the call itself is the model's, a
 * step before): Request, the message that carried it to the actor serving it
 * (or that a person must approve it); Response, its answer once given, with
 * the step that took it in.
 */
export function HoldPanes({ hold: h, sent, onOpenStep }: { hold: Hold; sent?: LedgerSentMessageRead; onOpenStep: (step: number) => void }) {
  const tone = h.answeredAt !== undefined ? 'ok' : h.open ? 'warn' : 'neutral';
  const badge = h.answeredAt !== undefined ? 'answered' : h.open ? (h.person ? 'needs approval' : 'waiting') : 'held';
  return (
    <Panes
      kind="hold"
      label="Held call"
      title={(
        <span className={s.titleRow}>
          <Text size="sm" weight="medium">Held call</Text>
          <Text size="sm" mono>{h.tool}</Text>
          {h.by ? <Text size="sm" tone="secondary">· served by {h.by}</Text> : null}
        </span>
      )}
      meta={<span className={s.telemetry}><span className={s.statePill} data-tone={tone}>{badge}</span></span>}
      request={(
        <div className={s.stack}>
          {h.args && <Text size="sm" mono>{h.args}</Text>}
          {sent?.to && <Text size="xs" tone="tertiary">sent as <Text size="xs" mono>{sent.kind}</Text> to {sent.to}</Text>}
          {sent?.payload !== undefined && (
            <Json
              label={`${sent.kind}'s payload`}
              value={sent.payload}
              lines={Math.min(16, Math.max(2, JSON.stringify(sent.payload, null, 2).split('\n').length))}
            />
          )}
          {h.person && <Text size="sm" tone="secondary">A person must approve it before it runs.</Text>}
        </div>
      )}
      response={(
        <div className={s.stack}>
          {h.answeredAt !== undefined ? (
            <>
              {h.answer ? <Words text={h.answer} /> : <Text size="sm" tone="tertiary">answered; its content is on the step that took it in</Text>}
              <button type="button" className={s.stepLink} onClick={() => onOpenStep(h.answeredAt!)}>
                its answer recorded at step {h.answeredAt} <Icon icon={ArrowRight} size="xs" />
              </button>
            </>
          ) : <Text size="sm" tone={h.open ? 'warn' : 'tertiary'}>{h.open ? (h.person ? 'Waiting for a person to approve it: it needs you (the Overview answers it).' : `Waiting for its answer${h.by ? ` from ${h.by}` : ''}.`) : 'No answer on the loaded steps.'}</Text>}
        </div>
      )}
    />
  );
}
