package core

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"github.com/AbdullahZaher/ruxbase/core/cluster"
	"github.com/AbdullahZaher/ruxbase/tools/search"
	"github.com/AbdullahZaher/ruxbase/tools/security"
)

// ErrRPCAccessDenied is returned when the access rule of an exposed function
// doesn't allow the call.
var ErrRPCAccessDenied = errors.New("unauthorized: the function access rule doesn't allow the call")

// ErrRPCAmbiguous is returned when a function name matches more than one
// function, because an access rule must apply to exactly one of them.
var ErrRPCAmbiguous = errors.New("ambiguous function name")

const DefaultRPCFunctionsTable = "_rpc_functions"

// RPCParam defines an individual argument for a PostgreSQL stored procedure.
type RPCParam struct {
	Name     string `json:"name"`
	DataType string `json:"dataType"`
}

// RPCFunction represents an introspected PostgreSQL stored procedure / function.
type RPCFunction struct {
	Name            string     `db:"name" json:"name"`
	Schema          string     `db:"schema" json:"schema"`
	ReturnType      string     `db:"return_type" json:"returnType"`
	ReturnsSet      bool       `db:"returns_set" json:"returnsSet"`
	Volatility      string     `db:"volatility" json:"volatility"` // "VOLATILE", "STABLE", "IMMUTABLE"
	SecurityDefiner bool       `db:"security_definer" json:"securityDefiner"`
	Arguments       string     `db:"arguments" json:"arguments"`
	Parameters      []RPCParam `db:"-" json:"parameters"`
	IsExposed       bool       `db:"-" json:"isExposed"`
	AccessRule      *string    `db:"access_rule" json:"accessRule"` // nil for superuser only, "" for public
	ParamsJSON      string     `db:"params_json" json:"-"`
	ArgTypes        string     `db:"arg_types" json:"-"`
	ArgNamesStr     string     `db:"arg_names" json:"-"`
	// Extension owning the function; set only by ListRPCFunctions.
	Extension string `db:"extension" json:"extension,omitempty"`
}

// ExposeFunctionOptions defines configuration for exposing an RPC function.
type ExposeFunctionOptions struct {
	FunctionName         string  `json:"functionName"`
	Schema               string  `json:"schema"`
	AccessRule           *string `json:"accessRule"`
	AllowSecurityDefiner bool    `json:"allowSecurityDefiner"`
}

func (app *BaseApp) initRPCFunctionsTable() error {
	return app.RunInTransaction(func(txApp App) error {
		if err := cluster.XactLock(txApp.DB(), "rpc:"+DefaultRPCFunctionsTable); err != nil {
			return err
		}

		query := fmt.Sprintf(`
			CREATE TABLE IF NOT EXISTS {{%s}} (
				[[name]] text PRIMARY KEY,
				[[schema]] text NOT NULL DEFAULT 'public',
				[[access_rule]] text,
				[[created]] bigint NOT NULL,
				[[updated]] bigint NOT NULL
			);
		`, DefaultRPCFunctionsTable)

		_, err := txApp.DB().NewQuery(query).Execute()
		return err
	})
}

