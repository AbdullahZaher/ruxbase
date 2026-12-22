package core

import (
	"log/slog"
	"sync"
	"sync/atomic"
)

// ruxbase: the shared collections cache keeps the result of the latest started
// load, and a transaction that changes collections reads them from the database
// until it ends.

// collectionsCacheOrder is shared by the app and its transaction clones.
type collectionsCacheOrder struct {
	mu     sync.Mutex
	issued atomic.Uint64
	stored uint64
}

// mainTxState is the state of a physical transaction of the main database. It is
// shared by all apps derived from it, including savepoint and aux transaction apps.
type mainTxState struct {
	info    *TxAppInfo // completes with the physical transaction
	changed atomic.Bool
}

// publishCachedCollections stores the collections loaded with the ticket
// unless a load with a newer ticket was already stored.
//
// A nil list makes the readers query the database.
func (app *BaseApp) publishCachedCollections(ticket uint64, collections []*Collection) {
	app.collectionsOrder.mu.Lock()
	defer app.collectionsOrder.mu.Unlock()

	if ticket < app.collectionsOrder.stored {
		return
	}
	app.collectionsOrder.stored = ticket
	app.Store().Set(StoreKeyCachedCollections, collections)
}

// cachedCollections returns the collections cache usable by this app instance
// (nil if the collections have to be queried).
func (app *BaseApp) cachedCollections() []*Collection {
	if app.mainTx != nil && app.mainTx.changed.Load() {
		return nil
	}

	collections, _ := app.Store().Get(StoreKeyCachedCollections).([]*Collection)

	return collections
}

// cachedCollectionsOf returns the collections cache of any App implementation.
func cachedCollectionsOf(app App) []*Collection {
	if holder, ok := app.(interface{ cachedCollections() []*Collection }); ok {
		return holder.cachedCollections()
	}

	collections, _ := app.Store().Get(StoreKeyCachedCollections).([]*Collection)

	return collections
}

// deferCollectionsReload reports whether the app is in a transaction and in that
// case schedules the reload of the shared cache for when the transaction ends,
// before its after callbacks.
func (app *BaseApp) deferCollectionsReload() bool {
	if app.mainTx == nil {
		return false
	}

	app.mainTx.changed.Store(true)

	info := app.mainTx.info
	root := info.parent
	reload := func() {
		if err := root.ReloadCachedCollections(); err != nil {
			root.Logger().Warn("Failed to reload collections cache after transaction", slog.String("error", err.Error()))
		}
	}

	// the transaction already ended (locking here from an after callback would deadlock)
	if info.completed.Load() {
		reload()
		return true
	}

	info.mu.Lock()
	info.reload = reload
	info.mu.Unlock()

	return true
}

// deferCollectionsReloadOf is deferCollectionsReload for any App implementation.
func deferCollectionsReloadOf(app App) {
	if holder, ok := app.(interface{ deferCollectionsReload() bool }); ok {
		holder.deferCollectionsReload()
	}
}
