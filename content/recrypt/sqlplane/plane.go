// Package sqlplane is the recrypt's walk over the rows a node keeps in its
// SQL database (docs/2026-12-26-design-content-encryption.md §12, wave C10):
// the kernel's tables and every module's, described as domain.SealedTable
// and walked by one engine over domain.SQLConn, whichever database it is.
// It re-seals each sealed text it finds under the data key's current
// version and, when the plan replaces the digest key, follows every ref and
// digest it finds in a column, a note or a sealed text to the blob it
// names. A call reads a bounded batch of rows and resumes at a cursor.
//
// A write is made only to a value that is still what was read: a row a live
// node changed meanwhile is left to the next pass.
//
// It imports domain only.
package sqlplane

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"github.com/loaapp/arbor/domain"
)

// CodeClass is the refusal of a sealed text whose class the spec does not
// know: the recrypt never guesses one.
const CodeClass = "internal.content_class"

// Plane is the walk over a set of tables.
type Plane struct {
	name  string
	conn  domain.SQLConn
	units []unit
}

var _ domain.RecryptPlane = (*Plane)(nil)

// New is the plane named name over conn, walking tables in order.
func New(name string, conn domain.SQLConn, tables []domain.SealedTable, extra ...Unit) *Plane {
	p := &Plane{name: name, conn: conn}
	for _, t := range tables {
		p.units = append(p.units, &tableUnit{conn: conn, t: t})
	}
	for _, u := range extra {
		p.units = append(p.units, u.unit(conn))
	}
	return p
}

// Unit is a walk the generic table does not cover (the kernel's ledger
// blobs), made for a connection.
type Unit interface{ unit(domain.SQLConn) unit }

type unit interface {
	label() string
	// step reads at most budget rows past after (nil: the start) and
	// converts them; next is the key of the last row read, done when the
	// unit has no more.
	step(ctx context.Context, env *domain.RecryptEnv, after []string, budget int) (stepResult, error)
	// drop is the deletion of the rows a replaced digest key cannot name
	// again (a table that is Unrehashable); nothing for the others.
	drop(ctx context.Context, env *domain.RecryptEnv) error
}

type stepResult struct {
	next          []string
	done          bool
	read, changed int
}

// Name implements domain.RecryptPlane.
func (p *Plane) Name() string { return p.name }

func encodeCursor(unit int, key []string) string {
	b, _ := json.Marshal(struct {
		U int      `json:"u"`
		K []string `json:"k,omitempty"`
	}{unit, key})
	return string(b)
}

func decodeCursor(c string) (int, []string, error) {
	if c == "" {
		return 0, nil, nil
	}
	var v struct {
		U int      `json:"u"`
		K []string `json:"k"`
	}
	if err := json.Unmarshal([]byte(c), &v); err != nil || v.U < 0 {
		return 0, nil, domain.Invalid("the recrypt cursor is not one it gave", domain.FieldDetail("cursor", "invalid", "a cursor an earlier call gave"))
	}
	return v.U, v.K, nil
}

// Step implements domain.RecryptPlane.
func (p *Plane) Step(ctx context.Context, env *domain.RecryptEnv, cursor string, budget int) (domain.RecryptResult, error) {
	u, after, err := decodeCursor(cursor)
	if err != nil {
		return domain.RecryptResult{}, err
	}
	var out domain.RecryptResult
	for u < len(p.units) && budget > 0 {
		if after == nil && env.Survey == nil && env.Plan.Replaced() && env.Pass == 0 {
			if err := p.units[u].drop(ctx, env); err != nil {
				return out, err
			}
		}
		r, err := p.units[u].step(ctx, env, after, budget)
		if err != nil {
			return out, fmt.Errorf("%s: %w", p.units[u].label(), err)
		}
		out.Read += r.read
		out.Changed += r.changed
		budget -= max(r.read, 1)
		if !r.done {
			out.Next = encodeCursor(u, r.next)
			return out, nil
		}
		u++
		after = nil
	}
	if u >= len(p.units) {
		out.Done = true
		return out, nil
	}
	out.Next = encodeCursor(u, nil)
	return out, nil
}

// Sweep implements domain.RecryptPlane: the rows hold no blob a digest
// replacement leaves behind that Step did not remove in its own transaction.
func (p *Plane) Sweep(context.Context, *domain.RecryptEnv, string, int) (domain.RecryptResult, error) {
	return domain.RecryptResult{Done: true}, nil
}

// ---- a table -------------------------------------------------------------------------------

type tableUnit struct {
	conn domain.SQLConn
	t    domain.SealedTable
}

func (u *tableUnit) label() string { return u.t.Name }

func (u *tableUnit) unit(domain.SQLConn) unit { return u }

func (u *tableUnit) drop(ctx context.Context, env *domain.RecryptEnv) error {
	if !u.t.Unrehashable {
		return nil
	}
	cond, args := u.t.Where(env.Scope)
	_, err := u.conn.Exec(ctx, "DELETE FROM "+u.t.Name+" WHERE "+cond, args...)
	return err
}

