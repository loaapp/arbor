package domain

// The scope a write names (docs/2026-12-26-design-content-encryption.md
// §3.3, D4): every call that writes content carries its session's id and
// the app and partition its content is sealed under, taken from the session
// the caller holds. A store compares them with the session row it writes
// under, inside the write, and refuses a mismatch; nothing is cached, so a
// wrong scope is refused by the store and never guessed by a codec.

// CodeContentScopeMismatch (not CodeContentScope, a sealed value read in the
// wrong scope) is a write whose session or content scope is not the
// session row's: a commit that names another session than its agent's, or
// an app and partition other than the ones the session's content is
// sealed under (ContentScope). Not retryable: the caller holds the wrong
// session.
const CodeContentScopeMismatch = "conflict.content_scope"

// ContentOwner is the app and partition a session's content belongs to:
// the origin's for an import (Session.OriginApp, OriginPartition), else the
// session's own. Partition "" is the app's own scope. The zero value names
// nothing: a write that carries it states no scope and the store has
// nothing to compare (a sealing decorator refuses it, the stores do not).
type ContentOwner struct {
	App       string
	Partition string
}

// IsZero reports whether o names no scope.
func (o ContentOwner) IsZero() bool { return o == ContentOwner{} }

// Scope is the key o's content is sealed under: ContentScope's answer for
// the session o was taken from.
func (o ContentOwner) Scope() ScopeKey {
	if o.Partition != "" {
		return PartitionScope(o.App, o.Partition)
	}
	return AppScope(o.App)
}

// ContentOwnerOfScope is the owner a scope key names: the key
// ContentOwner.Scope makes, read back. The zero owner for a key that is
// neither an app's nor a partition's. A store keeps a row's scope as the
// key's text and reads it back through this.
func ContentOwnerOfScope(k ScopeKey) ContentOwner {
	switch k.Kind() {
	case ScopeApp:
		return ContentOwner{App: k.App()}
	case ScopePartition:
		return ContentOwner{App: k.App(), Partition: k.Holder()}
	}
	return ContentOwner{}
}

// ContentOwnerOf is the owner of a session's content, whose Scope is
// ContentScope(s).
func ContentOwnerOf(s Session) ContentOwner {
	if s.OriginApp != "" {
		return ContentOwner{App: s.OriginApp, Partition: s.OriginPartition}
	}
	return ContentOwner{App: s.App, Partition: s.Partition}
}

// CheckContentScope refuses a write whose stated session or owner is not
// the session row's (conflict.content_scope). sessionID and owner are the
// write's own; a "" session and a zero owner state nothing and pass. row is
// the session the write lands in, rowID its id (a write that names the
// session the row is not is refused by its id, whatever its owner).
func CheckContentScope(row Session, sessionID string, owner ContentOwner) error {
	if sessionID != "" && sessionID != row.ID {
		return New(CodeContentScopeMismatch, "the write names session "+sessionID+", not the session "+row.ID+" it lands in")
	}
	if !owner.IsZero() && owner != ContentOwnerOf(row) {
		return New(CodeContentScopeMismatch, "the write names scope "+string(owner.Scope())+", not session "+row.ID+"'s content scope "+string(ContentOwnerOf(row).Scope()))
	}
	return nil
}

// CheckBootsScope is CheckContentScope for the messages a session is
// created with: each one that states a scope states the session's. The
// session row is the one being written, so the stores call it before the
// write and a refused create writes nothing.
func CheckBootsScope(s Session, boots []Message) error {
	for _, b := range boots {
		if err := CheckContentScope(s, "", b.Content); err != nil {
			return err
		}
	}
	return nil
}

// CheckEventsScope is CheckContentScope for the events one append writes:
// one event that states another scope refuses the whole batch.
func CheckEventsScope(row Session, events []LedgerEvent) error {
	for _, e := range events {
		if err := CheckContentScope(row, "", e.Content); err != nil {
			return err
		}
	}
	return nil
}
