package sqlplane

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"github.com/loaapp/arbor/domain"
)

// Forms is the walk over a table whose clear columns hold the digest forms of
// texts sealed beside them (domain.FormTable): when the digest key of an
// app's scope is replaced, each form is made again from its sealed text under
// the new generation. It does nothing for another scope or for a recrypt that
// replaces no digest key. Re-sealing the sealed texts themselves is the
// table's own (domain.SealedTable).
func Forms(t domain.FormTable) Unit { return formUnit{t: t} }

type formUnit struct{ t domain.FormTable }

func (u formUnit) unit(conn domain.SQLConn) unit { return &formWalk{conn: conn, t: u.t} }

type formWalk struct {
	conn domain.SQLConn
	t    domain.FormTable
}

func (w *formWalk) label() string { return w.t.Name + " forms" }

func (w *formWalk) drop(context.Context, *domain.RecryptEnv) error { return nil }

func (w *formWalk) columns() []string {
	var cs []string
	for _, k := range w.t.Key {
		cs = append(cs, k.Name)
	}
	cs = append(cs, w.t.Extra...)
	for _, c := range w.t.Columns {
		cs = append(cs, c.Name)
	}
	return cs
}

func (w *formWalk) step(ctx context.Context, env *domain.RecryptEnv, after []string, budget int) (stepResult, error) {
	if env.Scope.Kind() != domain.ScopeApp || !env.Plan.Replaced() {
		return stepResult{done: true}, nil
	}
	cols := w.columns()
	sel := make([]string, len(cols))
	for i, c := range cols {
		sel[i] = "CAST(" + c + " AS TEXT)"
	}
	cond, args := w.t.Where(env.Scope.App())
	q := "SELECT " + strings.Join(sel, ", ") + " FROM " + w.t.Name + " WHERE (" + cond + ")"
	if after != nil {
		ka, err := keyArgs(w.t.Key, after)
		if err != nil {
			return stepResult{}, err
		}
		q += " AND (" + qualify(w.t.Name, w.t.Key) + ") > (" + marks(len(ka)) + ")"
		args = append(args, ka...)
	}
	q += " ORDER BY " + qualify(w.t.Name, w.t.Key) + " LIMIT ?"
	args = append(args, budget)
	rows, err := w.conn.Query(ctx, q, args...)
	if err != nil {
		return stepResult{}, err
	}
	var batch []domain.RecryptRow
	for rows.Next() {
		vals := make([]nullString, len(cols))
		ptrs := make([]any, len(cols))
		for i := range vals {
			ptrs[i] = &vals[i]
		}
		if err := rows.Scan(ptrs...); err != nil {
			rows.Close()
			return stepResult{}, err
		}
		row := make(domain.RecryptRow, len(cols))
		for i, c := range cols {
			if vals[i].ok {
				row[c] = vals[i].s
			}
		}
		batch = append(batch, row)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return stepResult{}, err
	}
	res := stepResult{read: len(batch), done: len(batch) < budget}
	open := func(class, sealed string) (string, error) {
		sv, err := domain.ParseSealed(sealed)
		if err != nil {
			return "", err
		}
		b, err := env.Cipher.Open(ctx, sv.Scope, class, sealed)
		return string(b), err
	}
	form := func(plain string) (string, error) {
		d, err := env.Cipher.Digest(ctx, env.Scope, []byte(plain))
		if err != nil {
			return "", err
		}
		return domain.PIIForm(d), nil
	}
	for _, row := range batch {
		changes, err := w.t.Rehash(ctx, row, open, form)
		if err != nil {
			return res, fmt.Errorf("%s: %w", w.t.Name, err)
		}
		if env.Survey != nil || len(changes) == 0 {
			continue
		}
		n, err := w.write(ctx, row, changes)
		if err != nil {
			return res, err
		}
		res.changed += n
	}
	if len(batch) > 0 {
		last := batch[len(batch)-1]
		res.next = make([]string, len(w.t.Key))
		for i, k := range w.t.Key {
			res.next[i] = last[k.Name]
		}
	}
	return res, nil
}

// write sets the changed columns of one row, each only if it is still what
// was read: a row a live node wrote meanwhile is left to the next pass.
func (w *formWalk) write(ctx context.Context, row domain.RecryptRow, changes map[string]string) (int, error) {
	vals := make([]string, len(w.t.Key))
	for i, k := range w.t.Key {
		vals[i] = row[k.Name]
	}
	keys, err := keyArgs(w.t.Key, vals)
	if err != nil {
		return 0, err
	}
	names := make([]string, 0, len(changes))
	for c := range changes {
		names = append(names, c)
	}
	sort.Strings(names)
	var sets, wh []string
	var args []any
	for _, c := range names {
		param := "?"
		if w.conn.Postgres() {
			for _, sc := range w.t.Columns {
				if sc.Name == c {
					switch sc.Type {
					case domain.ColumnJSON:
						param = "CAST(? AS json)"
					case domain.ColumnJSONB:
						param = "CAST(? AS jsonb)"
					}
				}
			}
		}
		sets = append(sets, c+" = "+param)
		args = append(args, changes[c])
	}
	for _, k := range w.t.Key {
		wh = append(wh, k.Name+" = ?")
	}
	args = append(args, keys...)
	for _, c := range names {
		wh = append(wh, "CAST("+c+" AS TEXT) = ?")
		args = append(args, row[c])
	}
	n, err := w.conn.Exec(ctx, "UPDATE "+w.t.Name+" SET "+strings.Join(sets, ", ")+" WHERE "+strings.Join(wh, " AND "), args...)
	if err != nil {
		return 0, err
	}
	if n == 0 {
		return 1, nil
	}
	return len(changes), nil
}
