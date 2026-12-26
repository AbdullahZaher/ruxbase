package core

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"github.com/AbdullahZaher/ruxbase/core/cluster"
	"github.com/AbdullahZaher/ruxbase/tools/cron"
	"github.com/AbdullahZaher/ruxbase/tools/filesystem"
	"github.com/AbdullahZaher/ruxbase/tools/hook"
	"github.com/AbdullahZaher/ruxbase/tools/logger"
	"github.com/AbdullahZaher/ruxbase/tools/mailer"
	"github.com/AbdullahZaher/ruxbase/tools/routine"
	"github.com/AbdullahZaher/ruxbase/tools/store"
	"github.com/AbdullahZaher/ruxbase/tools/subscriptions"
	"github.com/AbdullahZaher/ruxbase/tools/types"
	"github.com/fatih/color"
	"github.com/spf13/cast"
	"golang.org/x/sync/semaphore"
)

const (
	// ruxbase: smaller Postgres pools and the connections max lifetime
	// note: Postgres defaults to max_connections = 100 shared by all
	// clients (and app instances), so the default pools are kept small.
	//
	// The idle connections are the same as the open ones because opening a
	// Postgres connection is expensive (a new server process and the
	// authentication), so a smaller idle pool reopens connections constantly
	// under a moderate load. The unused connections are closed after 3 minutes.
	DefaultDataMaxOpenConns int           = 20
	DefaultDataMaxIdleConns int           = DefaultDataMaxOpenConns
	DefaultAuxMaxOpenConns  int           = 5
	DefaultAuxMaxIdleConns  int           = DefaultAuxMaxOpenConns
	DefaultQueryTimeout     time.Duration = 30 * time.Second

	// DefaultConnMaxLifetime is the max lifetime of the pools connections
	// (so that the connections are rebalanced, eg. after a database failover,
	// and the long lived server processes don't keep growing their caches).
	DefaultConnMaxLifetime time.Duration = 30 * time.Minute

	LocalStorageDirName       string = "storage"
	LocalBackupsDirName       string = "backups"
	LocalAutocertCacheDirName string = ".autocert_cache"
	LocalNotifyDirName        string = ".notify"            // optional watched directory that is used as a cross-platform workaround for synchronizing various runtime states between multiple PocketBase instances pointing to the same pb_data
	LocalTempDirName          string = ".pb_temp_to_delete" // temp pb_data sub directory that will be deleted on each app.Bootstrap()

	// @todo consider removing after backups refactoring
	lostFoundDirName string = "lost+found"

	// ruxbase: the Postgres schema and env variables instead of the SQLite db filenames
	// AuxSchema is the Postgres schema of the auxiliary (logs) tables.
	AuxSchema string = "_aux"

	// DatabaseURLEnv and LogsDatabaseURLEnv are the env variables used as
	// default value for [BaseAppConfig.DatabaseURL] and [BaseAppConfig.LogsDatabaseURL].
	DatabaseURLEnv     string = "DATABASE_URL"
	LogsDatabaseURLEnv string = "RUXBASE_LOGS_URL"

	// ClusterModeEnv is the env variable used as fallback for BaseAppConfig.ClusterMode.
	ClusterModeEnv string = "RUXBASE_CLUSTER"

	// DBMaxConnsEnv and DBConnMaxLifetimeEnv are the env variables used as fallback
	// for [BaseAppConfig.DataMaxOpenConns] and [BaseAppConfig.ConnMaxLifetime].
	DBMaxConnsEnv        string = "RUXBASE_DB_MAX_CONNS"
	DBConnMaxLifetimeEnv string = "RUXBASE_DB_CONN_MAX_LIFETIME"
)

// base dummy context to ensure that it will be different from the other non-app contexts.
//
//nolint:staticcheck
var baseAppCtx = context.WithValue(context.Background(), "pbBaseApp", true)

// FilesManager defines an interface with common methods that files manager models should implement.
type FilesManager interface {
	// BaseFilesPath returns the storage dir path used by the interface instance.
	BaseFilesPath() string
}

// DBConnectFunc defines a database connection initialization function.
//
// The argument is the PostgreSQL connection string (URL or keyword/value DSN).
//
// ruxbase: the argument is a Postgres connection string instead of a SQLite db path
type DBConnectFunc func(dsn string) (*dbx.DB, error)

// BaseAppConfig defines a BaseApp configuration option
type BaseAppConfig struct {
	DBConnect DBConnectFunc

	// PreparedRuntimeRole enables experimental metadata-only bootstrap using
	// the declared restricted PostgreSQL identity. The profile cannot serve HTTP.
	PreparedRuntimeRole string

	// PreparedManifestJSON optionally requires reviewed main and auxiliary grant
	// manifests during experimental metadata-only bootstrap. It is not serving approval.
	PreparedManifestJSON string

	// PreprovisionedRLSRoles forbids role creation/grant repair by the
	// offline migration process; the roles must have been provisioned separately.
	PreprovisionedRLSRoles bool

	// OfflineSystemPreparation disables background logging, cluster listeners
	// and realtime startup for the explicit offline operator process.
	OfflineSystemPreparation bool

	// ruxbase: the Postgres, cluster, realtime, RLS and pool settings
	// DatabaseURL is the PostgreSQL connection string of the main database.
	// If not set, it fallbacks to the DATABASE_URL env variable.
	DatabaseURL string

	// LogsDatabaseURL is an optional PostgreSQL connection string for the
	// logs tables. If not set, it fallbacks to the RUXBASE_LOGS_URL env
	// variable and then to DatabaseURL (the logs are stored in the "_aux" schema).
	LogsDatabaseURL string

	// RealtimeSource is the source of the realtime record events: "hooks" (default)
	// or "replication" (the Postgres logical replication, which includes the changes
	// made outside of the app API). If not set, it fallbacks to the RUXBASE_REALTIME_SOURCE env variable.
	RealtimeSource string

	// ReplicationIdentity opts into a separately provisioned WAL connection.
	// It is explicit Go configuration, not an environment fallback.
	ReplicationIdentity cluster.DedicatedReplication

	// ClusterMode enables the features required to run multiple app instances
	// (nodes) with the same database behind a load balancer (eg. the rate limits
	// shared by all nodes). If not set, it fallbacks to the RUXBASE_CLUSTER env variable.
	ClusterMode bool

	// RLSStrict executes the main record queries of the API list and view
	// requests of the non-superusers as the external RLS roles, so that the
	// RLS policies apply also to the API (defense in depth).
	// If not set, it fallbacks to the RUXBASE_RLS_STRICT env variable.
	RLSStrict bool

	// ConnMaxLifetime is the max lifetime of the database pools connections
	// (default to [DefaultConnMaxLifetime], a negative value disables it).
	// If not set, it fallbacks to the RUXBASE_DB_CONN_MAX_LIFETIME env variable.
	ConnMaxLifetime time.Duration

	DataDir       string
	EncryptionEnv string
	QueryTimeout  time.Duration

	// DataMaxOpenConns is the max number of open connections of the main pool.
	// If not set, it fallbacks to the RUXBASE_DB_MAX_CONNS env variable
	// and then to [DefaultDataMaxOpenConns].
	DataMaxOpenConns int
	DataMaxIdleConns int
	AuxMaxOpenConns  int
	AuxMaxIdleConns  int
	IsDev            bool
}

// testDatabaseURLFunc is an optional tests only hook that provides a new
// database for the apps created without a connection string (see export_test.go).
//
// ruxbase: each test app uses its own Postgres database
var testDatabaseURLFunc func() string

// ensures that the BaseApp implements the App interface.
var _ App = (*BaseApp)(nil)

// note: keep the hooks in a separate struct to make app shallow copying lighter
type appHooks struct {
	// app event hooks
	onBootstrap      *hook.Hook[*BootstrapEvent]
	onBootstrapClear *hook.Hook[*BootstrapEvent]
	onServe          *hook.Hook[*ServeEvent]
	onTerminate      *hook.Hook[*TerminateEvent]
	onBackupCreate   *hook.Hook[*BackupEvent]
	onBackupRestore  *hook.Hook[*BackupEvent]

	// db model hooks
	onModelValidate           *hook.Hook[*ModelEvent]
	onModelCreate             *hook.Hook[*ModelEvent]
	onModelCreateExecute      *hook.Hook[*ModelEvent]
	onModelAfterCreateSuccess *hook.Hook[*ModelEvent]
	onModelAfterCreateError   *hook.Hook[*ModelErrorEvent]
	onModelUpdate             *hook.Hook[*ModelEvent]
	onModelUpdateWrite        *hook.Hook[*ModelEvent]
	onModelAfterUpdateSuccess *hook.Hook[*ModelEvent]
	onModelAfterUpdateError   *hook.Hook[*ModelErrorEvent]
	onModelDelete             *hook.Hook[*ModelEvent]
	onModelDeleteExecute      *hook.Hook[*ModelEvent]
	onModelAfterDeleteSuccess *hook.Hook[*ModelEvent]
	onModelAfterDeleteError   *hook.Hook[*ModelErrorEvent]

	// db record hooks
	onRecordEnrich             *hook.Hook[*RecordEnrichEvent]
	onRecordValidate           *hook.Hook[*RecordEvent]
	onRecordCreate             *hook.Hook[*RecordEvent]
	onRecordCreateExecute      *hook.Hook[*RecordEvent]
	onRecordAfterCreateSuccess *hook.Hook[*RecordEvent]
	onRecordAfterCreateError   *hook.Hook[*RecordErrorEvent]
	onRecordUpdate             *hook.Hook[*RecordEvent]
	onRecordUpdateExecute      *hook.Hook[*RecordEvent]
	onRecordAfterUpdateSuccess *hook.Hook[*RecordEvent]
	onRecordAfterUpdateError   *hook.Hook[*RecordErrorEvent]
	onRecordDelete             *hook.Hook[*RecordEvent]
	onRecordDeleteExecute      *hook.Hook[*RecordEvent]
	onRecordAfterDeleteSuccess *hook.Hook[*RecordEvent]
	onRecordAfterDeleteError   *hook.Hook[*RecordErrorEvent]

	// db collection hooks
	onCollectionValidate           *hook.Hook[*CollectionEvent]
	onCollectionCreate             *hook.Hook[*CollectionEvent]
	onCollectionCreateExecute      *hook.Hook[*CollectionEvent]
	onCollectionAfterCreateSuccess *hook.Hook[*CollectionEvent]
	onCollectionAfterCreateError   *hook.Hook[*CollectionErrorEvent]
	onCollectionUpdate             *hook.Hook[*CollectionEvent]
	onCollectionUpdateExecute      *hook.Hook[*CollectionEvent]
	onCollectionAfterUpdateSuccess *hook.Hook[*CollectionEvent]
	onCollectionAfterUpdateError   *hook.Hook[*CollectionErrorEvent]
	onCollectionDelete             *hook.Hook[*CollectionEvent]
	onCollectionDeleteExecute      *hook.Hook[*CollectionEvent]
	onCollectionAfterDeleteSuccess *hook.Hook[*CollectionEvent]
	onCollectionAfterDeleteError   *hook.Hook[*CollectionErrorEvent]

	// mailer event hooks
	onMailerSend                    *hook.Hook[*MailerEvent]
	onMailerRecordPasswordResetSend *hook.Hook[*MailerRecordEvent]
	onMailerRecordVerificationSend  *hook.Hook[*MailerRecordEvent]
	onMailerRecordEmailChangeSend   *hook.Hook[*MailerRecordEvent]
	onMailerRecordOTPSend           *hook.Hook[*MailerRecordEvent]
	onMailerRecordAuthAlertSend     *hook.Hook[*MailerRecordEvent]

	// filesystem event hooks
	//
	// @todo 1:
	// intentionally not exposed since the events are too "chatty" and
	// can cause unnecessary userland tests breaking changes;
	// reevaluate once refactoring the file_field
	//
	// @todo 2: if exposed consider registering the same for the backup filesystem
	_onFilesystemNewWriter *hook.Hook[*FilesystemNewWriterEvent]
	_onFilesystemDelete    *hook.Hook[*FilesystemDeleteEvent]

	// realtime api event hooks
	onRealtimeConnectRequest   *hook.Hook[*RealtimeConnectRequestEvent]
	onRealtimeMessageSend      *hook.Hook[*RealtimeMessageEvent]
	onRealtimeSubscribeRequest *hook.Hook[*RealtimeSubscribeRequestEvent]

	// settings event hooks
	onSettingsListRequest   *hook.Hook[*SettingsListRequestEvent]
	onSettingsUpdateRequest *hook.Hook[*SettingsUpdateRequestEvent]
	onSettingsReload        *hook.Hook[*SettingsReloadEvent]

	// file api event hooks
	onFileDownloadRequest *hook.Hook[*FileDownloadRequestEvent]
	onFileTokenRequest    *hook.Hook[*FileTokenRequestEvent]

	// record auth API event hooks
	onRecordAuthRequest                 *hook.Hook[*RecordAuthRequestEvent]
	onRecordAuthWithPasswordRequest     *hook.Hook[*RecordAuthWithPasswordRequestEvent]
	onRecordAuthWithOAuth2Request       *hook.Hook[*RecordAuthWithOAuth2RequestEvent]
	onRecordAuthRefreshRequest          *hook.Hook[*RecordAuthRefreshRequestEvent]
	onRecordRequestPasswordResetRequest *hook.Hook[*RecordRequestPasswordResetRequestEvent]
	onRecordConfirmPasswordResetRequest *hook.Hook[*RecordConfirmPasswordResetRequestEvent]
	onRecordRequestVerificationRequest  *hook.Hook[*RecordRequestVerificationRequestEvent]
	onRecordConfirmVerificationRequest  *hook.Hook[*RecordConfirmVerificationRequestEvent]
	onRecordRequestEmailChangeRequest   *hook.Hook[*RecordRequestEmailChangeRequestEvent]
	onRecordConfirmEmailChangeRequest   *hook.Hook[*RecordConfirmEmailChangeRequestEvent]
	onRecordRequestOTPRequest           *hook.Hook[*RecordCreateOTPRequestEvent]
	onRecordAuthWithOTPRequest          *hook.Hook[*RecordAuthWithOTPRequestEvent]

	// record crud API event hooks
	onRecordsListRequest  *hook.Hook[*RecordsListRequestEvent]
	onRecordViewRequest   *hook.Hook[*RecordRequestEvent]
	onRecordCreateRequest *hook.Hook[*RecordRequestEvent]
	onRecordUpdateRequest *hook.Hook[*RecordRequestEvent]
	onRecordDeleteRequest *hook.Hook[*RecordRequestEvent]

	// collection API event hooks
	onCollectionsListRequest   *hook.Hook[*CollectionsListRequestEvent]
	onCollectionViewRequest    *hook.Hook[*CollectionRequestEvent]
	onCollectionCreateRequest  *hook.Hook[*CollectionRequestEvent]
	onCollectionUpdateRequest  *hook.Hook[*CollectionRequestEvent]
	onCollectionDeleteRequest  *hook.Hook[*CollectionRequestEvent]
	onCollectionsImportRequest *hook.Hook[*CollectionsImportRequestEvent]

	onBatchRequest *hook.Hook[*BatchRequestEvent]
}