// ListRPCFunctions lists all candidate user-defined functions in the specified PostgreSQL schema.
func (app *BaseApp) ListRPCFunctions(schema string) ([]*RPCFunction, error) {
	if schema == "" {
		schema = "public"
	}

	// Listing only reads: the registry is created by the first exposure, and
	// until then nothing is exposed.
	exposureColumn := "NULL::text AS [[access_rule]]"
	exposureJoin := ""
	hasRegistry := app.HasTable(DefaultRPCFunctionsTable)
	if hasRegistry {
		exposureColumn = "e.[[access_rule]]"
		exposureJoin = "LEFT JOIN {{" + DefaultRPCFunctionsTable + "}} e ON e.[[name]] = p.[[proname]] AND e.[[schema]] = n.[[nspname]]"
	}

	functions := []*RPCFunction{}

	err := app.ConcurrentDB().NewQuery(`
		SELECT
			p.[[proname]] AS [[name]],
			n.[[nspname]] AS [[schema]],
			format_type(p.[[prorettype]], null) AS [[return_type]],
			p.[[proretset]] AS [[returns_set]],
			CASE p.[[provolatile]]
				WHEN 'i' THEN 'IMMUTABLE'
				WHEN 's' THEN 'STABLE'
				ELSE 'VOLATILE'
			END AS [[volatility]],
			p.[[prosecdef]] AS [[security_definer]],
			COALESCE(pg_get_function_arguments(p.[[oid]]), '') AS [[arguments]],
			COALESCE(array_to_json(p.[[proargnames]])::text, '[]') AS [[arg_names]],
			COALESCE((
				SELECT json_agg(format_type(t.[[oid]], null) ORDER BY u.[[ord]])
				FROM unnest(p.[[proargtypes]]) WITH ORDINALITY AS u([[oid]], [[ord]])
				JOIN {{pg_type}} t ON t.[[oid]] = u.[[oid]]
			)::text, '[]') AS [[arg_types]],
			COALESCE((
				SELECT x.[[extname]]
				FROM {{pg_depend}} d
				JOIN {{pg_extension}} x ON x.[[oid]] = d.[[refobjid]]
				WHERE d.[[classid]] = 'pg_catalog.pg_proc'::regclass
					AND d.[[objid]] = p.[[oid]]
					AND d.[[refclassid]] = 'pg_catalog.pg_extension'::regclass
					AND d.[[deptype]] = 'e'
			), '') AS [[extension]],
			` + exposureColumn + `
		FROM {{pg_proc}} p
		JOIN {{pg_namespace}} n ON n.[[oid]] = p.[[pronamespace]]
		` + exposureJoin + `
		WHERE n.[[nspname]] = {:schema}
			AND p.[[prokind]] IN ('f', 'p')
			AND NOT starts_with(p.[[proname]], 'pg_')
			AND NOT starts_with(p.[[proname]], '_')
		ORDER BY p.[[proname]], pg_get_function_identity_arguments(p.[[oid]])
	`).Bind(dbx.Params{"schema": schema}).All(&functions)

	if err != nil {
		return nil, fmt.Errorf("failed to list RPC functions: %w", err)
	}

	for _, fn := range functions {
		parseRPCParameters(fn)
		if !hasRegistry {
			continue
		}
		// Function is exposed if record exists in _rpc_functions
		var count int
		_ = app.ConcurrentDB().Select("count(*)").
			From(DefaultRPCFunctionsTable).
			Where(dbx.HashExp{"name": fn.Name, "schema": fn.Schema}).
			Row(&count)
		fn.IsExposed = count > 0
	}

	return functions, nil
}

// IntrospectRPCFunction inspects a single named stored procedure. It only reads.
//
// A name that was exposed refers to the function in the registered schema,
// otherwise it must match exactly one function.
func (app *BaseApp) IntrospectRPCFunction(name string) (*RPCFunction, error) {
	return app.introspectRPCFunction(name, "")
}

// introspectRPCFunction is [BaseApp.IntrospectRPCFunction] limited to a schema
// (empty means the registered one, or any).
func (app *BaseApp) introspectRPCFunction(name string, schema string) (*RPCFunction, error) {
	if !identifierRegex.MatchString(name) {
		return nil, fmt.Errorf("invalid function name: %q", name)
	}

	exposure, err := app.findRPCExposure(name)
	if err != nil {
		return nil, err
	}
	if schema == "" && exposure != nil {
		schema = exposure.Schema
	}

	functions := []*RPCFunction{}
	err = app.ConcurrentDB().NewQuery(`
		SELECT
			p.[[proname]] AS [[name]],
			n.[[nspname]] AS [[schema]],
			format_type(p.[[prorettype]], null) AS [[return_type]],
			p.[[proretset]] AS [[returns_set]],
			CASE p.[[provolatile]]
				WHEN 'i' THEN 'IMMUTABLE'
				WHEN 's' THEN 'STABLE'
				ELSE 'VOLATILE'
			END AS [[volatility]],
			p.[[prosecdef]] AS [[security_definer]],
			COALESCE(pg_get_function_arguments(p.[[oid]]), '') AS [[arguments]],
			COALESCE(array_to_json(p.[[proargnames]])::text, '[]') AS [[arg_names]],
			COALESCE((
				SELECT json_agg(format_type(t.[[oid]], null) ORDER BY u.[[ord]])
				FROM unnest(p.[[proargtypes]]) WITH ORDINALITY AS u([[oid]], [[ord]])
				JOIN {{pg_type}} t ON t.[[oid]] = u.[[oid]]
			)::text, '[]') AS [[arg_types]]
		FROM {{pg_proc}} p
		JOIN {{pg_namespace}} n ON n.[[oid]] = p.[[pronamespace]]
		WHERE p.[[proname]] = {:name}
			AND n.[[nspname]] NOT IN ('pg_catalog', 'information_schema')
			AND ({:schema} = '' OR n.[[nspname]] = {:schema})
		LIMIT 2
	`).Bind(dbx.Params{"name": name, "schema": schema}).All(&functions)
	if err != nil {
		return nil, fmt.Errorf("failed to inspect function %q: %w", name, err)
	}
	if len(functions) == 0 {
		return nil, fmt.Errorf("function %q not found or not accessible: %w", name, sql.ErrNoRows)
	}
	if len(functions) > 1 {
		return nil, fmt.Errorf("%w: %q has several overloads or exists in several schemas", ErrRPCAmbiguous, name)
	}

	fn := functions[0]
	// the call is schema-qualified, so the name must survive quoting and dbx
	if strings.ContainsAny(fn.Schema, `"\{}[]`) {
		return nil, fmt.Errorf("function %q is in a schema with an unsupported name", name)
	}
	parseRPCParameters(fn)

	if exposure != nil && exposure.Schema == fn.Schema {
		fn.IsExposed = true
		fn.AccessRule = exposure.AccessRule
	}

	return fn, nil
}

