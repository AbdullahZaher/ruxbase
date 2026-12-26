package core

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
)

var savepointSeq uint64

// ErrSavepointRecovery means the enclosing physical transaction must roll back.
var ErrSavepointRecovery = errors.New("savepoint recovery failed")

type txFailureState struct {
	mu  sync.Mutex
	err error
}

func (s *txFailureState) mark(err error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.err = errors.Join(s.err, ErrSavepointRecovery, err)
	return s.err
}

func (s *txFailureState) failure() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.err
}

// RunInTransaction wraps fn into a transaction for the regular app database.
//
// It is safe to nest RunInTransaction calls as long as you use the callback's txApp.
func (app *BaseApp) RunInTransaction(fn func(txApp App) error) error {
	return app.RunInTransactionWithContext(context.Background(), fn)
}

// ruxbase: RunInTransactionWithContext wraps fn into a transaction for the regular app database
// with explicit context, cancellation boundary support, and SAVEPOINT nested transactions.
//
// It is safe to nest RunInTransactionWithContext calls as long as you use the callback's txApp.
func (app *BaseApp) RunInTransactionWithContext(ctx context.Context, fn func(txApp App) error) error {
	return app.runInTransactionWithContext(ctx, app.NonconcurrentDB(), fn, false)
}

// AuxRunInTransaction wraps fn into a transaction for the auxiliary app database.
//
// It is safe to nest RunInTransaction calls as long as you use the callback's txApp.
func (app *BaseApp) AuxRunInTransaction(fn func(txApp App) error) error {
	return app.AuxRunInTransactionWithContext(context.Background(), fn)
}

// AuxRunInTransactionWithContext wraps fn into a transaction for the auxiliary app database
// with explicit context and cancellation boundary support.
//
// It is safe to nest AuxRunInTransactionWithContext calls as long as you use the callback's txApp.
func (app *BaseApp) AuxRunInTransactionWithContext(ctx context.Context, fn func(txApp App) error) error {
	return app.runInTransactionWithContext(ctx, app.AuxNonconcurrentDB(), fn, true)
}

func (app *BaseApp) runInTransactionWithContext(ctx context.Context, db dbx.Builder, fn func(txApp App) error, isForAuxDB bool) error {
	if err := ctx.Err(); err != nil {
		return err
	}

	switch txOrDB := db.Unwrap().(type) {
	case *dbx.Tx:
		if app.txInfo == nil {
			return errors.New("missing physical transaction state")
		}
		state := app.txInfo.mainFailure
		if isForAuxDB {
			state = app.txInfo.auxFailure
		}
		if state == nil {
			return errors.New("missing physical transaction failure state")
		}
		if err := state.failure(); err != nil {
			return err
		}
		// Nested transaction: isolate child failure using a PostgreSQL SAVEPOINT
		seq := atomic.AddUint64(&savepointSeq, 1)
		spName := fmt.Sprintf("rb_sp_%d_%d", time.Now().UnixNano(), seq)

		if _, err := txOrDB.NewQuery("SAVEPOINT " + spName).WithContext(ctx).Execute(); err != nil {
			return state.mark(fmt.Errorf("failed to create savepoint %s: %w", spName, err))
		}

		childTxApp := app.createNestedTxApp(txOrDB, isForAuxDB)

		fnErr := fn(childTxApp)

		if fnErr != nil {
			// Recovery is bounded and independent of a canceled child context.
			// Never release a savepoint whose rollback failed.
			cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			defer cancel()
			if _, err := txOrDB.NewQuery("ROLLBACK TO SAVEPOINT " + spName).WithContext(cleanupCtx).Execute(); err != nil {
				fnErr = errors.Join(fnErr, state.mark(err))
			} else if _, err := txOrDB.NewQuery("RELEASE SAVEPOINT " + spName).WithContext(cleanupCtx).Execute(); err != nil {
				fnErr = errors.Join(fnErr, state.mark(err))
			}

			if childTxApp.txInfo != nil {
				_ = childTxApp.txInfo.runAfterFuncs(fnErr)
			}
			return fnErr
		}

		if _, err := txOrDB.NewQuery("RELEASE SAVEPOINT " + spName).WithContext(ctx).Execute(); err != nil {
			fatalErr := state.mark(fmt.Errorf("failed to release savepoint %s: %w", spName, err))
			_ = childTxApp.txInfo.runAfterFuncs(fatalErr)
			return fatalErr
		}

		// Promote child afterFuncs to parent transaction so they execute on root commit
		if childTxApp.txInfo != nil && app.txInfo != nil {
			app.txInfo.mu.Lock()
			childTxApp.txInfo.mu.Lock()
			app.txInfo.afterFuncs = append(app.txInfo.afterFuncs, childTxApp.txInfo.afterFuncs...)
			childTxApp.txInfo.afterFuncs = nil
			childTxApp.txInfo.mu.Unlock()
			app.txInfo.mu.Unlock()
		}

		return nil

	case *dbx.DB:
		var txApp *BaseApp
		var fnSucceeded bool // ruxbase
		txErr := txOrDB.TransactionalContext(ctx, nil, func(tx *dbx.Tx) error {
			txApp = app.createTxApp(tx, isForAuxDB)
			err := fn(txApp)
			state := txApp.txInfo.mainFailure
			if isForAuxDB {
				state = txApp.txInfo.auxFailure
			}
			if failure := state.failure(); failure != nil {
				return errors.Join(err, failure)
			}
			fnSucceeded = err == nil // ruxbase
			return err
		})

		// ruxbase: a failed commit may still be applied (see isUnknownCommitError)
		if txErr != nil && fnSucceeded {
			txErr = &commitError{txErr}
		}

		// execute all after event calls on transaction complete
		if txApp != nil && txApp.txInfo != nil {
			afterFuncErr := txApp.txInfo.runAfterFuncs(txErr)
			if afterFuncErr != nil {
				return errors.Join(txErr, afterFuncErr)
			}
		}

		return txErr

	default:
		return errors.New("failed to start transaction (unknown db type)")
	}
}