// BaseApp implements core.App and defines the base PocketBase app structure.
type BaseApp struct {
	ctx                 context.Context
	config              *BaseAppConfig
	txInfo              *TxAppInfo
	store               *store.Store[string, any]
	cron                *cron.Cron
	settings            *Settings
	subscriptionsBroker *subscriptions.Broker
	presence            *PresenceManager // ruxbase: token-bound presence ownership
	jobs                *JobsManager     // ruxbase
	storage             *StorageManager  // ruxbase
	functions           *FunctionManager // ruxbase
	hooks               *appHooks
	// ruxbase: the cluster and the main Postgres pool
	cluster             *cluster.Cluster
	dataDB              dbx.Builder                  // the main data pool (it is not replaced in the transaction app clones)
	clusterFingerprints *clusterFingerprints         // shared with the transaction app clones
	systemTablesOnce    *systemTablesState           // ruxbase: memoizes once-per-lifecycle IAM/RBAC/service-account DDL checks
	bgTasks             *bgTaskScope                 // ruxbase: atomic admission & drain scope for background request tasks
	internalModelHooks  []*hook.Handler[*ModelEvent] // ruxbase: internal model hooks excluded from fast-batch checks
	logPrinter          func(*logger.Log)            // ruxbase: per-app printer for isolated tests
	modules             *moduleRegistry              // ruxbase: platform kernel module registry
	logger              *slog.Logger
	concurrentDB        dbx.Builder
	nonconcurrentDB     dbx.Builder
	auxConcurrentDB     dbx.Builder
	auxNonconcurrentDB  dbx.Builder

	// ruxbase: see collection_cache.go
	collectionsOrder *collectionsCacheOrder // shared with the transaction app clones
	mainTx           *mainTxState           // set only in a main database transaction
	reserved         *reservedPool          // ruxbase
}

// NewBaseApp creates and returns a new BaseApp instance
// configured with the provided arguments.
//
// To initialize the app, you need to call `app.Bootstrap()`.
func NewBaseApp(config BaseAppConfig) *BaseApp {
	app := &BaseApp{
		ctx:                 baseAppCtx,
		settings:            newDefaultSettings(),
		store:               store.New[string, any](nil),
		cron:                cron.New(),
		subscriptionsBroker: subscriptions.NewBroker(),
		presence:            NewPresenceManager(),
		config:              &config,
		hooks:               &appHooks{},
		clusterFingerprints: &clusterFingerprints{},
		collectionsOrder:    &collectionsCacheOrder{},
		systemTablesOnce:    &systemTablesState{},
		bgTasks:             newBgTaskScope(),
		modules:             newModuleRegistry(),
		reserved:            &reservedPool{},
	}

	// ruxbase: the cluster of the app instances (nodes)
	app.cluster = cluster.New(cluster.Config{
		DSN:     func() string { return app.config.DatabaseURL },
		DB:      func() dbx.Builder { return app.dataDB },
		Secret:  app.loadClusterSecret,
		Logger:  app.Logger,
		Enabled: func() bool { return app.config.ClusterMode },
	})

	// apply config defaults
	if app.config.DBConnect == nil {
		app.config.DBConnect = DefaultDBConnect
	}
	// ruxbase: the env variables fallbacks of the Postgres, cluster, realtime, RLS and pool settings
	if app.config.DatabaseURL == "" {
		app.config.DatabaseURL = os.Getenv(DatabaseURLEnv)
	}
	if app.config.DatabaseURL == "" && testDatabaseURLFunc != nil {
		app.config.DatabaseURL = testDatabaseURLFunc()
	}
	if app.config.LogsDatabaseURL == "" {
		app.config.LogsDatabaseURL = os.Getenv(LogsDatabaseURLEnv)
	}
	if !app.config.ClusterMode {
		app.config.ClusterMode, _ = strconv.ParseBool(os.Getenv(ClusterModeEnv))
	}
	if app.config.RealtimeSource == "" {
		app.config.RealtimeSource = os.Getenv(RealtimeSourceEnv)
	}
	if !app.config.RLSStrict {
		app.config.RLSStrict, _ = strconv.ParseBool(os.Getenv(RLSStrictEnv))
	}
	if app.config.DataMaxOpenConns <= 0 {
		app.config.DataMaxOpenConns, _ = strconv.Atoi(os.Getenv(DBMaxConnsEnv))
	}
	if app.config.DataMaxOpenConns <= 0 {
		app.config.DataMaxOpenConns = DefaultDataMaxOpenConns
	}
	// ruxbase: the idle pools default to the open ones
	if app.config.DataMaxIdleConns <= 0 {
		app.config.DataMaxIdleConns = app.config.DataMaxOpenConns
	}
	if app.config.AuxMaxOpenConns <= 0 {
		app.config.AuxMaxOpenConns = DefaultAuxMaxOpenConns
	}
	if app.config.AuxMaxIdleConns <= 0 {
		app.config.AuxMaxIdleConns = app.config.AuxMaxOpenConns
	}
	if app.config.QueryTimeout <= 0 {
		app.config.QueryTimeout = DefaultQueryTimeout
	}
	// ruxbase: the connections max lifetime
	if app.config.ConnMaxLifetime == 0 {
		app.config.ConnMaxLifetime = DefaultConnMaxLifetime
		if v, err := time.ParseDuration(os.Getenv(DBConnMaxLifetimeEnv)); err == nil {
			app.config.ConnMaxLifetime = v
		}
	}

	app.initHooks()
	app.registerBaseHooks()

	return app
}