type rpcExposure struct {
	Schema     string  `db:"schema"`
	AccessRule *string `db:"access_rule"`
}

// findRPCExposure returns the registry entry of a function name, or nil.
func (app *BaseApp) findRPCExposure(name string) (*rpcExposure, error) {
	if !app.HasTable(DefaultRPCFunctionsTable) {
		return nil, nil
	}

	exposure := &rpcExposure{}
	err := app.ConcurrentDB().Select("schema", "access_rule").
		From(DefaultRPCFunctionsTable).
		Where(dbx.HashExp{"name": name}).
		One(exposure)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("failed to read the exposure of %q: %w", name, err)
	}

	return exposure, nil
}

func parseRPCParameters(fn *RPCFunction) {
	var names []string
	var types []string

	if fn.ArgNamesStr != "" {
		_ = json.Unmarshal([]byte(fn.ArgNamesStr), &names)
	}
	if fn.ArgTypes != "" {
		_ = json.Unmarshal([]byte(fn.ArgTypes), &types)
	}

	inputCount := len(types)
	fn.Parameters = []RPCParam{}
	for i := 0; i < inputCount; i++ {
		name := fmt.Sprintf("p%d", i)
		if i < len(names) {
			name = names[i]
		}
		t := types[i]
		fn.Parameters = append(fn.Parameters, RPCParam{
			Name:     name,
			DataType: t,
		})
	}
}

// newRPCRuleRequestInfo returns the request data available to the function access rules.
func newRPCRuleRequestInfo(args map[string]any, authRecord *Record) *RequestInfo {
	return &RequestInfo{
		Context: RequestInfoContextDefault,
		Method:  http.MethodPost,
		Query:   map[string]string{},
		Headers: map[string]string{},
		Body:    args,
		Auth:    authRecord,
	}
}

// matchRPCAccessRule evaluates a function access rule with the same syntax and
// semantics as the collection API rules.
//
// The functions aren't related to a collection, so the rule is resolved against
// a single row virtual table that has only an "id" column.
func (app *BaseApp) matchRPCAccessRule(rule string, requestInfo *RequestInfo) (bool, error) {
	virtual := NewBaseCollection("__rpc_rule__" + security.PseudorandomString(6))

	query := app.ConcurrentDB().Select("(1)").
		PreFragment(fmt.Sprintf("WITH {{%s}} as (SELECT ''::text AS [[id]])", virtual.Name)).
		From(virtual.Name)

	resolver := NewRecordFieldResolver(app, virtual, requestInfo, true)

	expr, err := search.FilterData(rule).BuildExpr(resolver)
	if err != nil {
		return false, err
	}

	if err := resolver.UpdateQuery(query); err != nil {
		return false, err
	}

	var exists int
	err = query.AndWhere(expr).Limit(1).Row(&exists)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return false, err
	}

	return exists > 0, nil
}

// validateRPCAccessRule checks that the access rule can be evaluated.
func (app *BaseApp) validateRPCAccessRule(rule string) error {
	// the rules are evaluated only with the auth record and the function arguments
	for _, unsupported := range []string{"@request.headers", "@request.query"} {
		if strings.Contains(rule, unsupported) {
			return fmt.Errorf("%s is not supported in function access rules", unsupported)
		}
	}

	_, err := app.matchRPCAccessRule(rule, newRPCRuleRequestInfo(map[string]any{}, nil))

	return err
}

