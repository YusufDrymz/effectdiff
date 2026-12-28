package mysqlwire

import "time"

// Param is a value bound to a prepared statement.
type Param struct {
	Null     bool
	Type     byte // MYSQL_TYPE_*
	Unsigned bool
	Text     string // the same whether it was sent as text or binary
}

// Query is one command with a statement in it.
type Query struct {
	Conn     int
	Tx       int // counts the transactions of a connection, 0 outside of one
	SQL      string
	Params   []Param
	Rows     int // rows affected by or sent to the client, all results together
	InsertID uint64
	// Code is the error number of the server, "1062" for example. It tells more
	// than the SQLSTATE, which many errors share.
	Code      string
	Message   string
	Aborted   bool // the connection ended before the answer
	Truncated bool // SQL or Params are incomplete, the message was too large
	Dropped   bool // values were left out, too much was waiting for an answer
	Start     time.Time
	Duration  time.Duration
}

type statement struct {
	sql       string
	truncated bool
	params    int
	types     []paramType // from the last execution that sent them
	long      map[int][]byte
	longSize  int
	longCut   bool
	dropped   bool
	cursor    *Query // open, reported once all rows are fetched or it is closed
}

type paramType struct {
	typ      byte
	unsigned bool
}