// initHooks initializes all app hook handlers.
func (app *BaseApp) initHooks() {
	app.hooks = &appHooks{
		// app event hooks
		onBootstrap:      &hook.Hook[*BootstrapEvent]{},
		onBootstrapClear: &hook.Hook[*BootstrapEvent]{},
		onServe:          &hook.Hook[*ServeEvent]{},
		onTerminate:      &hook.Hook[*TerminateEvent]{},
		onBackupCreate:   &hook.Hook[*BackupEvent]{},
		onBackupRestore:  &hook.Hook[*BackupEvent]{},

		// db model hooks
		onModelValidate:           &hook.Hook[*ModelEvent]{},
		onModelCreate:             &hook.Hook[*ModelEvent]{},
		onModelCreateExecute:      &hook.Hook[*ModelEvent]{},
		onModelAfterCreateSuccess: &hook.Hook[*ModelEvent]{},
		onModelAfterCreateError:   &hook.Hook[*ModelErrorEvent]{},
		onModelUpdate:             &hook.Hook[*ModelEvent]{},
		onModelUpdateWrite:        &hook.Hook[*ModelEvent]{},
		onModelAfterUpdateSuccess: &hook.Hook[*ModelEvent]{},
		onModelAfterUpdateError:   &hook.Hook[*ModelErrorEvent]{},
		onModelDelete:             &hook.Hook[*ModelEvent]{},
		onModelDeleteExecute:      &hook.Hook[*ModelEvent]{},
		onModelAfterDeleteSuccess: &hook.Hook[*ModelEvent]{},
		onModelAfterDeleteError:   &hook.Hook[*ModelErrorEvent]{},

		// db record hooks
		onRecordEnrich:             &hook.Hook[*RecordEnrichEvent]{},
		onRecordValidate:           &hook.Hook[*RecordEvent]{},
		onRecordCreate:             &hook.Hook[*RecordEvent]{},
		onRecordCreateExecute:      &hook.Hook[*RecordEvent]{},
		onRecordAfterCreateSuccess: &hook.Hook[*RecordEvent]{},
		onRecordAfterCreateError:   &hook.Hook[*RecordErrorEvent]{},
		onRecordUpdate:             &hook.Hook[*RecordEvent]{},
		onRecordUpdateExecute:      &hook.Hook[*RecordEvent]{},
		onRecordAfterUpdateSuccess: &hook.Hook[*RecordEvent]{},
		onRecordAfterUpdateError:   &hook.Hook[*RecordErrorEvent]{},
		onRecordDelete:             &hook.Hook[*RecordEvent]{},
		onRecordDeleteExecute:      &hook.Hook[*RecordEvent]{},
		onRecordAfterDeleteSuccess: &hook.Hook[*RecordEvent]{},
		onRecordAfterDeleteError:   &hook.Hook[*RecordErrorEvent]{},

		// db collection hooks
		onCollectionValidate:           &hook.Hook[*CollectionEvent]{},
		onCollectionCreate:             &hook.Hook[*CollectionEvent]{},
		onCollectionCreateExecute:      &hook.Hook[*CollectionEvent]{},
		onCollectionAfterCreateSuccess: &hook.Hook[*CollectionEvent]{},
		onCollectionAfterCreateError:   &hook.Hook[*CollectionErrorEvent]{},
		onCollectionUpdate:             &hook.Hook[*CollectionEvent]{},
		onCollectionUpdateExecute:      &hook.Hook[*CollectionEvent]{},
		onCollectionAfterUpdateSuccess: &hook.Hook[*CollectionEvent]{},
		onCollectionAfterUpdateError:   &hook.Hook[*CollectionErrorEvent]{},
		onCollectionDelete:             &hook.Hook[*CollectionEvent]{},
		onCollectionAfterDeleteSuccess: &hook.Hook[*CollectionEvent]{},
		onCollectionDeleteExecute:      &hook.Hook[*CollectionEvent]{},
		onCollectionAfterDeleteError:   &hook.Hook[*CollectionErrorEvent]{},

		// mailer event hooks
		onMailerSend:                    &hook.Hook[*MailerEvent]{},
		onMailerRecordPasswordResetSend: &hook.Hook[*MailerRecordEvent]{},
		onMailerRecordVerificationSend:  &hook.Hook[*MailerRecordEvent]{},
		onMailerRecordEmailChangeSend:   &hook.Hook[*MailerRecordEvent]{},
		onMailerRecordOTPSend:           &hook.Hook[*MailerRecordEvent]{},
		onMailerRecordAuthAlertSend:     &hook.Hook[*MailerRecordEvent]{},

		// filesystem event hooks
		_onFilesystemNewWriter: &hook.Hook[*FilesystemNewWriterEvent]{},
		_onFilesystemDelete:    &hook.Hook[*FilesystemDeleteEvent]{},

		// realtime API event hooks
		onRealtimeConnectRequest:   &hook.Hook[*RealtimeConnectRequestEvent]{},
		onRealtimeMessageSend:      &hook.Hook[*RealtimeMessageEvent]{},
		onRealtimeSubscribeRequest: &hook.Hook[*RealtimeSubscribeRequestEvent]{},

		// settings event hooks
		onSettingsListRequest:   &hook.Hook[*SettingsListRequestEvent]{},
		onSettingsUpdateRequest: &hook.Hook[*SettingsUpdateRequestEvent]{},
		onSettingsReload:        &hook.Hook[*SettingsReloadEvent]{},

		// file API event hooks
		onFileDownloadRequest: &hook.Hook[*FileDownloadRequestEvent]{},
		onFileTokenRequest:    &hook.Hook[*FileTokenRequestEvent]{},

		// record auth API event hooks
		onRecordAuthRequest:                 &hook.Hook[*RecordAuthRequestEvent]{},
		onRecordAuthWithPasswordRequest:     &hook.Hook[*RecordAuthWithPasswordRequestEvent]{},
		onRecordAuthWithOAuth2Request:       &hook.Hook[*RecordAuthWithOAuth2RequestEvent]{},
		onRecordAuthRefreshRequest:          &hook.Hook[*RecordAuthRefreshRequestEvent]{},
		onRecordRequestPasswordResetRequest: &hook.Hook[*RecordRequestPasswordResetRequestEvent]{},
		onRecordConfirmPasswordResetRequest: &hook.Hook[*RecordConfirmPasswordResetRequestEvent]{},
		onRecordRequestVerificationRequest:  &hook.Hook[*RecordRequestVerificationRequestEvent]{},
		onRecordConfirmVerificationRequest:  &hook.Hook[*RecordConfirmVerificationRequestEvent]{},
		onRecordRequestEmailChangeRequest:   &hook.Hook[*RecordRequestEmailChangeRequestEvent]{},
		onRecordConfirmEmailChangeRequest:   &hook.Hook[*RecordConfirmEmailChangeRequestEvent]{},
		onRecordRequestOTPRequest:           &hook.Hook[*RecordCreateOTPRequestEvent]{},
		onRecordAuthWithOTPRequest:          &hook.Hook[*RecordAuthWithOTPRequestEvent]{},

		// record crud API event hooks
		onRecordsListRequest:  &hook.Hook[*RecordsListRequestEvent]{},
		onRecordViewRequest:   &hook.Hook[*RecordRequestEvent]{},
		onRecordCreateRequest: &hook.Hook[*RecordRequestEvent]{},
		onRecordUpdateRequest: &hook.Hook[*RecordRequestEvent]{},
		onRecordDeleteRequest: &hook.Hook[*RecordRequestEvent]{},

		// collection API event hooks
		onCollectionsListRequest:   &hook.Hook[*CollectionsListRequestEvent]{},
		onCollectionViewRequest:    &hook.Hook[*CollectionRequestEvent]{},
		onCollectionCreateRequest:  &hook.Hook[*CollectionRequestEvent]{},
		onCollectionUpdateRequest:  &hook.Hook[*CollectionRequestEvent]{},
		onCollectionDeleteRequest:  &hook.Hook[*CollectionRequestEvent]{},
		onCollectionsImportRequest: &hook.Hook[*CollectionsImportRequestEvent]{},

		onBatchRequest: &hook.Hook[*BatchRequestEvent]{},
	}
}

// UnsafeWithoutHooks returns a shallow copy of the current app WITHOUT any registered hooks.
//
// NB! Note that using the returned app instance may cause data integrity errors
// since the Record validations and data normalization (including files uploads)
// rely on the app hooks to work.
func (app *BaseApp) UnsafeWithoutHooks() App {
	clone := *app

	// reset all hook handlers
	clone.initHooks()

	return &clone
}

// Context returns the context associated with the current app instance.
func (app *BaseApp) Context() context.Context {
	return app.ctx
}

// WithContext creates a new shallow copy of the current app with its context set to the given one.
//
// WithContext is often used to customize the default timeouts and/or group the
// execution duration of DB queries, transactions and any other app related operation.
//
// Keep in mind that this context will be used by all queries executed by the new app
// instance meaning that technically you can provide a context.Background() for no limits.
// Be careful with that!
//
// For example:
//
//	ctx, cancel := context.WithTimeout(app.Context(), 5*time.Second)
//	defer cancel()
//
//	ctxApp := app.WithContext(ctx)
//
//	// run your queries using the newly created ctxApp
//	// (in the below example both the Find and Save operations share the same context)
//	record, err := ctxApp.FindRecordById("example", "123")
//	record.Set("name", "abc")
//	err = ctxApp.Save(record)
func (app *BaseApp) WithContext(ctx context.Context) App {
	clone := *app

	clone.ctx = ctx

	clone.concurrentDB = &contextDBBuilder{app.concurrentDB, ctx}
	if app.concurrentDB == app.nonconcurrentDB {
		clone.nonconcurrentDB = clone.concurrentDB
	} else {
		clone.nonconcurrentDB = &contextDBBuilder{app.nonconcurrentDB, ctx}
	}

	clone.auxConcurrentDB = &contextDBBuilder{app.auxConcurrentDB, ctx}
	if app.auxConcurrentDB == app.auxNonconcurrentDB {
		clone.auxNonconcurrentDB = clone.auxConcurrentDB
	} else {
		clone.auxNonconcurrentDB = &contextDBBuilder{app.auxNonconcurrentDB, ctx}
	}

	return &clone
}

// Logger returns the default app logger.
//
// If the application is not bootstrapped yet, fallbacks to slog.Default().
func (app *BaseApp) Logger() *slog.Logger {
	if app.logger == nil {
		return slog.Default()
	}

	return app.logger
}

// TxInfo returns the transaction associated with the current app instance (if any).
//
// Could be used if you want to execute indirectly a function after
// the related app transaction completes using `app.TxInfo().OnAfterFunc(callback)`.
func (app *BaseApp) TxInfo() *TxAppInfo {
	return app.txInfo
}

// IsTransactional checks if the current app instance is part of a transaction.
func (app *BaseApp) IsTransactional() bool {
	return app.TxInfo() != nil
}

// IsBootstrapped checks if the application was initialized
// (aka. whether Bootstrap() was called).
func (app *BaseApp) IsBootstrapped() bool {
	return app.concurrentDB != nil && app.auxConcurrentDB != nil
}

// Bootstrap initializes the application
// (aka. create data dir, open db connections, load settings, etc.).
//
// It calls ClearBootstrap() if the application was already bootstrapped.
func (app *BaseApp) Bootstrap() error {
	if app.config.PreparedManifestJSON != "" && app.config.PreparedRuntimeRole == "" {
		return errors.New("prepared manifest requires an explicit prepared runtime identity")
	}
	if app.config.PreparedRuntimeRole != "" {
		return app.bootstrapPrepared()
	}

	event := &BootstrapEvent{}
	event.App = app

	err := app.OnBootstrap().Trigger(event, func(e *BootstrapEvent) error {
		// clear previous bootstrap state (if any)
		if err := app.ClearBootstrap(); err != nil {
			return err
		}

		if app.bgTasks != nil {
			if err := app.bgTasks.reopen(); err != nil {
				return err
			}
		}

		// ensure that data dir exist
		if err := os.MkdirAll(app.DataDir(), os.ModePerm); err != nil {
			return err
		}

		if err := app.initDataDB(); err != nil {
			return err
		}

		if err := app.initAuxDB(); err != nil {
			return err
		}
		if app.config.PreprovisionedRLSRoles {
			if err := CheckPreprovisionedRLSRoles(app); err != nil {
				return err
			}
		}

		if !app.config.OfflineSystemPreparation {
			if err := app.initLogger(); err != nil {
				return err
			}

			// ruxbase: listen before loading collections and settings.
			app.clusterFingerprints.enableReloads(true)
			app.cluster.Start()
		}

		if err := app.RunSystemMigrations(); err != nil {
			return err
		}

		if err := app.repairRLS(); err != nil {
			return err
		}

		fingerprints := app.clusterStateFingerprints()

		if err := app.ReloadCachedCollections(); err != nil {
			return err
		}

		if err := app.ReloadSettings(); err != nil {
			return err
		}

		// ruxbase: the cluster state fingerprints and the realtime source
		if !app.config.OfflineSystemPreparation {
			app.initClusterFingerprints(fingerprints)
			app.initRealtimeSource()
		}

		// try to cleanup the pb_data temp directory (if any)
		_ = os.RemoveAll(filepath.Join(app.DataDir(), LocalTempDirName))
		removeStaleRestoreDirs(app.DataDir()) // ruxbase

		return nil
	})

	// add a more user friendly message in case users forgot to call
	// e.Next() as part of their bootstrap hook
	if err == nil && !app.IsBootstrapped() {
		app.Logger().Warn("OnBootstrap hook didn't fail but the app is still not bootstrapped - maybe missing e.Next()?")
	}

	// ruxbase: initialize registered platform kernel modules
	if err == nil && app.IsBootstrapped() {
		if modErr := app.initModules(); modErr != nil {
			_ = app.ClearBootstrap()
			return modErr
		}
	}

	return err
}

// Deprecated: use [ClearBootstrap].
func (app *BaseApp) ResetBootstrapState() error {
	return app.ClearBootstrap()
}