// ExposeRPCFunction registers a function in the exposure ledger with an access rule.
func (app *BaseApp) ExposeRPCFunction(opts ExposeFunctionOptions) (*RPCFunction, error) {
	if DangerousBuiltinFunctions[strings.ToLower(opts.FunctionName)] {
		return nil, fmt.Errorf("security violation: function %q is a blacklisted administrative function and cannot be exposed", opts.FunctionName)
	}

	fn, err := app.introspectRPCFunction(opts.FunctionName, opts.Schema)
	if err != nil {
		return nil, err
	}

	if fn.SecurityDefiner && (opts.AccessRule != nil && *opts.AccessRule == "") && !opts.AllowSecurityDefiner {
		return nil, fmt.Errorf("security violation: function %q is SECURITY DEFINER and cannot be exposed publicly without explicit AllowSecurityDefiner opt-in", fn.Name)
	}

	if opts.AccessRule != nil && *opts.AccessRule != "" {
		if err := app.validateRPCAccessRule(*opts.AccessRule); err != nil {
			return nil, fmt.Errorf("invalid access rule: %w", err)
		}
	}

	if err := app.initRPCFunctionsTable(); err != nil {
		return nil, err
	}

	now := time.Now().UnixMicro()

	err = app.RunInTransaction(func(txApp App) error {
		// Upsert into _rpc_functions
		var exists int
		_ = txApp.DB().Select("(1)").
			From(DefaultRPCFunctionsTable).
			Where(dbx.HashExp{"name": fn.Name}).
			Row(&exists)

		if exists > 0 {
			_, err := txApp.DB().Update(DefaultRPCFunctionsTable, dbx.Params{
				"schema":      fn.Schema,
				"access_rule": opts.AccessRule,
				"updated":     now,
			}, dbx.HashExp{"name": fn.Name}).Execute()
			return err
		}

		_, err := txApp.DB().Insert(DefaultRPCFunctionsTable, dbx.Params{
			"name":        fn.Name,
			"schema":      fn.Schema,
			"access_rule": opts.AccessRule,
			"created":     now,
			"updated":     now,
		}).Execute()
		return err
	})

	if err != nil {
		return nil, fmt.Errorf("failed to expose RPC function %q: %w", fn.Name, err)
	}

	fn.IsExposed = true
	fn.AccessRule = opts.AccessRule
	return fn, nil
}

// UnexposeRPCFunction revokes API exposure for a function.
func (app *BaseApp) UnexposeRPCFunction(name string) error {
	if err := app.initRPCFunctionsTable(); err != nil {
		return err
	}

	_, err := app.DB().Delete(DefaultRPCFunctionsTable, dbx.HashExp{"name": name}).Execute()
	return err
}

// ExecuteRPC executes an exposed PostgreSQL function with parameter binding and authorization.
func (app *BaseApp) ExecuteRPC(name string, args map[string]any, authRecord *Record, hasSuperuserAuth bool) (any, error) {
	if DangerousBuiltinFunctions[strings.ToLower(name)] {
		return nil, fmt.Errorf("security violation: execution of blacklisted function %q is strictly blocked", name)
	}

	fn, err := app.IntrospectRPCFunction(name)
	if err != nil {
		return nil, err
	}

	if !fn.IsExposed {
		return nil, fmt.Errorf("function %q is not exposed for RPC execution", name)
	}

	// 1. Authorization evaluation
	if !hasSuperuserAuth {
		if fn.AccessRule == nil {
			return nil, errors.New("unauthorized: function requires superuser privileges")
		}
		if *fn.AccessRule != "" {
			// Requires authentication
			if authRecord == nil {
				return nil, errors.New("unauthorized: authentication required to execute this function")
			}

			if !authRecord.IsSuperuser() {
				allowed, err := app.matchRPCAccessRule(*fn.AccessRule, newRPCRuleRequestInfo(args, authRecord))
				if err != nil {
					return nil, fmt.Errorf("%w: %w", ErrRPCAccessDenied, err)
				}
				if !allowed {
					return nil, ErrRPCAccessDenied
				}
			}
		}
	}

	// 2. Build parameterized query
	params := dbx.Params{}
	callArgs := make([]string, len(fn.Parameters))

	for i, p := range fn.Parameters {
		val, exists := args[p.Name]
		if !exists {
			return nil, fmt.Errorf("missing argument %q for function %q", p.Name, name)
		}
		placeholder := fmt.Sprintf("arg_%d", i)
		params[placeholder] = val
		callArgs[i] = "{:" + placeholder + "}"
	}

	var querySQL string
	if fn.ReturnsSet {
		querySQL = fmt.Sprintf("SELECT * FROM %q.%q(%s)", fn.Schema, fn.Name, strings.Join(callArgs, ", "))
		var rawRows []dbx.NullStringMap
		err = app.DB().NewQuery(querySQL).Bind(params).All(&rawRows)
		if err != nil {
			return nil, fmt.Errorf("function execution failed: %w", err)
		}
		rows := make([]map[string]any, len(rawRows))
		for i, r := range rawRows {
			m := make(map[string]any, len(r))
			for k, v := range r {
				if v.Valid {
					m[k] = v.String
				} else {
					m[k] = nil
				}
			}
			rows[i] = m
		}
		return rows, nil
	}

	// Scalar or composite single row
	querySQL = fmt.Sprintf("SELECT %q.%q(%s) AS result", fn.Schema, fn.Name, strings.Join(callArgs, ", "))
	var result any
	err = app.DB().NewQuery(querySQL).Bind(params).Row(&result)
	if err != nil {
		return nil, fmt.Errorf("function execution failed: %w", err)
	}

	return result, nil
}
