package migratetest

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/loaapp/arbor/domain"
)

// A fixture for the data steps' proofs on a real database (docs/2026-12-29-
// design-migrations.md §7, wave M7): a table of items, and a step that works it
// in batches and can be killed in the middle of one.

// Items is how many rows ItemsHistory writes.
const Items = 7

// ItemsHistory is a store with a table of items (version 1, its data step writes
// the rows) and the step under test as version 2.
func ItemsHistory(bf *domain.Backfill) []domain.Migration {
	create := `CREATE TABLE bf_item (id TEXT PRIMARY KEY, body TEXT NOT NULL);`
	return []domain.Migration{
		{Store: "bf", Version: 1, Name: "items", Kind: domain.MigrationBaseline,
			SQL: map[string]string{domain.DriverSQLite: create, domain.DriverPostgres: create},
			Data: func(ctx context.Context, tx domain.MigrationTx) error {
				for i := 1; i <= Items; i++ {
					if err := tx.Exec(ctx, fmt.Sprintf(`INSERT INTO bf_item (id, body) VALUES ('i%d', 'body %d')`, i, i)); err != nil {
						return err
					}
				}
				return nil
			}},
		{Store: "bf", Version: 2, Name: "upper", Kind: domain.MigrationData,
			SQL:      map[string]string{domain.DriverSQLite: "-- upper-case every body\n", domain.DriverPostgres: "-- upper-case every body\n"},
			Backfill: bf},
	}
}

// UpperStep upper-cases each body past the cursor through a compare-and-set:
// idempotent, since an upper-cased body is left as it is. kill is the batch
// (from 1) that writes its first row and dies.
func UpperStep(kill *int, seen *int) *domain.Backfill {
	return &domain.Backfill{Step: func(ctx context.Context, b *domain.BackfillBatch) error {
		*seen++
		rs, err := b.Conn.Query(ctx, `SELECT id, body FROM bf_item WHERE id > ? ORDER BY id LIMIT ?`, b.Cursor, b.Budget)
		if err != nil {
			return err
		}
		type row struct{ id, body string }
		var got []row
		for rs.Next() {
			var r row
			if err := rs.Scan(&r.id, &r.body); err != nil {
				rs.Close()
				return err
			}
			got = append(got, r)
		}
		rs.Close()
		for i, r := range got {
			if up := strings.ToUpper(r.body); up != r.body {
				swapped, err := b.Swap(ctx, "bf_item", map[string]any{"id": r.id}, "body", domain.ColumnText, r.body, up)
				if err != nil {
					return err
				}
				if swapped {
					b.Changed++
				}
			}
			b.Next = r.id
			if *kill == *seen && i == 0 {
				*kill = 0
				return errors.New("killed mid-batch")
			}
		}
		b.Read, b.Done = len(got), len(got) < b.Budget
		return nil
	}}
}