// ClearBootstrap releases the initialized core app resources
// (closing db connections, stopping cron ticker, etc.).
//
// This method is no-op if the application is not bootstrapped yet.
func (app *BaseApp) ClearBootstrap() error {
	if app.config.PreparedRuntimeRole != "" {
		return app.clearPreparedBootstrap()
	}

	// Drain before any shutdown hook can release resources.
	if err := app.WaitBackgroundTasks(); err != nil {
		return err
	}
	if !app.IsBootstrapped() {
		return nil
	}

	event := &BootstrapEvent{}
	event.App = app

	return app.OnBootstrapClear().Trigger(event, func(e *BootstrapEvent) error {
		var errs []error

		// ruxbase: stop scheduling and drain in-flight cron jobs BEFORE any
		// teardown, holding admission closed until teardown completes; on
		// drain failure abort with resources retained (DB builders and
		// bootstrap state intact) so a later ClearBootstrap can complete
		// safely once jobs finish (cron drain fix).
		{
			drainCtx, drainCancel := context.WithTimeout(context.Background(), 15*time.Second)
			err := app.Cron().BeginTeardown(drainCtx)
			drainCancel()
			if err != nil {
				return fmt.Errorf("ruxbase: drain cron jobs before bootstrap teardown: %w", err)
			}
			defer app.Cron().EndTeardown()
		}

		// ruxbase: gracefully shutdown modules in reverse order
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		if modErr := app.shutdownModules(ctx); modErr != nil {
			errs = append(errs, modErr)
		}

		type closer interface {
			Close() error
		}

		// ruxbase: drain cluster reloads before closing their database pools.
		app.clusterFingerprints.enableReloads(false)
		app.cluster.StopReplication()
		app.cluster.Stop()
		app.clusterFingerprints.reset()
		if app.systemTablesOnce != nil {
			app.systemTablesOnce.reset()
		}
		app.dataDB = nil

		if app.reserved != nil {
			if err := app.reserved.close(); err != nil {
				errs = append(errs, err)
			}
		}

		dbs := []*dbx.Builder{
			&app.concurrentDB,
			&app.nonconcurrentDB,
			&app.auxConcurrentDB,
			&app.auxNonconcurrentDB,
		}

		// ruxbase: the concurrent and nonconcurrent builders share the same pool
		closed := map[closer]struct{}{}

		for _, db := range dbs {
			if db == nil {
				continue
			}
			// the concurrent and nonconcurrent builders share the same pool
			if v, ok := (*db).Unwrap().(closer); ok {
				if _, isClosed := closed[v]; !isClosed {
					closed[v] = struct{}{}
					if err := v.Close(); err != nil {
						errs = append(errs, err)
					}
				}
			}
			*db = nil
		}

		if len(errs) > 0 {
			return errors.Join(errs...)
		}

		return nil
	})
}

type bgTaskScope struct {
	mu      sync.Mutex
	closing bool
	active  int
	drained chan struct{}
	idle    chan struct{}
	ctx     context.Context
	cancel  context.CancelFunc
}

func newBgTaskScope() *bgTaskScope {
	ctx, cancel := context.WithCancel(context.Background())
	return &bgTaskScope{
		ctx:    ctx,
		cancel: cancel,
	}
}

func (s *bgTaskScope) reopen() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.active != 0 {
		return errors.New("cannot reopen background tasks while previous tasks are active")
	}
	if s.cancel != nil {
		s.cancel()
	}
	s.ctx, s.cancel = context.WithCancel(context.Background())
	s.closing = false
	s.drained = nil
	return nil
}

const maxBackgroundTasks = 32

func (s *bgTaskScope) admit(fn func(ctx context.Context)) bool {
	s.mu.Lock()
	// ruxbase: cap tracked work per application to bound resource use.
	if s.closing || s.active >= maxBackgroundTasks {
		s.mu.Unlock()
		return false
	}
	taskCtx := s.ctx
	if s.active == 0 {
		s.idle = make(chan struct{})
	}
	s.active++
	s.mu.Unlock()

	routine.FireAndForget(func() {
		defer func() {
			s.mu.Lock()
			defer s.mu.Unlock()
			s.active--
			if s.active == 0 {
				close(s.idle)
				if s.closing {
					close(s.drained)
				}
			}
		}()
		fn(taskCtx)
	})
	return true
}

func (s *bgTaskScope) drain(timeout, gracePeriod time.Duration) error {
	s.mu.Lock()
	if !s.closing {
		s.closing = true
		s.drained = make(chan struct{})
		if s.active == 0 {
			close(s.drained)
		}
	}
	done, cancel := s.drained, s.cancel
	s.mu.Unlock()

	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case <-done:
		cancel()
		return nil
	case <-timer.C:
		cancel()
	}

	grace := time.NewTimer(gracePeriod)
	defer grace.Stop()
	select {
	case <-done:
		return nil
	case <-grace.C:
		return errors.New("background tasks did not drain; application resources remain open")
	}
}

