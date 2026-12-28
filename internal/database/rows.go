package database

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// Rows are read with logical decoding through the SQL functions. The plugin is
// test_decoding, not pgoutput: pgoutput needs a publication, and with one
// PostgreSQL rejects UPDATE and DELETE on tables without a replica identity,
// which the service would notice. The SQL functions need no replication
// protocol and only return what is committed when they are called.

const (
	watchTimeout = 30 * time.Second
	closeTimeout = 5 * time.Second
)

// fullRows makes PostgreSQL log whole old rows. Without a publication this never
// makes a write fail. Tables created later, or with an identity chosen by the
// user, stay as they are and their old rows are only partly known. The replica
// role keeps event triggers of the user from reacting to the ALTER.
const fullRows = `DO $$
DECLARE t regclass;
BEGIN
	SET LOCAL session_replication_role = replica;
	SET LOCAL lock_timeout = '5s';
	FOR t IN
		SELECT c.oid FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
		WHERE c.relkind = 'r' AND c.relreplident = 'd' AND c.relpersistence = 'p'
			AND n.nspname <> 'information_schema' AND n.nspname !~ '^pg_'
	LOOP
		EXECUTE format('ALTER TABLE ONLY %s REPLICA IDENTITY FULL', t);
	END LOOP;
END $$`

const columnsSQL = `
SELECT n.nspname, c.relname, c.relreplident = 'f', a.attname, a.attgenerated = 'v',
	coalesce((SELECT array_position(i.indkey::int2[], a.attnum) FROM pg_index i
		WHERE i.indrelid = c.oid AND i.indisprimary AND array_position(i.indkey::int2[], a.attnum) < i.indnkeyatts), -1),
	a.atttypid
FROM pg_class c
JOIN pg_namespace n ON n.oid = c.relnamespace
JOIN pg_attribute a ON a.attrelid = c.oid AND a.attnum > 0 AND NOT a.attisdropped
WHERE c.relkind IN ('r', 'p') AND n.nspname <> 'information_schema' AND n.nspname !~ '^pg_'
ORDER BY c.oid, a.attnum`

type table struct {
	full    bool // old rows are complete
	columns []Column
	virtual []string // computed on read, so the log only has NULL for them
	key     []string
}

// RowWatcher collects the rows committed in the database of the service. It is
// not safe for concurrent use.
type RowWatcher struct {
	key    string
	conn   *pgx.Conn
	slot   string
	tables map[[2]string]*table
	types  map[string]uint32
}

// WatchRows starts watching the database. Call it after Setup or Reset, before
// the service starts. Reset ends the watcher. An error means this server cannot
// report rows; everything else keeps working.
func (p *Postgres) WatchRows(ctx context.Context) (*RowWatcher, error) {
	ctx, cancel := context.WithTimeout(ctx, watchTimeout)
	defer cancel()
	w := &RowWatcher{key: p.spec.Key, tables: map[[2]string]*table{}, types: map[string]uint32{}}
	cfg, err := pgx.ParseConfig(p.Vars(p.addr)[p.spec.Key+".url"])
	if err != nil {
		return nil, w.failed(err)
	}
	// The text of values must not depend on settings the setup steps gave the
	// database. The last two keep those from stopping the watcher itself.
	for name, v := range map[string]string{
		"DateStyle": "ISO, YMD", "TimeZone": "UTC", "IntervalStyle": "postgres",
		"extra_float_digits": "1", "bytea_output": "hex", "search_path": "pg_catalog",
		"client_encoding": "UTF8", "synchronous_commit": "on",
		"statement_timeout": "0", "default_transaction_read_only": "off",
	} {
		cfg.RuntimeParams[name] = v
	}
	if w.conn, err = pgx.ConnectConfig(ctx, cfg); err != nil {
		return nil, w.failed(err)
	}
	if err := w.start(ctx); err != nil {
		_ = w.Close()
		return nil, w.failed(err)
	}
	return w, nil
}

func (w *RowWatcher) start(ctx context.Context) error {
	if _, err := w.conn.Exec(ctx, fullRows); err != nil {
		return err
	}
	if err := w.load(ctx); err != nil {
		return err
	}
	// Temporary: the server drops it with the connection, however that ends.
	return w.conn.QueryRow(ctx, "SELECT slot_name::text FROM pg_create_logical_replication_slot('effectdiff_' || pg_backend_pid(), 'test_decoding', true)").Scan(&w.slot)
}

func (w *RowWatcher) failed(err error) error {
	return fmt.Errorf("%s: row changes: %w", w.key, err)
}