// rootNonTransactionalApp returns the root non-transactional application instance.
func (app *BaseApp) rootNonTransactionalApp() *BaseApp {
	root := app
	for root.txInfo != nil && root.txInfo.parent != nil {
		root = root.txInfo.parent
	}
	return root
}

// createTxApp shallow clones the current app and assigns a new tx state.
func (app *BaseApp) createTxApp(tx *dbx.Tx, isForAuxDB bool) *BaseApp {
	clone := *app

	if isForAuxDB {
		clone.auxConcurrentDB = &contextDBBuilder{tx, app.Context()}
		clone.auxNonconcurrentDB = clone.auxConcurrentDB
	} else {
		clone.concurrentDB = &contextDBBuilder{tx, app.Context()}
		clone.nonconcurrentDB = clone.concurrentDB
	}

	clone.txInfo = &TxAppInfo{
		parent:     app.rootNonTransactionalApp(),
		isForAuxDB: isForAuxDB,
	}
	if app.txInfo != nil {
		clone.txInfo.mainFailure = app.txInfo.mainFailure
		clone.txInfo.auxFailure = app.txInfo.auxFailure
	}
	if isForAuxDB {
		clone.txInfo.auxFailure = &txFailureState{}
	} else {
		clone.txInfo.mainFailure = &txFailureState{}
		clone.mainTx = &mainTxState{info: clone.txInfo} // ruxbase
	}

	return &clone
}

// createNestedTxApp shallow clones the current app for a nested transaction.
func (app *BaseApp) createNestedTxApp(tx *dbx.Tx, isForAuxDB bool) *BaseApp {
	clone := *app

	if isForAuxDB {
		clone.auxConcurrentDB = tx
		clone.auxNonconcurrentDB = tx
	} else {
		clone.concurrentDB = tx
		clone.nonconcurrentDB = tx
	}

	clone.txInfo = &TxAppInfo{
		parent:     app.rootNonTransactionalApp(),
		isForAuxDB: isForAuxDB,
	}
	clone.txInfo.mainFailure = app.txInfo.mainFailure
	clone.txInfo.auxFailure = app.txInfo.auxFailure

	return &clone
}

// TxAppInfo represents an active transaction context associated to an existing app instance.
type TxAppInfo struct {
	parent      *BaseApp
	completed   atomic.Bool // ruxbase: the after callbacks have started
	reload      func()      // ruxbase: collections reload that runs before the after callbacks
	afterFuncs  []func(txErr error) error
	beforeAfter func() // ruxbase: see BeforeComplete
	mu          sync.Mutex
	isForAuxDB  bool
	mainFailure *txFailureState
	auxFailure  *txFailureState
}

// OnComplete registers the provided callback that will be invoked
// once the related transaction ends (either completes successfully or rollbacked with an error).
//
// The callback receives the transaction error (if any) as its argument.
// Any additional errors returned by the OnComplete callbacks will be
// joined together with txErr when returning the final transaction result.
func (a *TxAppInfo) OnComplete(fn func(txErr error) error) {
	a.mu.Lock()
	defer a.mu.Unlock()

	a.afterFuncs = append(a.afterFuncs, fn)
}

// ruxbase: BeforeComplete registers a function that is called after the
// transaction ended and before its OnComplete callbacks, eg. to wait for a
// goroutine that still uses the transaction. It must be registered on the
// app of a root transaction, before the callback that needs the wait.
func (a *TxAppInfo) BeforeComplete(fn func()) {
	a.mu.Lock()
	defer a.mu.Unlock()

	a.beforeAfter = fn
}

// note: can be called only once because TxAppInfo is cleared
func (a *TxAppInfo) runAfterFuncs(txErr error) error {
	// ruxbase: not under the lock, the awaited goroutine may register callbacks
	a.mu.Lock()
	beforeAfter := a.beforeAfter
	a.beforeAfter = nil
	a.mu.Unlock()
	if beforeAfter != nil {
		beforeAfter()
	}

	a.completed.Store(true) // ruxbase

	a.mu.Lock()
	defer a.mu.Unlock()

	// ruxbase: first, so that the callbacks see the current collections and
	// a failing one can't prevent it
	if a.reload != nil {
		a.reload()
		a.reload = nil
	}

	var errs []error

	for _, call := range a.afterFuncs {
		if err := call(txErr); err != nil {
			errs = append(errs, err)
		}
	}

	a.afterFuncs = nil

	if len(errs) > 0 {
		return fmt.Errorf("transaction afterFunc errors: %w", errors.Join(errs...))
	}

	return nil
}