// AwaitBackgroundTasks waits for the current busy period without closing
// admission. This is an observation method, not a teardown boundary.
func (app *BaseApp) AwaitBackgroundTasks(ctx context.Context) error {
	if app.bgTasks == nil {
		return nil
	}
	s := app.bgTasks
	s.mu.Lock()
	if s.active == 0 {
		s.mu.Unlock()
		return nil
	}
	done := s.idle
	s.mu.Unlock()
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// RunBackgroundTask atomically admits and runs fn in a tracked background goroutine
// unless ClearBootstrap/shutdown has already begun, returning false if rejected.
func (app *BaseApp) RunBackgroundTask(fn func(ctx context.Context)) bool {
	if fn == nil || app.bgTasks == nil {
		return false
	}
	return app.bgTasks.admit(fn)
}

// WaitBackgroundTasks closes admission and waits for all admitted tasks.
// On timeout, resources must remain open and admission must remain closed.
func (app *BaseApp) WaitBackgroundTasks() error {
	if app.bgTasks != nil {
		return app.bgTasks.drain(15*time.Second, 2*time.Second)
	}
	return nil
}

// DB returns the default app data.db builder instance.
//
// To minimize SQLITE_BUSY errors, it automatically routes the
// SELECT queries to the underlying concurrent db pool and everything
// else to the nonconcurrent one.
//
// For more finer control over the used connections pools you can
// call directly ConcurrentDB() or NonconcurrentDB().
func (app *BaseApp) DB() dbx.Builder {
	// transactional or both are nil
	if app.concurrentDB == app.nonconcurrentDB {
		return app.concurrentDB
	}

	return &dualDBBuilder{
		concurrentDB:    app.concurrentDB,
		nonconcurrentDB: app.nonconcurrentDB,
	}
}

// ConcurrentDB returns the concurrent app data.db builder instance.
//
// This method is used mainly internally for executing db read
// operations in a concurrent/non-blocking manner.
//
// Most users should use simply DB() as it will automatically
// route the query execution to ConcurrentDB() or NonconcurrentDB().
//
// In a transaction the ConcurrentDB() and NonconcurrentDB() refer to the same *dbx.TX instance.
func (app *BaseApp) ConcurrentDB() dbx.Builder {
	return app.concurrentDB
}

// NonconcurrentDB returns the nonconcurrent app data.db builder instance.
//
// The returned db instance is limited only to a single open connection,
// meaning that it can process only 1 db operation at a time (other queries queue up).
//
// This method is used mainly internally and in the tests to execute write
// (save/delete) db operations as it helps with minimizing the SQLITE_BUSY errors.
//
// Most users should use simply DB() as it will automatically
// route the query execution to ConcurrentDB() or NonconcurrentDB().
//
// In a transaction the ConcurrentDB() and NonconcurrentDB() refer to the same *dbx.TX instance.
func (app *BaseApp) NonconcurrentDB() dbx.Builder {
	return app.nonconcurrentDB
}

// AuxDB returns the app auxiliary.db builder instance.
//
// To minimize SQLITE_BUSY errors, it automatically routes the
// SELECT queries to the underlying concurrent db pool and everything
// else to the nonconcurrent one.
//
// For more finer control over the used connections pools you can
// call directly AuxConcurrentDB() or AuxNonconcurrentDB().
func (app *BaseApp) AuxDB() dbx.Builder {
	// transactional or both are nil
	if app.auxConcurrentDB == app.auxNonconcurrentDB {
		return app.auxConcurrentDB
	}

	return &dualDBBuilder{
		concurrentDB:    app.auxConcurrentDB,
		nonconcurrentDB: app.auxNonconcurrentDB,
	}
}

// AuxConcurrentDB returns the concurrent app auxiliary.db builder instance.
//
// This method is used mainly internally for executing db read
// operations in a concurrent/non-blocking manner.
//
// Most users should use simply AuxDB() as it will automatically
// route the query execution to AuxConcurrentDB() or AuxNonconcurrentDB().
//
// In a transaction the AuxConcurrentDB() and AuxNonconcurrentDB() refer to the same *dbx.TX instance.
func (app *BaseApp) AuxConcurrentDB() dbx.Builder {
	return app.auxConcurrentDB
}

// AuxNonconcurrentDB returns the nonconcurrent app auxiliary.db builder instance.
//
// The returned db instance is limited only to a single open connection,
// meaning that it can process only 1 db operation at a time (other queries queue up).
//
// This method is used mainly internally and in the tests to execute write
// (save/delete) db operations as it helps with minimizing the SQLITE_BUSY errors.
//
// Most users should use simply AuxDB() as it will automatically
// route the query execution to AuxConcurrentDB() or AuxNonconcurrentDB().
//
// In a transaction the AuxConcurrentDB() and AuxNonconcurrentDB() refer to the same *dbx.TX instance.
func (app *BaseApp) AuxNonconcurrentDB() dbx.Builder {
	return app.auxNonconcurrentDB
}

// DataDir returns the app data directory path.
func (app *BaseApp) DataDir() string {
	return app.config.DataDir
}

// EncryptionEnv returns the name of the app secret env key
// (currently used primarily for optional settings encryption but this may change in the future).
func (app *BaseApp) EncryptionEnv() string {
	return app.config.EncryptionEnv
}

// IsDev returns whether the app is in dev mode.
//
// When enabled logs, executed sql statements, etc. are printed to the stderr.
func (app *BaseApp) IsDev() bool {
	return app.config.IsDev
}

// Settings returns the loaded app settings.
func (app *BaseApp) Settings() *Settings {
	return app.settings
}

// Store returns the app runtime store.
func (app *BaseApp) Store() *store.Store[string, any] {
	return app.store
}

// Cron returns the app cron instance.
func (app *BaseApp) Cron() *cron.Cron {
	return app.cron
}

// Cluster returns the app cluster instance used to coordinate
// the app instances (nodes) that share the same database.
//
// ruxbase: the cluster of the app instances (nodes)
func (app *BaseApp) Cluster() *cluster.Cluster {
	return app.cluster
}

// SubscriptionsBroker returns the app realtime subscriptions broker instance.
func (app *BaseApp) SubscriptionsBroker() *subscriptions.Broker {
	return app.subscriptionsBroker
}

// Presence returns the ephemeral presence manager instance.
func (app *BaseApp) Presence() *PresenceManager {
	return app.presence
}

// Jobs returns the durable background jobs manager instance.
func (app *BaseApp) Jobs() *JobsManager {
	if app.jobs == nil {
		app.jobs = NewJobsManager(app)
	}
	if app.txInfo != nil {
		return &JobsManager{
			app:        app,
			handlers:   app.jobs.handlers,
			httpClient: app.jobs.httpClient,
		}
	}
	return app.jobs
}

// Storage returns the storage buckets and objects manager instance.
func (app *BaseApp) Storage() *StorageManager {
	if app.storage == nil {
		app.storage = NewStorageManager(app)
	}
	if app.txInfo != nil {
		return &StorageManager{
			app: app,
		}
	}
	return app.storage
}

// Functions returns the isolated compute functions manager instance.
func (app *BaseApp) Functions() *FunctionManager {
	if app.functions == nil {
		app.functions = NewFunctionManager(app)
	}
	if app.txInfo != nil {
		return &FunctionManager{
			app: app,
		}
	}
	return app.functions
}

// NewMailClient creates and returns a new SMTP or Sendmail client
// based on the current app settings.
func (app *BaseApp) NewMailClient() mailer.Mailer {
	var client mailer.Mailer

	// init mailer client
	smtp := app.Settings().smtpConfig()
	if smtp.Enabled {
		client = &mailer.SMTPClient{
			Host:       smtp.Host,
			Port:       smtp.Port,
			Username:   smtp.Username,
			Password:   smtp.Password,
			TLS:        smtp.TLS,
			AuthMethod: smtp.AuthMethod,
			LocalName:  smtp.LocalName,
		}
	} else {
		client = &mailer.Sendmail{}
	}

	// register the app level hook
	if h, ok := client.(mailer.SendInterceptor); ok {
		h.OnSend().Bind(&hook.Handler[*mailer.SendEvent]{
			Id: "__pbMailerOnSend__",
			Func: func(e *mailer.SendEvent) error {
				appEvent := new(MailerEvent)
				appEvent.App = app
				appEvent.Mailer = client
				appEvent.Message = e.Message

				return app.OnMailerSend().Trigger(appEvent, func(ae *MailerEvent) error {
					e.Message = ae.Message

					// print the mail in the console to assist with the debugging
					if app.IsDev() {
						logDate := new(strings.Builder)
						log.New(logDate, "", log.LstdFlags).Print()

						mailLog := new(strings.Builder)
						mailLog.WriteString(strings.TrimSpace(logDate.String()))
						mailLog.WriteString(" Mail sent\n")
						fmt.Fprintf(mailLog, "├─ From: %v\n", ae.Message.From)
						fmt.Fprintf(mailLog, "├─ To: %v\n", ae.Message.To)
						fmt.Fprintf(mailLog, "├─ Cc: %v\n", ae.Message.Cc)
						fmt.Fprintf(mailLog, "├─ Bcc: %v\n", ae.Message.Bcc)
						fmt.Fprintf(mailLog, "├─ Subject: %v\n", ae.Message.Subject)

						if len(ae.Message.Attachments) > 0 {
							attachmentKeys := make([]string, 0, len(ae.Message.Attachments))
							for k := range ae.Message.Attachments {
								attachmentKeys = append(attachmentKeys, k)
							}
							fmt.Fprintf(mailLog, "├─ Attachments: %v\n", attachmentKeys)
						}

						if len(ae.Message.InlineAttachments) > 0 {
							attachmentKeys := make([]string, 0, len(ae.Message.InlineAttachments))
							for k := range ae.Message.InlineAttachments {
								attachmentKeys = append(attachmentKeys, k)
							}
							fmt.Fprintf(mailLog, "├─ InlineAttachments: %v\n", attachmentKeys)
						}

						const indentation = "        "
						if ae.Message.Text != "" {
							textParts := strings.Split(strings.TrimSpace(ae.Message.Text), "\n")
							textIndented := indentation + strings.Join(textParts, "\n"+indentation)
							fmt.Fprintf(mailLog, "└─ Text:\n%s", textIndented)
						} else {
							htmlParts := strings.Split(strings.TrimSpace(ae.Message.HTML), "\n")
							htmlIndented := indentation + strings.Join(htmlParts, "\n"+indentation)
							fmt.Fprintf(mailLog, "└─ HTML:\n%s", htmlIndented)
						}

						color.HiBlack("%s", mailLog.String())
					}

					// send the email with the new mailer in case it was replaced
					if client != ae.Mailer {
						return ae.Mailer.Send(e.Message)
					}

					return e.Next()
				})
			},
		})
	}

	return client
}

// NewFilesystem creates a new local or S3 filesystem instance
// for managing regular app files (ex. record uploads)
// based on the current app settings.
//
// NB! Make sure to call Close() on the returned result
// after you are done working with it.
func (app *BaseApp) NewFilesystem() (fsys *filesystem.System, err error) {
	if app.settings != nil && app.settings.S3.Enabled {
		// S3
		fsys, err = filesystem.NewS3(
			app.settings.S3.Bucket,
			app.settings.S3.Region,
			app.settings.S3.Endpoint,
			app.settings.S3.AccessKey,
			app.settings.S3.Secret,
			app.settings.S3.ForcePathStyle,
		)
	} else {
		// local filesystem
		fsys, err = filesystem.NewLocal(filepath.Join(app.DataDir(), LocalStorageDirName))
	}
	if err != nil {
		return nil, err
	}

	fsys.SetContext(app.Context())

	// ruxbase: the hooks are always attached because a backup may start
	// while the filesystem is already in use

	// attach delete hook
	fsys.OnDelete().BindFunc(func(originalEvent *filesystem.DeleteEvent) error {
		appEvent := new(FilesystemDeleteEvent)
		appEvent.DeleteEvent = originalEvent
		appEvent.App = app

		return app.hooks._onFilesystemDelete.Trigger(appEvent, func(fde *FilesystemDeleteEvent) error {
			return originalEvent.Next()
		})
	})

	// attach write hook
	fsys.OnNewWriter().BindFunc(func(originalEvent *filesystem.NewWriterEvent) error {
		appEvent := new(FilesystemNewWriterEvent)
		appEvent.NewWriterEvent = originalEvent
		appEvent.App = app

		return app.hooks._onFilesystemNewWriter.Trigger(appEvent, func(fwe *FilesystemNewWriterEvent) error {
			return originalEvent.Next()
		})
	})

	return fsys, nil
}

// NewBackupsFilesystem creates a new local or S3 filesystem instance
// for managing app backups based on the current app settings.
//
// NB! Make sure to call Close() on the returned result
// after you are done working with it.
func (app *BaseApp) NewBackupsFilesystem() (fsys *filesystem.System, err error) {
	if app.settings != nil && app.settings.Backups.S3.Enabled {
		fsys, err = filesystem.NewS3(
			app.settings.Backups.S3.Bucket,
			app.settings.Backups.S3.Region,
			app.settings.Backups.S3.Endpoint,
			app.settings.Backups.S3.AccessKey,
			app.settings.Backups.S3.Secret,
			app.settings.Backups.S3.ForcePathStyle,
		)
	} else {
		// fallback to local filesystem
		// ruxbase: the stored backup archives are readable only by the app's user
		fsys, err = filesystem.NewLocalWithFileMode(filepath.Join(app.DataDir(), LocalBackupsDirName), backupFileMode)
	}
	if err != nil {
		return nil, err
	}

	fsys.SetContext(app.Context())

	return fsys, nil
}

// Restart restarts (aka. replaces) the current running application process.
//
// NB! It relies on execve which is supported only on UNIX based systems.
func (app *BaseApp) Restart() error {
	if runtime.GOOS == "windows" {
		return errors.New("restart is not supported on windows")
	}

	execPath, err := os.Executable()
	if err != nil {
		return err
	}

	event := &TerminateEvent{}
	event.App = app
	event.IsRestart = true

	return app.OnTerminate().Trigger(event, func(e *TerminateEvent) error {
		_ = e.App.ClearBootstrap()

		// attempt to restart the bootstrap process in case execve returns an error for some reason
		defer func() {
			if err := e.App.Bootstrap(); err != nil {
				app.Logger().Error("Failed to rebootstrap the application after failed app.Restart()", "error", err)
			}
		}()

		return execve(execPath, os.Args, os.Environ())
	})
}

// RunSystemMigrations applies all new migrations registered in the [core.SystemMigrations] list.
func (app *BaseApp) RunSystemMigrations() error {
	if app.config.PreparedRuntimeRole != "" {
		return ErrPreparedBootstrapOnly
	}
	_, err := NewMigrationsRunner(app, SystemMigrations).Up()
	return err
}

// RunAppMigrations applies all new migrations registered in the [core.AppMigrations] list.
func (app *BaseApp) RunAppMigrations() error {
	if app.config.PreparedRuntimeRole != "" {
		return ErrPreparedBootstrapOnly
	}
	_, err := NewMigrationsRunner(app, AppMigrations).Up()
	return err
}

// RunAllMigrations applies all system and app migrations
// (aka. from both [core.SystemMigrations] and [core.AppMigrations]).
func (app *BaseApp) RunAllMigrations() error {
	if app.config.PreparedRuntimeRole != "" {
		return ErrPreparedBootstrapOnly
	}
	list := MigrationsList{}
	list.Copy(SystemMigrations)
	list.Copy(AppMigrations)
	_, err := NewMigrationsRunner(app, list).Up()
	return err
}

// -------------------------------------------------------------------
// App event hooks
// -------------------------------------------------------------------

func (app *BaseApp) OnBootstrap() *hook.Hook[*BootstrapEvent] {
	return app.hooks.onBootstrap
}

func (app *BaseApp) OnBootstrapClear() *hook.Hook[*BootstrapEvent] {
	return app.hooks.onBootstrapClear
}

func (app *BaseApp) OnServe() *hook.Hook[*ServeEvent] {
	return app.hooks.onServe
}

func (app *BaseApp) OnTerminate() *hook.Hook[*TerminateEvent] {
	return app.hooks.onTerminate
}

func (app *BaseApp) OnBackupCreate() *hook.Hook[*BackupEvent] {
	return app.hooks.onBackupCreate
}

func (app *BaseApp) OnBackupRestore() *hook.Hook[*BackupEvent] {
	return app.hooks.onBackupRestore
}

// ---------------------------------------------------------------

func (app *BaseApp) OnModelCreate(tags ...string) *hook.TaggedHook[*ModelEvent] {
	return hook.NewTaggedHook(app.hooks.onModelCreate, tags...)
}

func (app *BaseApp) OnModelCreateExecute(tags ...string) *hook.TaggedHook[*ModelEvent] {
	return hook.NewTaggedHook(app.hooks.onModelCreateExecute, tags...)
}

func (app *BaseApp) OnModelAfterCreateSuccess(tags ...string) *hook.TaggedHook[*ModelEvent] {
	return hook.NewTaggedHook(app.hooks.onModelAfterCreateSuccess, tags...)
}

func (app *BaseApp) OnModelAfterCreateError(tags ...string) *hook.TaggedHook[*ModelErrorEvent] {
	return hook.NewTaggedHook(app.hooks.onModelAfterCreateError, tags...)
}

func (app *BaseApp) OnModelUpdate(tags ...string) *hook.TaggedHook[*ModelEvent] {
	return hook.NewTaggedHook(app.hooks.onModelUpdate, tags...)
}

func (app *BaseApp) OnModelUpdateExecute(tags ...string) *hook.TaggedHook[*ModelEvent] {
	return hook.NewTaggedHook(app.hooks.onModelUpdateWrite, tags...)
}

func (app *BaseApp) OnModelAfterUpdateSuccess(tags ...string) *hook.TaggedHook[*ModelEvent] {
	return hook.NewTaggedHook(app.hooks.onModelAfterUpdateSuccess, tags...)
}

func (app *BaseApp) OnModelAfterUpdateError(tags ...string) *hook.TaggedHook[*ModelErrorEvent] {
	return hook.NewTaggedHook(app.hooks.onModelAfterUpdateError, tags...)
}

func (app *BaseApp) OnModelValidate(tags ...string) *hook.TaggedHook[*ModelEvent] {
	return hook.NewTaggedHook(app.hooks.onModelValidate, tags...)
}

func (app *BaseApp) OnModelDelete(tags ...string) *hook.TaggedHook[*ModelEvent] {
	return hook.NewTaggedHook(app.hooks.onModelDelete, tags...)
}

func (app *BaseApp) OnModelDeleteExecute(tags ...string) *hook.TaggedHook[*ModelEvent] {
	return hook.NewTaggedHook(app.hooks.onModelDeleteExecute, tags...)
}

func (app *BaseApp) OnModelAfterDeleteSuccess(tags ...string) *hook.TaggedHook[*ModelEvent] {
	return hook.NewTaggedHook(app.hooks.onModelAfterDeleteSuccess, tags...)
}

func (app *BaseApp) OnModelAfterDeleteError(tags ...string) *hook.TaggedHook[*ModelErrorEvent] {
	return hook.NewTaggedHook(app.hooks.onModelAfterDeleteError, tags...)
}

func (app *BaseApp) OnRecordEnrich(tags ...string) *hook.TaggedHook[*RecordEnrichEvent] {
	return hook.NewTaggedHook(app.hooks.onRecordEnrich, tags...)
}

func (app *BaseApp) OnRecordValidate(tags ...string) *hook.TaggedHook[*RecordEvent] {
	return hook.NewTaggedHook(app.hooks.onRecordValidate, tags...)
}

func (app *BaseApp) OnRecordCreate(tags ...string) *hook.TaggedHook[*RecordEvent] {
	return hook.NewTaggedHook(app.hooks.onRecordCreate, tags...)
}

func (app *BaseApp) OnRecordCreateExecute(tags ...string) *hook.TaggedHook[*RecordEvent] {
	return hook.NewTaggedHook(app.hooks.onRecordCreateExecute, tags...)
}

func (app *BaseApp) OnRecordAfterCreateSuccess(tags ...string) *hook.TaggedHook[*RecordEvent] {
	return hook.NewTaggedHook(app.hooks.onRecordAfterCreateSuccess, tags...)
}

func (app *BaseApp) OnRecordAfterCreateError(tags ...string) *hook.TaggedHook[*RecordErrorEvent] {
	return hook.NewTaggedHook(app.hooks.onRecordAfterCreateError, tags...)
}

func (app *BaseApp) OnRecordUpdate(tags ...string) *hook.TaggedHook[*RecordEvent] {
	return hook.NewTaggedHook(app.hooks.onRecordUpdate, tags...)
}

func (app *BaseApp) OnRecordUpdateExecute(tags ...string) *hook.TaggedHook[*RecordEvent] {
	return hook.NewTaggedHook(app.hooks.onRecordUpdateExecute, tags...)
}

func (app *BaseApp) OnRecordAfterUpdateSuccess(tags ...string) *hook.TaggedHook[*RecordEvent] {
	return hook.NewTaggedHook(app.hooks.onRecordAfterUpdateSuccess, tags...)
}

func (app *BaseApp) OnRecordAfterUpdateError(tags ...string) *hook.TaggedHook[*RecordErrorEvent] {
	return hook.NewTaggedHook(app.hooks.onRecordAfterUpdateError, tags...)
}

func (app *BaseApp) OnRecordDelete(tags ...string) *hook.TaggedHook[*RecordEvent] {
	return hook.NewTaggedHook(app.hooks.onRecordDelete, tags...)
}

func (app *BaseApp) OnRecordDeleteExecute(tags ...string) *hook.TaggedHook[*RecordEvent] {
	return hook.NewTaggedHook(app.hooks.onRecordDeleteExecute, tags...)
}

func (app *BaseApp) OnRecordAfterDeleteSuccess(tags ...string) *hook.TaggedHook[*RecordEvent] {
	return hook.NewTaggedHook(app.hooks.onRecordAfterDeleteSuccess, tags...)
}

func (app *BaseApp) OnRecordAfterDeleteError(tags ...string) *hook.TaggedHook[*RecordErrorEvent] {
	return hook.NewTaggedHook(app.hooks.onRecordAfterDeleteError, tags...)
}

func (app *BaseApp) OnCollectionValidate(tags ...string) *hook.TaggedHook[*CollectionEvent] {
	return hook.NewTaggedHook(app.hooks.onCollectionValidate, tags...)
}

func (app *BaseApp) OnCollectionCreate(tags ...string) *hook.TaggedHook[*CollectionEvent] {
	return hook.NewTaggedHook(app.hooks.onCollectionCreate, tags...)
}

func (app *BaseApp) OnCollectionCreateExecute(tags ...string) *hook.TaggedHook[*CollectionEvent] {
	return hook.NewTaggedHook(app.hooks.onCollectionCreateExecute, tags...)
}

func (app *BaseApp) OnCollectionAfterCreateSuccess(tags ...string) *hook.TaggedHook[*CollectionEvent] {
	return hook.NewTaggedHook(app.hooks.onCollectionAfterCreateSuccess, tags...)
}

func (app *BaseApp) OnCollectionAfterCreateError(tags ...string) *hook.TaggedHook[*CollectionErrorEvent] {
	return hook.NewTaggedHook(app.hooks.onCollectionAfterCreateError, tags...)
}

func (app *BaseApp) OnCollectionUpdate(tags ...string) *hook.TaggedHook[*CollectionEvent] {
	return hook.NewTaggedHook(app.hooks.onCollectionUpdate, tags...)
}

func (app *BaseApp) OnCollectionUpdateExecute(tags ...string) *hook.TaggedHook[*CollectionEvent] {
	return hook.NewTaggedHook(app.hooks.onCollectionUpdateExecute, tags...)
}

func (app *BaseApp) OnCollectionAfterUpdateSuccess(tags ...string) *hook.TaggedHook[*CollectionEvent] {
	return hook.NewTaggedHook(app.hooks.onCollectionAfterUpdateSuccess, tags...)
}

func (app *BaseApp) OnCollectionAfterUpdateError(tags ...string) *hook.TaggedHook[*CollectionErrorEvent] {
	return hook.NewTaggedHook(app.hooks.onCollectionAfterUpdateError, tags...)
}

func (app *BaseApp) OnCollectionDelete(tags ...string) *hook.TaggedHook[*CollectionEvent] {
	return hook.NewTaggedHook(app.hooks.onCollectionDelete, tags...)
}

func (app *BaseApp) OnCollectionDeleteExecute(tags ...string) *hook.TaggedHook[*CollectionEvent] {
	return hook.NewTaggedHook(app.hooks.onCollectionDeleteExecute, tags...)
}

func (app *BaseApp) OnCollectionAfterDeleteSuccess(tags ...string) *hook.TaggedHook[*CollectionEvent] {
	return hook.NewTaggedHook(app.hooks.onCollectionAfterDeleteSuccess, tags...)
}

func (app *BaseApp) OnCollectionAfterDeleteError(tags ...string) *hook.TaggedHook[*CollectionErrorEvent] {
	return hook.NewTaggedHook(app.hooks.onCollectionAfterDeleteError, tags...)
}

// -------------------------------------------------------------------
// Mailer event hooks
// -------------------------------------------------------------------

func (app *BaseApp) OnMailerSend() *hook.Hook[*MailerEvent] {
	return app.hooks.onMailerSend
}

func (app *BaseApp) OnMailerRecordPasswordResetSend(tags ...string) *hook.TaggedHook[*MailerRecordEvent] {
	return hook.NewTaggedHook(app.hooks.onMailerRecordPasswordResetSend, tags...)
}

func (app *BaseApp) OnMailerRecordVerificationSend(tags ...string) *hook.TaggedHook[*MailerRecordEvent] {
	return hook.NewTaggedHook(app.hooks.onMailerRecordVerificationSend, tags...)
}

func (app *BaseApp) OnMailerRecordEmailChangeSend(tags ...string) *hook.TaggedHook[*MailerRecordEvent] {
	return hook.NewTaggedHook(app.hooks.onMailerRecordEmailChangeSend, tags...)
}

func (app *BaseApp) OnMailerRecordOTPSend(tags ...string) *hook.TaggedHook[*MailerRecordEvent] {
	return hook.NewTaggedHook(app.hooks.onMailerRecordOTPSend, tags...)
}

func (app *BaseApp) OnMailerRecordAuthAlertSend(tags ...string) *hook.TaggedHook[*MailerRecordEvent] {
	return hook.NewTaggedHook(app.hooks.onMailerRecordAuthAlertSend, tags...)
}

// -------------------------------------------------------------------
// Filesystem event hooks
// -------------------------------------------------------------------

func (app *BaseApp) onFilesystemNewWriter() *hook.Hook[*FilesystemNewWriterEvent] {
	return app.hooks._onFilesystemNewWriter
}

func (app *BaseApp) onFilesystemDelete() *hook.Hook[*FilesystemDeleteEvent] {
	return app.hooks._onFilesystemDelete
}

// -------------------------------------------------------------------
// Realtime API event hooks
// -------------------------------------------------------------------

func (app *BaseApp) OnRealtimeConnectRequest() *hook.Hook[*RealtimeConnectRequestEvent] {
	return app.hooks.onRealtimeConnectRequest
}

func (app *BaseApp) OnRealtimeMessageSend() *hook.Hook[*RealtimeMessageEvent] {
	return app.hooks.onRealtimeMessageSend
}

func (app *BaseApp) OnRealtimeSubscribeRequest() *hook.Hook[*RealtimeSubscribeRequestEvent] {
	return app.hooks.onRealtimeSubscribeRequest
}

// -------------------------------------------------------------------
// Settings API event hooks
// -------------------------------------------------------------------

func (app *BaseApp) OnSettingsListRequest() *hook.Hook[*SettingsListRequestEvent] {
	return app.hooks.onSettingsListRequest
}

func (app *BaseApp) OnSettingsUpdateRequest() *hook.Hook[*SettingsUpdateRequestEvent] {
	return app.hooks.onSettingsUpdateRequest
}

func (app *BaseApp) OnSettingsReload() *hook.Hook[*SettingsReloadEvent] {
	return app.hooks.onSettingsReload
}

// -------------------------------------------------------------------
// File API event hooks
// -------------------------------------------------------------------

func (app *BaseApp) OnFileDownloadRequest(tags ...string) *hook.TaggedHook[*FileDownloadRequestEvent] {
	return hook.NewTaggedHook(app.hooks.onFileDownloadRequest, tags...)
}

func (app *BaseApp) OnFileTokenRequest(tags ...string) *hook.TaggedHook[*FileTokenRequestEvent] {
	return hook.NewTaggedHook(app.hooks.onFileTokenRequest, tags...)
}

// -------------------------------------------------------------------
// Record auth API event hooks
// -------------------------------------------------------------------

func (app *BaseApp) OnRecordAuthRequest(tags ...string) *hook.TaggedHook[*RecordAuthRequestEvent] {
	return hook.NewTaggedHook(app.hooks.onRecordAuthRequest, tags...)
}

func (app *BaseApp) OnRecordAuthWithPasswordRequest(tags ...string) *hook.TaggedHook[*RecordAuthWithPasswordRequestEvent] {
	return hook.NewTaggedHook(app.hooks.onRecordAuthWithPasswordRequest, tags...)
}

func (app *BaseApp) OnRecordAuthWithOAuth2Request(tags ...string) *hook.TaggedHook[*RecordAuthWithOAuth2RequestEvent] {
	return hook.NewTaggedHook(app.hooks.onRecordAuthWithOAuth2Request, tags...)
}

func (app *BaseApp) OnRecordAuthRefreshRequest(tags ...string) *hook.TaggedHook[*RecordAuthRefreshRequestEvent] {
	return hook.NewTaggedHook(app.hooks.onRecordAuthRefreshRequest, tags...)
}

func (app *BaseApp) OnRecordRequestPasswordResetRequest(tags ...string) *hook.TaggedHook[*RecordRequestPasswordResetRequestEvent] {
	return hook.NewTaggedHook(app.hooks.onRecordRequestPasswordResetRequest, tags...)
}

func (app *BaseApp) OnRecordConfirmPasswordResetRequest(tags ...string) *hook.TaggedHook[*RecordConfirmPasswordResetRequestEvent] {
	return hook.NewTaggedHook(app.hooks.onRecordConfirmPasswordResetRequest, tags...)
}

func (app *BaseApp) OnRecordRequestVerificationRequest(tags ...string) *hook.TaggedHook[*RecordRequestVerificationRequestEvent] {
	return hook.NewTaggedHook(app.hooks.onRecordRequestVerificationRequest, tags...)
}

func (app *BaseApp) OnRecordConfirmVerificationRequest(tags ...string) *hook.TaggedHook[*RecordConfirmVerificationRequestEvent] {
	return hook.NewTaggedHook(app.hooks.onRecordConfirmVerificationRequest, tags...)
}

func (app *BaseApp) OnRecordRequestEmailChangeRequest(tags ...string) *hook.TaggedHook[*RecordRequestEmailChangeRequestEvent] {
	return hook.NewTaggedHook(app.hooks.onRecordRequestEmailChangeRequest, tags...)
}

func (app *BaseApp) OnRecordConfirmEmailChangeRequest(tags ...string) *hook.TaggedHook[*RecordConfirmEmailChangeRequestEvent] {
	return hook.NewTaggedHook(app.hooks.onRecordConfirmEmailChangeRequest, tags...)
}

func (app *BaseApp) OnRecordRequestOTPRequest(tags ...string) *hook.TaggedHook[*RecordCreateOTPRequestEvent] {
	return hook.NewTaggedHook(app.hooks.onRecordRequestOTPRequest, tags...)
}

func (app *BaseApp) OnRecordAuthWithOTPRequest(tags ...string) *hook.TaggedHook[*RecordAuthWithOTPRequestEvent] {
	return hook.NewTaggedHook(app.hooks.onRecordAuthWithOTPRequest, tags...)
}

// -------------------------------------------------------------------
// Record CRUD API event hooks
// -------------------------------------------------------------------

func (app *BaseApp) OnRecordsListRequest(tags ...string) *hook.TaggedHook[*RecordsListRequestEvent] {
	return hook.NewTaggedHook(app.hooks.onRecordsListRequest, tags...)
}

func (app *BaseApp) OnRecordViewRequest(tags ...string) *hook.TaggedHook[*RecordRequestEvent] {
	return hook.NewTaggedHook(app.hooks.onRecordViewRequest, tags...)
}

func (app *BaseApp) OnRecordCreateRequest(tags ...string) *hook.TaggedHook[*RecordRequestEvent] {
	return hook.NewTaggedHook(app.hooks.onRecordCreateRequest, tags...)
}

func (app *BaseApp) OnRecordUpdateRequest(tags ...string) *hook.TaggedHook[*RecordRequestEvent] {
	return hook.NewTaggedHook(app.hooks.onRecordUpdateRequest, tags...)
}

func (app *BaseApp) OnRecordDeleteRequest(tags ...string) *hook.TaggedHook[*RecordRequestEvent] {
	return hook.NewTaggedHook(app.hooks.onRecordDeleteRequest, tags...)
}

// -------------------------------------------------------------------
// Collection API event hooks
// -------------------------------------------------------------------

func (app *BaseApp) OnCollectionsListRequest() *hook.Hook[*CollectionsListRequestEvent] {
	return app.hooks.onCollectionsListRequest
}

func (app *BaseApp) OnCollectionViewRequest() *hook.Hook[*CollectionRequestEvent] {
	return app.hooks.onCollectionViewRequest
}

func (app *BaseApp) OnCollectionCreateRequest() *hook.Hook[*CollectionRequestEvent] {
	return app.hooks.onCollectionCreateRequest
}

func (app *BaseApp) OnCollectionUpdateRequest() *hook.Hook[*CollectionRequestEvent] {
	return app.hooks.onCollectionUpdateRequest
}

func (app *BaseApp) OnCollectionDeleteRequest() *hook.Hook[*CollectionRequestEvent] {
	return app.hooks.onCollectionDeleteRequest
}

func (app *BaseApp) OnCollectionsImportRequest() *hook.Hook[*CollectionsImportRequestEvent] {
	return app.hooks.onCollectionsImportRequest
}

func (app *BaseApp) OnBatchRequest() *hook.Hook[*BatchRequestEvent] {
	return app.hooks.onBatchRequest
}

// -------------------------------------------------------------------
// Helpers
// -------------------------------------------------------------------

// ruxbase: a single Postgres pool instead of the SQLite concurrent and nonconcurrent pools
func (app *BaseApp) initDataDB() error {
	if app.config.DatabaseURL == "" {
		return errors.New("missing database connection string: set the " + DatabaseURLEnv + " env variable (eg. postgres://user:pass@localhost:5432/ruxbase)")
	}

	db, err := app.config.DBConnect(app.config.DatabaseURL)
	if err != nil {
		return err
	}
	db.DB().SetMaxOpenConns(app.config.DataMaxOpenConns)
	db.DB().SetMaxIdleConns(app.config.DataMaxIdleConns)
	db.DB().SetConnMaxIdleTime(3 * time.Minute)
	db.DB().SetConnMaxLifetime(app.config.ConnMaxLifetime) // (<= 0 is no limit)

	if app.IsDev() {
		db.QueryLogFunc = func(ctx context.Context, t time.Duration, sql string, rows *sql.Rows, err error) {
			color.HiBlack("[%.2fms] %v\n", float64(t.Milliseconds()), normalizeSQLLog(sql))
		}
		db.ExecLogFunc = func(ctx context.Context, t time.Duration, sql string, result sql.Result, err error) {
			color.HiBlack("[%.2fms] %v\n", float64(t.Milliseconds()), normalizeSQLLog(sql))
		}
	}

	// Postgres handles the concurrent writes on its own so there is no
	// need for a separate single connection pool (DB() returns the same pool)
	app.concurrentDB = db
	app.nonconcurrentDB = db
	app.dataDB = db

	// ruxbase: see db_reserved.go
	url := app.config.DatabaseURL
	app.reserved.setConnector(func() (*sql.DB, error) {
		reserved, err := app.config.DBConnect(url)
		if err != nil {
			return nil, err
		}
		return reserved.DB(), nil
	})

	return nil
}

// ruxbase: the identifiers are logged with double quotes instead of backticks
var sqlLogReplacements = []struct {
	pattern     *regexp.Regexp
	replacement string
}{
	{regexp.MustCompile(`\[\[([^\[\]\{\}\.]+)\.([^\[\]\{\}\.]+)\]\]`), `"$1"."$2"`},
	{regexp.MustCompile(`\{\{([^\[\]\{\}\.]+)\.([^\[\]\{\}\.]+)\}\}`), `"$1"."$2"`},
	{regexp.MustCompile(`([^'"])?\{\{`), `$1"`},
	{regexp.MustCompile(`\}\}([^'"])?`), `"$1`},
	{regexp.MustCompile(`([^'"])?\[\[`), `$1"`},
	{regexp.MustCompile(`\]\]([^'"])?`), `"$1`},
	{regexp.MustCompile(`<nil>`), "NULL"},
}

// normalizeSQLLog replaces common query builder characters with their plain SQL version for easier debugging.
// The query is still not suitable for execution and should be used only for log and debug purposes
// (the normalization is done here to avoid breaking changes in dbx).
func normalizeSQLLog(sql string) string {
	for _, item := range sqlLogReplacements {
		sql = item.pattern.ReplaceAllString(sql, item.replacement)
	}

	return sql
}

// ruxbase: a single Postgres pool with the "_aux" schema of the main (or the logs) database
func (app *BaseApp) initAuxDB() error {
	dsn := app.config.LogsDatabaseURL
	if dsn == "" {
		dsn = app.config.DatabaseURL
	}

	// the logs tables live in their own schema so that the auxiliary
	// queries could keep using the unqualified table names
	dsn, err := dsnWithRuntimeParam(dsn, "search_path", AuxSchema)
	if err != nil {
		return err
	}

	db, err := app.config.DBConnect(dsn)
	if err != nil {
		return err
	}
	db.DB().SetMaxOpenConns(app.config.AuxMaxOpenConns)
	db.DB().SetMaxIdleConns(app.config.AuxMaxIdleConns)
	db.DB().SetConnMaxIdleTime(3 * time.Minute)
	db.DB().SetConnMaxLifetime(app.config.ConnMaxLifetime) // (<= 0 is no limit)

	app.auxConcurrentDB = db
	app.auxNonconcurrentDB = db

	return nil
}

// @todo remove after refactoring the FilesManager interface
func supportFiles(m Model) bool {
	var collection *Collection
	switch v := m.(type) {
	case *Collection:
		collection = v
	case *Record:
		collection = v.Collection()
	case RecordProxy:
		if v.ProxyRecord() != nil {
			collection = v.ProxyRecord().Collection()
		}
	}

	if collection == nil {
		return true
	}

	for _, f := range collection.Fields {
		if f.Type() == FieldTypeFile {
			return true
		}
	}

	return false
}

func (app *BaseApp) registerBaseHooks() {
	deletePrefix := func(prefix string) error {
		fs, err := app.NewFilesystem()
		if err != nil {
			return err
		}
		defer fs.Close()

		failed := fs.DeletePrefix(prefix)
		if len(failed) > 0 {
			return errors.New("failed to delete the files at " + prefix)
		}

		return nil
	}

	maxFilesDeleteWorkers := cast.ToInt64(os.Getenv("PB_FILES_DELETE_MAX_WORKERS"))
	if maxFilesDeleteWorkers <= 0 {
		maxFilesDeleteWorkers = 2000 // the value is arbitrary chosen and may change in the future
	}

	deleteSem := semaphore.NewWeighted(maxFilesDeleteWorkers)

	// try to delete the storage files from deleted Collection, Records, etc. model
	app.OnModelAfterDeleteSuccess().Bind(&hook.Handler[*ModelEvent]{
		Id: "__pbFilesManagerDelete__",
		Func: func(e *ModelEvent) error {
			if m, ok := e.Model.(FilesManager); ok && m.BaseFilesPath() != "" && supportFiles(e.Model) {
				// ensure that there is a trailing slash so that the list iterator could start walking from the prefix dir
				// (https://github.com/pocketbase/pocketbase/discussions/5246#discussioncomment-10128955)
				prefix := strings.TrimRight(m.BaseFilesPath(), "/") + "/"

				// note: for now assume no context cancellation
				err := deleteSem.Acquire(context.Background(), 1)
				if err != nil {
					app.Logger().Error(
						"Failed to delete storage prefix (couldn't acquire a worker)",
						slog.String("prefix", prefix),
						slog.String("error", err.Error()),
					)
				} else {
					// run in the background for "optimistic" delete to avoid blocking the delete transaction
					routine.FireAndForget(func() {
						defer deleteSem.Release(1)

						if err := deletePrefix(prefix); err != nil {
							app.Logger().Error(
								"Failed to delete storage prefix (non critical error; usually could happen because of S3 api limits)",
								slog.String("prefix", prefix),
								slog.String("error", err.Error()),
							)
						}
					})
				}
			}

			return e.Next()
		},
		Priority: -99,
	})

	app.OnServe().Bind(&hook.Handler[*ServeEvent]{
		Id: "__pbCronStart__",
		Func: func(e *ServeEvent) error {
			app.Cron().Start()
			return e.Next()
		},
		Priority: 999,
	})

	app.OnBootstrapClear().Bind(&hook.Handler[*BootstrapEvent]{
		Id: "__pbCronStop__",
		Func: func(e *BootstrapEvent) error {
			app.Cron().Stop()
			return e.Next()
		},
		Priority: 999,
	})

	// ruxbase: there is no __pbDBOptimize__ cron (it ran only SQLite PRAGMAs)
	app.registerSettingsHooks()
	app.registerAutobackupHooks()
	app.registerCollectionHooks()
	app.registerRecordHooks()
	app.registerSuperuserHooks()
	app.registerExternalAuthHooks()
	app.registerMFAHooks()
	app.registerOTPHooks()
	app.registerAuthOriginHooks()
	app.registerNotifyWatcherHooks()
	// ruxbase: the cluster hooks
	app.registerClusterHooks()
}

// getLoggerMinLevel returns the logger min level based on the
// app configurations (dev mode, settings, etc.).
//
// If not in dev mode - returns the level from the app settings.
//
// If the app is in dev mode it returns -9999 level allowing to print
// practically all logs to the terminal.
// In this case DB logs are still filtered but the checks for the min level are done
// in the BatchOptions.BeforeAddFunc instead of the slog.Handler.Enabled() method.
func getLoggerMinLevel(app App) slog.Level {
	var minLevel slog.Level

	if app.IsDev() {
		minLevel = -99999
	} else if app.Settings() != nil {
		minLevel = slog.Level(app.Settings().logsConfig().MinLevel) // ruxbase
	}

	return minLevel
}

func (app *BaseApp) initLogger() error {
	// ruxbase: capture the printer before starting background work.
	printer := app.logPrinter
	if printer == nil {
		printer = printLog
	}

	var stopped atomic.Bool
	var writeMu sync.Mutex
	var activeWrites int
	var writesDrained chan struct{}
	var stopOnce sync.Once

	duration := 3 * time.Second
	ticker := time.NewTicker(duration)

	done := make(chan struct{})
	tickerDone := make(chan struct{})

	writeLogsBatch := func(txApp App, batch []*Log) error {
		const chunkSize = 200
		for start := 0; start < len(batch); start += chunkSize {
			end := start + chunkSize
			if end > len(batch) {
				end = len(batch)
			}
			chunk := batch[start:end]

			var valuesSQL strings.Builder
			params := dbx.Params{}
			for i, model := range chunk {
				data, err := model.DBExport(txApp)
				if err != nil {
					return err
				}
				if _, ok := data[idColumn]; !ok {
					data[idColumn] = model.PK()
				}
				if cast.ToString(data[idColumn]) == "" {
					return errors.New("empty primary key is not allowed when using the DBExporter interface")
				}
				if i > 0 {
					valuesSQL.WriteByte(',')
				}
				suffix := strconv.Itoa(i)
				valuesSQL.WriteString("({:id" + suffix + "},{:created" + suffix + "},{:level" + suffix + "},{:message" + suffix + "},{:data" + suffix + "})")
				params["id"+suffix] = data["id"]
				params["created"+suffix] = data["created"]
				params["level"+suffix] = data["level"]
				params["message"+suffix] = data["message"]
				params["data"+suffix] = data["data"]
			}

			q := txApp.AuxNonconcurrentDB().NewQuery(
				"INSERT INTO {{" + LogsTableName + "}} ([[id]], [[created]], [[level]], [[message]], [[data]]) VALUES " + valuesSQL.String(),
			).Bind(params)

			if err := baseLockRetry(func(attempt int) error {
				_, err := q.Execute()
				return err
			}, defaultMaxLockRetries); err != nil {
				return err
			}

			for _, model := range chunk {
				model.MarkAsNotNew()
			}
		}

		return nil
	}

	runLogsWrite := func(logs []*logger.Log) {
		if !app.IsBootstrapped() || app.Settings().logsConfig().MaxDays == 0 || len(logs) == 0 {
			return
		}

		// ruxbase: batch-insert logs in one multi-row INSERT per chunk when none of
		// the three sequential hook checks (OnModelValidate, OnModelCreate,
		// OnModelCreateExecute) finds an applicable "_logs" handler other than
		// verified internal Collection/Record pointers. Hook registry locks are
		// never held across DB transactions or user callbacks; any applicable
		// hook registered before runLogsWrite begins is guaranteed to be observed.
		logTags := []string{LogsTableName}
		useFastBatch := !app.OnModelValidate().HasApplicableHandlersExcludingPtrs(logTags, app.internalModelHooks...) &&
			!app.OnModelCreate().HasApplicableHandlersExcludingPtrs(logTags, app.internalModelHooks...) &&
			!app.OnModelCreateExecute().HasApplicableHandlersExcludingPtrs(logTags, app.internalModelHooks...)

		err := app.AuxRunInTransaction(func(txApp App) error {
			models := make([]*Log, 0, len(logs))
			for _, l := range logs {
				// ruxbase: post-commit hooks must retain each saved log's identity.
				model := &Log{}
				model.MarkAsNew()
				model.Id = GenerateDefaultRandomId()
				model.Level = int(l.Level)
				model.Message = l.Message
				model.Data = l.Data
				model.Created, _ = types.ParseDateTime(l.Time)
				models = append(models, model)
			}

			if !useFastBatch {
				for _, model := range models {
					if err := txApp.AuxSave(model); err != nil {
						log.Println("Failed to write log", err) // ruxbase: the entry can hold secrets
					}
				}
				return nil
			}

			if txBaseApp, ok := txApp.(*BaseApp); ok && txBaseApp.txInfo != nil {
				txBaseApp.txInfo.OnComplete(func(txErr error) error {
					rootApp := txBaseApp.rootNonTransactionalApp()
					if txErr != nil {
						var hookErrs []error
						for _, model := range models {
							model.MarkAsNew()
							if rootApp.OnModelAfterCreateError().Length() > 0 {
								errEvent := &ModelErrorEvent{
									ModelEvent: ModelEvent{
										App:   rootApp,
										Type:  ModelEventTypeCreate,
										Model: model,
									},
									Error: txErr,
								}
								if err := rootApp.OnModelAfterCreateError().Trigger(errEvent); err != nil {
									hookErrs = append(hookErrs, err)
								}
							}
						}
						return errors.Join(hookErrs...)
					}

					if rootApp.OnModelAfterCreateSuccess().Length() == 0 {
						return nil
					}

					var hookErrs []error
					for _, model := range models {
						event := &ModelEvent{
							App:   rootApp,
							Type:  ModelEventTypeCreate,
							Model: model,
						}
						if err := rootApp.OnModelAfterCreateSuccess().Trigger(event); err != nil {
							hookErrs = append(hookErrs, err)
						}
					}
					return errors.Join(hookErrs...)
				})
			}

			return writeLogsBatch(txApp, models)
		})
		if err != nil {
			log.Println("Failed to write logs batch", err)
			printFailedLogs(logs) // ruxbase
		}
	}

	handler := logger.NewBatchHandler(logger.BatchOptions{
		Level:     getLoggerMinLevel(app),
		BatchSize: 200,
		BeforeAddFunc: func(ctx context.Context, log *logger.Log) bool {
			logs := app.Settings().logsConfig() // ruxbase: read one synchronized snapshot
			if app.IsDev() {
				printer(log)

				// manually check the log level and skip if necessary
				if log.Level < slog.Level(logs.MinLevel) {
					return false
				}
			}

			if !stopped.Load() {
				ticker.Reset(duration)
			}

			return logs.MaxDays > 0
		},
		WriteFunc: func(ctx context.Context, logs []*logger.Log) error {
			// don't block and wait for the write transaction to complete
			// when we can't be sure if the logs write wasn't triggered while
			// inside another AUX db transaction (ticker or batch threshold reached)
			// which can block indefinitely and cause deadlock
			// (https://github.com/pocketbase/pocketbase/issues/7836)
			shouldBlock, _ := ctx.Value(logger.BlockKey).(bool)
			if shouldBlock {
				runLogsWrite(logs)
			} else {
				writeMu.Lock()
				if stopped.Load() {
					writeMu.Unlock()
					return nil
				}
				activeWrites++
				writeMu.Unlock()

				routine.FireAndForget(func() {
					defer func() {
						writeMu.Lock()
						activeWrites--
						var ch chan struct{}
						if activeWrites == 0 && writesDrained != nil {
							ch = writesDrained
							writesDrained = nil
						}
						writeMu.Unlock()
						if ch != nil {
							close(ch)
						}
					}()
					runLogsWrite(logs)
				})
			}

			return nil
		},
	})

	routine.FireAndForget(func() {
		defer close(tickerDone)
		ctx := context.Background()

		for {
			select {
			case <-done:
				return
			case <-ticker.C:
				handler.WriteAll(ctx)
			}
		}
	})

	app.logger = slog.New(handler)

	// attempt to write all queued logs before clearing the application bootstrap state
	app.OnBootstrapClear().Bind(&hook.Handler[*BootstrapEvent]{
		Id: "__pbAppLoggerFlushBeforeStop__",
		Func: func(e *BootstrapEvent) error {
			// ruxbase: serialize stopped.Store(true) under writeMu so no WriteFunc
			// can pass stopped.Load() without already having incremented activeWrites.
			stopOnce.Do(func() {
				writeMu.Lock()
				stopped.Store(true)
				writeMu.Unlock()
				ticker.Stop()
				close(done)
			})
			<-tickerDone

			// extra precaution in case the hook was manually triggered while inside aux db transaction
			_, isTx := e.App.AuxNonconcurrentDB().Unwrap().(*dbx.Tx)
			ctx := context.WithValue(e.App.Context(), logger.BlockKey, !isTx)
			handler.WriteAll(ctx)

			// ruxbase: drain in-flight background log writes before ClearBootstrap closes DB pools
			if !isTx {
				writeMu.Lock()
				var drainCh chan struct{}
				if activeWrites > 0 {
					if writesDrained == nil {
						writesDrained = make(chan struct{})
					}
					drainCh = writesDrained
				}
				writeMu.Unlock()
				if drainCh != nil {
					<-drainCh
				}
			}

			return e.Next()
		},
		Priority: -999,
	})

	// reload log handler level (if initialized)
	app.OnSettingsReload().Bind(&hook.Handler[*SettingsReloadEvent]{
		Id: "__pbAppLoggerOnSettingsReload__",
		Func: func(e *SettingsReloadEvent) error {
			err := e.Next()
			if err != nil {
				return err
			}

			// ruxbase: serialize publishing the level with settings loads.
			settings := e.App.Settings()
			settings.mu.RLock()
			logs := settings.Logs
			if h, ok := e.App.Logger().Handler().(*logger.BatchHandler); ok {
				level := slog.Level(logs.MinLevel)
				if e.App.IsDev() {
					level = -99999
				}
				h.SetLevel(level)
			}
			settings.mu.RUnlock()

			// try to clear old logs not matching the new settings
			createdBefore := types.NowDateTime().AddDate(0, 0, -1*logs.MaxDays)
			expr := dbx.NewExp("[[created]] <= {:date} OR [[level]] < {:level}", dbx.Params{
				"date":  createdBefore.String(),
				"level": logs.MinLevel,
			})
			_, err = e.App.AuxNonconcurrentDB().Delete((&Log{}).TableName(), expr).Execute()
			if err != nil {
				e.App.Logger().Warn("Failed to cleanup old logs", "error", err)
			}

			// ruxbase: no VACUUM of the logs database
			// note: the deleted rows space is reclaimed by the Postgres autovacuum

			return nil
		},
		Priority: -999,
	})

	// cleanup old logs
	app.Cron().Add("__pbLogsCleanup__", "0 */6 * * *", func() {
		deleteErr := app.DeleteOldLogs(time.Now().AddDate(0, 0, -1*app.Settings().logsConfig().MaxDays))
		if deleteErr != nil {
			app.Logger().Warn("Failed to delete old logs", "error", deleteErr)
		}
	})

	return nil
}