// load reads the tables and types. Tables that were dropped since the last call
// are kept, their last changes may still be unread.
func (w *RowWatcher) load(ctx context.Context) error {
	rows, err := w.conn.Query(ctx, columnsSQL)
	if err != nil {
		return err
	}
	fresh := map[[2]string]*table{}
	keys := map[[2]string]map[int]string{}
	var (
		name    [2]string
		full    bool
		col     Column
		virtual bool
		keyPos  int
	)
	_, err = pgx.ForEachRow(rows, []any{&name[0], &name[1], &full, &col.Name, &virtual, &keyPos, &col.OID}, func() error {
		t := fresh[name]
		if t == nil {
			t = &table{full: full}
			fresh[name], keys[name] = t, map[int]string{}
		}
		if virtual {
			t.virtual = append(t.virtual, col.Name)
			return nil
		}
		t.columns = append(t.columns, col)
		if keyPos >= 0 {
			keys[name][keyPos] = col.Name
		}
		return nil
	})
	if err != nil {
		return err
	}
	for name, t := range fresh {
		for i := 0; i < len(keys[name]); i++ {
			t.key = append(t.key, keys[name][i]) // int2vector counts from 0
		}
		w.tables[name] = t
	}

	// format_type gives the names test_decoding writes.
	rows, err = w.conn.Query(ctx, "SELECT format_type(oid, NULL), oid FROM pg_type")
	if err != nil {
		return err
	}
	var typ string
	var oid uint32
	_, err = pgx.ForEachRow(rows, []any{&typ, &oid}, func() error {
		w.types[typ] = oid
		return nil
	})
	return err
}

// Next returns the changes committed since the last call, in commit order.
func (w *RowWatcher) Next(ctx context.Context) ([]Change, error) {
	// The server runs with synchronous_commit off and decoding stops at what is
	// flushed. A synchronous commit of our own flushes everything before it. It
	// has to write something besides the commit, or PostgreSQL does not wait:
	// the message does that without touching the database.
	if _, err := w.conn.Exec(ctx, "SELECT pg_logical_emit_message(true, 'effectdiff', '')"); err != nil {
		return nil, w.failed(err)
	}
	rows, err := w.conn.Query(ctx, `SELECT data FROM pg_logical_slot_get_changes($1, NULL, NULL,
		'include-xids', '1', 'include-timestamp', '1', 'skip-empty-xacts', '1')`, w.slot)
	if err != nil {
		return nil, w.failed(err)
	}
	data, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, w.failed(err)
	}
	// Our own message is always there, only rows are worth the catalog query.
	if !slices.ContainsFunc(data, func(d string) bool { return strings.HasPrefix(d, "table ") }) {
		return nil, nil
	}
	if err := w.load(ctx); err != nil {
		return nil, w.failed(err)
	}
	changes, err := w.changes(data)
	if err != nil {
		return nil, w.failed(err)
	}
	return changes, nil
}

func (w *RowWatcher) changes(data []string) ([]Change, error) {
	var (
		out   []Change
		xid   uint32
		first int // of the open transaction
	)
	for _, d := range data {
		switch {
		case strings.HasPrefix(d, "BEGIN "):
			if _, err := fmt.Sscanf(d, "BEGIN %d", &xid); err != nil {
				return nil, fmt.Errorf("%w: %w", errDecode, err)
			}
			first = len(out)
		case strings.HasPrefix(d, "COMMIT "):
			at, err := parseCommit(d)
			if err != nil {
				return nil, err
			}
			for i := first; i < len(out); i++ {
				out[i].Commit = at
			}
		case strings.HasPrefix(d, "table "):
			l, err := parseLine(d)
			if err != nil {
				return nil, err
			}
			for _, name := range l.tables {
				c := w.change(name, l)
				c.XID = xid
				out = append(out, c)
			}
		}
	}
	return out, nil
}

func (w *RowWatcher) change(name [2]string, l line) Change {
	t := w.tables[name]
	if t == nil { // created and dropped between two calls
		t = &table{}
	}
	c := Change{Schema: name[0], Table: name[1], Op: l.op, Key: slices.Clone(t.key)}
	c.New, c.Old = w.columns(t, l.new), w.columns(t, l.old)
	// test_decoding leaves NULL columns out of old rows. With complete old rows
	// a missing column was NULL.
	if t.full && c.Old != nil {
		all := c.New
		if all == nil {
			all = t.columns
		}
		old := make([]Column, len(all))
		for i, col := range all {
			if j := indexColumn(c.Old, col.Name); j >= 0 {
				old[i] = c.Old[j]
			} else {
				old[i] = Column{Name: col.Name, OID: col.OID, Null: true}
			}
		}
		c.Old = old
	}
	for i, col := range c.New {
		if j := indexColumn(c.Old, col.Name); col.Unchanged && j >= 0 {
			c.New[i].Text = c.Old[j].Text
		}
	}
	return c
}

func (w *RowWatcher) columns(t *table, values []value) []Column {
	var out []Column
	for _, v := range values {
		if slices.Contains(t.virtual, v.Name) {
			continue
		}
		v.OID = w.types[v.typ]
		out = append(out, v.Column)
	}
	return out
}

func indexColumn(columns []Column, name string) int {
	return slices.IndexFunc(columns, func(c Column) bool { return c.Name == name })
}

// Close drops the slot and disconnects. A connection that Reset already closed
// is not an error, the server has dropped the slot then.
func (w *RowWatcher) Close() error {
	ctx, cancel := context.WithTimeout(context.Background(), closeTimeout)
	defer cancel()
	if w.slot != "" && !w.conn.IsClosed() {
		// Dropped here so that it is gone when Close returns.
		_, _ = w.conn.Exec(ctx, "SELECT pg_drop_replication_slot($1)", w.slot)
		w.slot = ""
	}
	_ = w.conn.Close(ctx)
	return nil
}
