package persist

import (
	"database/sql"
	"sync"
)

// Notify associates a small, best-effort hint with the caller's Update
// transaction. Like the transaction body it is synchronous. No data or
// success state depends on delivery. The observer must not wait for clients.
// Unmanaged transactions and stores with no observer do no extra work.
type notice struct{ topic, key string }
type noticeSet map[notice]struct{}

var transactions sync.Map // *sql.Tx -> *noticeSet, only until Update returns

func Notify(tx *sql.Tx, topic, key string) {
	raw, ok := transactions.Load(tx)
	if !ok || topic == "" || key == "" {
		return
	}
	queue := raw.(*noticeSet)
	if *queue == nil {
		*queue = make(noticeSet)
	}
	(*queue)[notice{topic, key}] = struct{}{}
}