func (u *tableUnit) columnsOf() []string {
	var cs []string
	for _, k := range u.t.Key {
		cs = append(cs, k.Name)
	}
	cs = append(cs, u.t.Extra...)
	for _, c := range u.t.Columns {
		cs = append(cs, c.Name)
	}
	return cs
}

// keyArgs is a keyset's values as the arguments a statement binds: an integer
// key as an int64, the rest as text.
func keyArgs(keys []domain.SealedKey, vals []string) ([]any, error) {
	if len(vals) != len(keys) {
		return nil, domain.Invalid("the recrypt cursor is not one it gave", domain.FieldDetail("cursor", "invalid", "a cursor an earlier call gave"))
	}
	out := make([]any, len(keys))
	for i, k := range keys {
		if k.Int {
			n, err := strconv.ParseInt(vals[i], 10, 64)
			if err != nil {
				return nil, domain.Invalid("the recrypt cursor is not one it gave", domain.FieldDetail("cursor", "invalid", "a cursor an earlier call gave"))
			}
			out[i] = n
			continue
		}
		out[i] = vals[i]
	}
	return out, nil
}

// qualified is the key's columns, each named by its table.
func (u *tableUnit) qualified() string { return qualify(u.t.Name, u.t.Key) }

func qualify(table string, keys []domain.SealedKey) string {
	var ns []string
	for _, k := range keys {
		ns = append(ns, table+"."+k.Name)
	}
	return strings.Join(ns, ", ")
}

func names(keys []domain.SealedKey) string {
	var ns []string
	for _, k := range keys {
		ns = append(ns, k.Name)
	}
	return strings.Join(ns, ", ")
}

func marks(n int) string { return strings.TrimSuffix(strings.Repeat("?, ", n), ", ") }

