package sqlplane

import (
	"context"
	"strings"

	"github.com/loaapp/arbor/domain"
)

// LedgerBlobs is the walk over the ledger's heavy bytes (docs/2026-12-26-
// design-content-encryption.md §6): a table whose rows name a ledger_blob by
// the keyed digest of its plaintext (a step's entries, an outbox row's
// payload). A blob is shared by every row that names it, so it is converted
// once for all of them: its sealed texts sealed again, and, when the digest
// key is replaced, its digest taken again over the plaintext (the refs inside
// it followed first), the new blob written, every row that named the old one
// moved to it and the old one deleted with the last of them.
type LedgerBlobs struct {
	Table string
	Key   []domain.SealedKey
	// RefColumn is the column that names the blob.
	RefColumn string
}

func (b LedgerBlobs) unit(c domain.SQLConn) unit { return &blobUnit{conn: c, b: b} }

// KernelLedgerBlobs are the two tables of the kernel that name ledger blobs.
func KernelLedgerBlobs() []Unit {
	return []Unit{
		LedgerBlobs{Table: "turn_step", Key: []domain.SealedKey{{Name: "agent_id"}, {Name: "epoch", Int: true}, {Name: "step", Int: true}}, RefColumn: "entries_ref"},
		LedgerBlobs{Table: "outbox_event", Key: []domain.SealedKey{{Name: "pos", Int: true}}, RefColumn: "payload_ref"},
	}
}

type blobUnit struct {
	conn domain.SQLConn
	b    LedgerBlobs
}

func (u *blobUnit) label() string { return u.b.Table + "." + u.b.RefColumn + " blobs" }

func (u *blobUnit) drop(context.Context, *domain.RecryptEnv) error { return nil }

func (u *blobUnit) step(ctx context.Context, env *domain.RecryptEnv, after []string, budget int) (stepResult, error) {
	q := "SELECT CAST(" + u.b.RefColumn + " AS TEXT), CAST(session_id AS TEXT)"
	for _, k := range u.b.Key {
		q += ", CAST(" + k.Name + " AS TEXT)"
	}
	q += " FROM " + u.b.Table + " WHERE content_scope = ? AND " + u.b.RefColumn + " IS NOT NULL"
	args := []any{string(env.Scope)}
	if after != nil {
		ka, err := keyArgs(u.b.Key, after)
		if err != nil {
			return stepResult{}, err
		}
		q += " AND (" + qualify(u.b.Table, u.b.Key) + ") > (" + marks(len(ka)) + ")"
		args = append(args, ka...)
	}
	q += " ORDER BY " + qualify(u.b.Table, u.b.Key) + " LIMIT ?"
	args = append(args, budget)
	rows, err := u.conn.Query(ctx, q, args...)
	if err != nil {
		return stepResult{}, err
	}
	type ref struct{ sha, session string }
	var refs []ref
	var last []string
	for rows.Next() {
		vals := make([]nullString, 2+len(u.b.Key))
		ptrs := make([]any, len(vals))
		for i := range vals {
			ptrs[i] = &vals[i]
		}
		if err := rows.Scan(ptrs...); err != nil {
			rows.Close()
			return stepResult{}, err
		}
		refs = append(refs, ref{vals[0].s, vals[1].s})
		last = last[:0]
		for _, v := range vals[2:] {
			last = append(last, v.s)
		}
		last = append([]string(nil), last...)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return stepResult{}, err
	}
	res := stepResult{read: len(refs), done: len(refs) < budget, next: last}
	seen := map[string]bool{}
	for _, r := range refs {
		if r.sha == "" || seen[r.sha] {
			continue
		}
		seen[r.sha] = true
		n, err := u.convert(ctx, env, r.sha, r.session)
		if err != nil {
			return res, err
		}
		res.changed += n
	}
	return res, nil
}

// blobClass is the class of a sealed text of a ledger blob.
func blobClassOf(_ domain.RecryptRow, path string) string { return bodyClass(path) }

