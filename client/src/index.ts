// @arbor/client: a participant's client of an Arbor node
// (docs/2026-10-10-design-application.md §9), for the browser and for Node.

export {
  connect, Arbor, Sessions, Partitions, Modules, Artifacts, Connections, CONNECTIONS_CALLBACK_PATH, type ModuleRequest, type PartitionPosted, type WriteOptions,
  type ConnectionAuthorize, type ConnectionHolderKind, type ConnectionHolderOptions, type ConnectionRevoked, type ConnectionsList,
} from './client.js';
export { Session, ClientTools, ClientEvents, Participants, SessionAttachments, type Addressed, type JoinRequest, type SessionViewName } from './session.js';
export { readSSE, type SSEEvent } from './sse.js';
export { ArborError, type ErrorDetail } from './errors.js';
export type { RetryOptions } from './keyed.js';
export type { TokenSource, Query } from './http.js';
export type {
  Actor, Admit, Answer, Answered, ArtifactVersion, Attachment, ArtifactWrite, CallAddressee, CallerView, Capabilities, ConnectionAuthorization, ConnectionHolder,
  ConnectionStatus, ConnectOptions, DeclaredConnection, FollowOptions, Frame, LedgerEntry, LedgerFollowOptions, LedgerFrame,
  Me, ModuleInfo, OpenOptions, Outcome, OutboxEntry, OutboxPage, Participant, PartitionMode, PartitionSendOptions, PartitionState, Posted, Redeemed, Role, RootInstance, RootTarget, ScopeOptions,
  SearchHit, SessionView, StoredAttachment, ToolHandler, WaitingCall, Warning,
} from './types.js';
