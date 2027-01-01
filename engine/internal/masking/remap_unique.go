package masking

import (
	"context"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"
)

// Swapping indexed values holds the rows and their old and new keys
// in memory together. Larger tables must keep their normal chunks.
const maxShapeRows = 200_000

func canStageShape(t Table) bool {
	return t.Rows >= 0 && t.Rows <= maxShapeRows
}

// Include a referencing column so its checks see the parent's mapping.
func chunkedTextKeys(tables []Table) map[string]bool {
	keys := map[string]bool{}
	for _, t := range tables {
		if canStageShape(t) {
			continue
		}
		for _, c := range t.Columns {
			if inUnique(c) {
				keys[t.String()+"."+c.Name] = true
			}
		}
	}
	return keys
}

func (tp TablePlan) swapsTextKeys() bool {
	for _, a := range tp.Columns {
		if indexedShape(a) {
			return true
		}
	}
	return false
}

func indexedShape(a Assignment) bool {
	return a.Transform == shapeRemap && inUnique(a.Column)
}

// An immediate unique index sees each update. A swap needs an unused
// value inside the same transaction, even when both final values fit.
// Move only values another row will need. Keep every constraint active.
func (e *Executor) stageShape(ctx context.Context, tx pgx.Tx, tp TablePlan, rows []chunkRow, i int) error {
	a := tp.Columns[i]
	col := e.keys.Column(tp.Table, a)
	tr, _ := Lookup(a.Transform)
	// Reserve both spellings for citext, lower() and blank padded keys.
	fold := func(s string) string { return strings.ToLower(strings.TrimRight(s, " ")) }
	used := make(map[string]bool, len(rows))
	targets := make(map[string]bool, len(rows))
	before := make([]string, len(rows))
	for j, row := range rows {
		v := row.values[i]
		if v == nil {
			continue
		}
		before[j] = fold(*v)
		used[before[j]] = true
		out, err := tr.Apply(e.key, col, v)
		if err != nil {
			return err
		}
		row.values[i] = out
		target := fold(*out)
		used[target] = true
		if target != before[j] {
			targets[target] = true
		}
	}

	tp.Columns = []Assignment{a}
	query := tp.Compile().SQL + " RETURNING " + strings.Join(tp.Table.dialect().RowKey(tp), ", ")
	batch := &pgx.Batch{}
	var moved []int
	failure := func() error {
		return fmt.Errorf("masking: cannot move overlapping values in %s.%s under its existing constraints", tp.Table, a.Column.Name)
	}
	limit, limited := charLimit(a.Column)
	next := 0
	for j, old := range before {
		if !targets[old] || rows[j].values[i] == nil {
			continue
		}
		var token string
		for {
			// Private use characters have no case and each takes one character.
			token = string(rune(0xe000 + next%6400))
			for n := next / 6400; n > 0; n /= 6400 {
				token += string(rune(0xe000 + n%6400))
			}
			if limited && len([]rune(token)) > limit {
				return failure()
			}
			next++
			if !used[token] {
				break
			}
		}
		args := make([]any, 0, tp.AddressWidth()+1)
		for _, k := range rows[j].key {
			args = append(args, k)
		}
		batch.Queue(query, append(args, token)...)
		moved = append(moved, j)
	}
	if len(moved) == 0 {
		return nil
	}
	result := tx.SendBatch(ctx, batch)
	for _, j := range moved {
		// A changed primary key or ctid is the address for the final write.
		key := rows[j].key
		dest := make([]any, len(key))
		for k := range key {
			dest[k] = &key[k]
		}
		if err := result.QueryRow().Scan(dest...); err != nil {
			_ = result.Close()
			return failure()
		}
	}
	if err := result.Close(); err != nil {
		return failure()
	}
	return nil
}