// readRows reads one batch of the table's rows past after as text, by column
// name; a NULL is the absent member.
func (u *tableUnit) readRows(ctx context.Context, scope domain.ScopeKey, after []string, limit int) ([]domain.RecryptRow, error) {
	cols := u.columnsOf()
	sel := make([]string, len(cols))
	for i, c := range cols {
		sel[i] = "CAST(" + c + " AS TEXT)"
	}
	cond, args := u.t.Where(scope)
	q := "SELECT " + strings.Join(sel, ", ") + " FROM " + u.t.Name + " WHERE (" + cond + ")"
	if after != nil {
		ka, err := keyArgs(u.t.Key, after)
		if err != nil {
			return nil, err
		}
		q += " AND (" + u.qualified() + ") > (" + marks(len(ka)) + ")"
		args = append(args, ka...)
	}
	// qualified: an output column named by a CAST takes its column's name, and
	// PostgreSQL's ORDER BY reads an output column before an input one, so a
	// bare "epoch" would order the walk as text
	q += " ORDER BY " + u.qualified() + " LIMIT ?"
	args = append(args, limit)
	rows, err := u.conn.Query(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []domain.RecryptRow
	for rows.Next() {
		vals := make([]nullString, len(cols))
		ptrs := make([]any, len(cols))
		for i := range vals {
			ptrs[i] = &vals[i]
		}
		if err := rows.Scan(ptrs...); err != nil {
			return nil, err
		}
		row := make(domain.RecryptRow, len(cols))
		for i, c := range cols {
			if vals[i].ok {
				row[c] = vals[i].s
			}
		}
		out = append(out, row)
	}
	return out, rows.Err()
}

// nullString scans a text column that may be NULL.
type nullString struct {
	s  string
	ok bool
}

func (n *nullString) Scan(v any) error {
	switch x := v.(type) {
	case nil:
		n.s, n.ok = "", false
	case string:
		n.s, n.ok = x, true
	case []byte:
		n.s, n.ok = string(x), true
	default:
		n.s, n.ok = fmt.Sprint(x), true
	}
	return nil
}

func (u *tableUnit) step(ctx context.Context, env *domain.RecryptEnv, after []string, budget int) (stepResult, error) {
	rows, err := u.readRows(ctx, env.Scope, after, budget)
	if err != nil {
		return stepResult{}, err
	}
	res := stepResult{read: len(rows), done: len(rows) < budget}
	for _, row := range rows {
		n, err := u.convert(ctx, env, row)
		if err != nil {
			return res, err
		}
		res.changed += n
	}
	if len(rows) > 0 {
		last := rows[len(rows)-1]
		res.next = make([]string, len(u.t.Key))
		for i, k := range u.t.Key {
			res.next[i] = last[k.Name]
		}
	}
	return res, nil
}

// convert converts one row's columns and writes them back in one statement,
// each column only if it is still what was read. It returns the columns it
// changed.
func (u *tableUnit) convert(ctx context.Context, env *domain.RecryptEnv, row domain.RecryptRow) (int, error) {
	type change struct {
		col  domain.SealedColumn
		from string
		to   string
	}
	var changes []change
	for _, col := range u.t.Columns {
		text, ok := row[col.Name]
		if !ok || strings.TrimSpace(text) == "" {
			continue
		}
		var homes []string
		if col.Homes != nil {
			homes = col.Homes(row, env.Scope)
		}
		next, err := convertText(ctx, env, text, homes, func(path string) string {
			if col.Class == nil {
				return ""
			}
			return col.Class(row, path)
		})
		if err != nil {
			return 0, fmt.Errorf("%s.%s: %w", u.t.Name, col.Name, err)
		}
		if next != text {
			changes = append(changes, change{col, text, next})
		}
	}
	if env.Survey != nil || len(changes) == 0 {
		return 0, nil
	}
	keys, err := keyArgs(u.t.Key, func() []string {
		v := make([]string, len(u.t.Key))
		for i, k := range u.t.Key {
			v[i] = row[k.Name]
		}
		return v
	}())
	if err != nil {
		return 0, err
	}
	var sets []string
	var args []any
	for _, c := range changes {
		sets = append(sets, c.col.Name+" = "+u.param(c.col))
		args = append(args, c.to)
	}
	var wh []string
	for _, k := range u.t.Key {
		wh = append(wh, k.Name+" = ?")
	}
	args = append(args, keys...)
	for _, c := range changes {
		wh = append(wh, "CAST("+c.col.Name+" AS TEXT) = ?")
		args = append(args, c.from)
	}
	n, err := u.conn.Exec(ctx, "UPDATE "+u.t.Name+" SET "+strings.Join(sets, ", ")+" WHERE "+strings.Join(wh, " AND "), args...)
	if err != nil {
		return 0, err
	}
	if n == 0 {
		// a live writer changed the row between the read and the write: it
		// is read again by the next pass
		return 1, nil
	}
	return len(changes), nil
}

// param is the placeholder of a column's new value: PostgreSQL's json
// columns take their text through a cast.
func (u *tableUnit) param(c domain.SealedColumn) string {
	if u.conn.Postgres() {
		switch c.Type {
		case domain.ColumnJSON:
			return "CAST(? AS json)"
		case domain.ColumnJSONB:
			return "CAST(? AS jsonb)"
		}
	}
	return "?"
}

// ---- one column's text ------------------------------------------------------------------------

// convertText is the text of a column converted: each sealed text of the
// scope sealed again under the current version (and its plaintext's refs
// followed when the plan re-hashes), each clear ref followed. It returns the
// text itself when nothing changed, and counts into the survey, changing
// nothing, when there is one.
func convertText(ctx context.Context, env *domain.RecryptEnv, text string, homes []string, class func(path string) string) (string, error) {
	f := scan(text)
	repl := map[string]string{}
	follow := refsOf(ctx, env, homes)
	for _, c := range f.sealed {
		sv, err := domain.ParseSealed(c.text)
		if err != nil {
			if env.Survey != nil {
				env.Survey.Unreadable++
				continue
			}
			return "", err
		}
		if sv.Scope != env.Scope {
			continue
		}
		if env.Survey != nil {
			env.Survey.Versions[sv.Version]++
		}
		cl := class(c.path)
		if cl == "" {
			return "", domain.New(CodeClass, "a sealed text at "+quoted(c.path)+" has no class the recrypt knows").WithRetryable(false)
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
			return "", err
		}
		plain2 := plain
		if env.Plan.Replaced() {
			if plain2, _, err = rename(plain, follow); err != nil {
				return "", err
			}
		}
		if env.Survey != nil {
			continue
		}
		if sv.Version == env.Plan.Version && string(plain) == string(plain2) {
			continue
		}
		sealed, err := env.Cipher.Seal(ctx, env.Scope, cl, plain2)
		if err != nil {
			return "", err
		}
		repl[c.text] = sealed
	}
	if env.Plan.Replaced() && env.Survey == nil {
		for _, leaf := range f.clear {
			n, _, err := rename([]byte(leaf), follow)
			if err != nil {
				return "", err
			}
			if string(n) != leaf {
				repl[leaf] = string(n)
			}
		}
	}
	return apply(text, f, repl), nil
}

func quoted(path string) string {
	if path == "" {
		return "the column's whole text"
	}
	return path
}

// apply is text with each replacement made: a sealed text inside a quoted
// string, or the token inside a clear one (a bare value is replaced whole).
func apply(text string, f found, repl map[string]string) string {
	if len(repl) == 0 {
		return text
	}
	out := text
	for _, c := range f.sealed {
		if n, ok := repl[c.text]; ok {
			out = strings.ReplaceAll(out, c.text, n)
		}
	}
	for _, leaf := range f.clear {
		if n, ok := repl[leaf]; ok {
			out = strings.ReplaceAll(out, leaf, n)
		}
	}
	return out
}

// SessionIDs are the ids of the sessions whose content is sealed under
// scope: the homes a recrypt of the blob store walks.
func SessionIDs(ctx context.Context, conn domain.SQLConn, scope domain.ScopeKey) ([]string, error) {
	cond, args := sessionWhere(scope)
	rows, err := conn.Query(ctx, "SELECT CAST(id AS TEXT) FROM session WHERE "+cond+" ORDER BY session.id", args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var s nullString
		if err := rows.Scan(&s); err != nil {
			return nil, err
		}
		out = append(out, s.s)
	}
	return out, rows.Err()
}
