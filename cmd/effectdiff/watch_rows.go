package main

import (
	"context"
	"slices"

	"github.com/YusufDrymz/effectdiff/internal/database"
	"github.com/YusufDrymz/effectdiff/internal/observe"
)

// watcher reads the rows that change in one database. It is dropped after an
// error, the statements are still there to compare.
type watcher struct {
	source string
	rows   *database.RowWatcher
	failed bool
}

func (v *version) watchRows(ctx context.Context) {
	if v.onRows == nil {
		return
	}
	for _, db := range v.databases {
		if _, ok := db.(*database.Redis); ok {
			continue // it has no rows
		}
		w := &watcher{source: db.Key()}
		v.watchers = append(v.watchers, w)
		pg, ok := db.(*database.Postgres)
		if !ok {
			w.failed = true // the statements have to do
			continue
		}
		rows, err := pg.WatchRows(ctx)
		if err != nil {
			w.failed = true
			v.onError(err)
			continue
		}
		w.rows = rows
		v.closers = append(v.closers, func() { _ = rows.Close() })
	}
}

// readRows passes on what changed since the last call.
func (v *version) readRows(ctx context.Context) {
	for _, w := range v.watchers {
		if w.failed {
			continue
		}
		changes, err := w.rows.Next(ctx)
		if err != nil {
			w.failed = true
			if ctx.Err() == nil {
				v.onError(err)
			}
			continue
		}
		v.onRows(w.source, rowChanges(changes))
	}
}

// knowsRows reports whether every change was seen.
func (v *version) knowsRows() bool {
	return len(v.watchers) > 0 && !slices.ContainsFunc(v.watchers, func(w *watcher) bool { return w.failed })
}

func rowChanges(in []database.Change) []observe.RowChange {
	columns := func(in []database.Column) []observe.Column {
		var out []observe.Column
		for _, c := range in {
			out = append(out, observe.Column{Name: c.Name, Text: c.Text, Null: c.Null, Unchanged: c.Unchanged})
		}
		return out
	}
	out := make([]observe.RowChange, len(in))
	for i, c := range in {
		out[i] = observe.RowChange{Commit: c.Commit, Table: c.Table, Op: c.Op, Old: columns(c.Old), New: columns(c.New), Key: c.Key}
	}
	return out
}
