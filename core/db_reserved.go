package core

import (
	"database/sql"
	"errors"
	"sync"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
)

// ruxbase: a delete running inside a transaction holds a connection of the main pool while the API
// rules of the subscribers are checked outside of it. Taking those checks from the same pool can
// leave every connection held by a delete that waits for one more, so they have a small pool of
// their own. Its queries are reads that never wait on the deletes, so it always makes progress.

// reservedReadConns is the max number of connections of the reserved pool (opened on demand).
const reservedReadConns = 4

type reservedPool struct {
	mu sync.Mutex
	// connect opens the pool the same way as the main one; set when the app database opens
	connect func() (*sql.DB, error)
	db      *dbx.DB
}

// ReservedReadApp returns a view of the app whose data queries run on the reserved pool.
func (app *BaseApp) ReservedReadApp() (App, error) {
	root := app.rootNonTransactionalApp()
	if root.reserved == nil || root.dataDB == nil {
		return nil, errors.New("the app database is not open")
	}

	db, err := root.reserved.open(root.config.ConnMaxLifetime)
	if err != nil {
		return nil, err
	}

	clone := *root
	clone.concurrentDB = db
	clone.nonconcurrentDB = db
	clone.dataDB = db // lookups that bypass the builders (eg. a collection cache miss)

	return &clone, nil
}

func (p *reservedPool) setConnector(connect func() (*sql.DB, error)) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.connect = connect
}

func (p *reservedPool) open(maxLifetime time.Duration) (*dbx.DB, error) {
	p.mu.Lock()
	defer p.mu.Unlock()

	if p.db != nil {
		return p.db, nil
	}
	if p.connect == nil {
		return nil, errors.New("the app database is not open")
	}

	conn, err := p.connect()
	if err != nil {
		return nil, err
	}
	conn.SetMaxOpenConns(reservedReadConns)
	conn.SetMaxIdleConns(reservedReadConns)
	conn.SetConnMaxIdleTime(3 * time.Minute)
	conn.SetConnMaxLifetime(maxLifetime)
	p.db = dbx.NewFromDB(conn, "pgx")

	return p.db, nil
}

func (p *reservedPool) close() error {
	p.mu.Lock()
	defer p.mu.Unlock()

	if p.db == nil {
		return nil
	}
	err := p.db.Close()
	p.db = nil

	return err
}