func (u *blobUnit) convert(ctx context.Context, env *domain.RecryptEnv, sha, session string) (int, error) {
	rows, err := u.conn.Query(ctx, "SELECT CAST(body AS TEXT) FROM ledger_blob WHERE sha = ?", sha)
	if err != nil {
		return 0, err
	}
	var body string
	have := false
	for rows.Next() {
		var s nullString
		if err := rows.Scan(&s); err != nil {
			rows.Close()
			return 0, err
		}
		body, have = s.s, true
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return 0, err
	}
	if !have {
		return 0, nil // a ref to a blob already gone: nothing to convert (the checker names it)
	}
	f := scan(body)
	follow := refsOf(ctx, env, []string{session})
	repl := map[string]string{}
	var raw, raw2 []byte
	haveRaw := false
	for _, c := range f.sealed {
		sv, err := domain.ParseSealed(c.text)
		if err != nil {
			if env.Survey != nil {
				env.Survey.Unreadable++
				continue
			}
			return 0, err
		}
		if sv.Scope != env.Scope {
			continue
		}
		if env.Survey != nil {
			env.Survey.Versions[sv.Version]++
		}
		cl := bodyClass(c.path)
		if cl == "" {
			return 0, domain.New(CodeClass, "a sealed text of the ledger blob at "+quoted(c.path)+" has no class the recrypt knows").WithRetryable(false)
		}
		if env.Survey != nil && !env.Plan.Replaced() {
			continue
		}
		plain, err := env.Cipher.Open(ctx, env.Scope, cl, c.text)
		if err != nil {
			if env.Survey != nil && domain.ContentUnreadable(err) {
				env.Survey.Unreadable++
				continue
			}
			return 0, err
		}
		plain2 := plain
		if env.Plan.Replaced() {
			if plain2, _, err = rename(plain, follow); err != nil {
				return 0, err
			}
		}
		if c.path == "" || c.path == "$enc" {
			raw, raw2, haveRaw = plain, plain2, true
		}
		if env.Survey != nil {
			continue
		}
		if sv.Version == env.Plan.Version && string(plain) == string(plain2) {
			continue
		}
		sealed, err := env.Cipher.Seal(ctx, env.Scope, cl, plain2)
		if err != nil {
			return 0, err
		}
		repl[c.text] = sealed
	}
	if env.Survey != nil {
		return 0, nil
	}
	if env.Plan.Replaced() {
		for _, leaf := range f.clear {
			n, _, err := rename([]byte(leaf), follow)
			if err != nil {
				return 0, err
			}
			if string(n) != leaf {
				repl[leaf] = string(n)
			}
		}
	}
	newSha := sha
	if env.Plan.Replaced() && haveRaw {
		if newSha, err = env.Cipher.Digest(ctx, env.Scope, raw2); err != nil {
			return 0, err
		}
	}
	_ = raw
	if len(repl) == 0 && newSha == sha {
		return 0, nil
	}
	nb := apply(body, f, repl)
	if newSha == sha {
		n, err := u.conn.Exec(ctx, "UPDATE ledger_blob SET body = ? WHERE sha = ? AND body = ?", nb, sha, body)
		if err != nil {
			return 0, err
		}
		_ = n
		return 1, nil
	}
	err = u.conn.InTx(ctx, func(tx domain.SQLConn) error {
		if _, err := tx.Exec(ctx, "INSERT INTO ledger_blob (sha, body) VALUES (?, ?) ON CONFLICT (sha) DO NOTHING", newSha, nb); err != nil {
			return err
		}
		for _, r := range []struct{ table, col string }{{"turn_step", "entries_ref"}, {"outbox_event", "payload_ref"}} {
			if _, err := tx.Exec(ctx, "UPDATE "+r.table+" SET "+r.col+" = ? WHERE "+r.col+" = ?", newSha, sha); err != nil {
				return err
			}
		}
		_, err := tx.Exec(ctx, "DELETE FROM ledger_blob WHERE sha = ? AND NOT EXISTS (SELECT 1 FROM turn_step WHERE entries_ref = ?) AND NOT EXISTS (SELECT 1 FROM outbox_event WHERE payload_ref = ?)", sha, sha, sha)
		return err
	})
	if err != nil {
		return 0, err
	}
	return 1, nil
}

var _ = strings.TrimSpace
