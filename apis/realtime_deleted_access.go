package apis

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/AbdullahZaher/ruxbase/core"
	"github.com/AbdullahZaher/ruxbase/tools/search"
	"github.com/AbdullahZaher/ruxbase/tools/subscriptions"
)

// A deleted record is judged from its captured row. The related records that a
// rule reads may have been removed or unset by the same delete, so such parts of
// a rule can't be decided afterwards. The rule is therefore bounded: what is
// allowed whatever they were (lower) and what could have been allowed (upper).
// Only a record between the two is unverifiable.

// ruxbase: realtimeReads runs the client-specific reads of a delete on the
// committed state: the deleting transaction may be half way through a cascade.
// nil reads with the app of the broadcast.
type realtimeReads func(read func(app core.App))

func (r realtimeReads) on(app core.App, read func(app core.App)) {
	if r == nil {
		read(app)
		return
	}
	r(read)
}

// realtimeModifiedKey marks the captured row of a record that was changed by the
// deleting transaction before it was removed (see the capture trigger). It can't
// collide with a column, field names are alphanumeric.
const realtimeModifiedKey = core.RealtimeModifiedKey

const (
	realtimeRuleNever  = "1 = 0"
	realtimeRuleAlways = "1 = 1"
)

var (
	realtimeRuleString     = regexp.MustCompile(`(?s)'(?:\\.|[^'\\])*'|"(?:\\.|[^"\\])*"`)
	realtimeRuleIdentifier = regexp.MustCompile(`[@_#A-Za-z][@_#A-Za-z0-9.:]*`)
)

// realtimeDeletedRuleBounds returns the lower and upper bound of the rule. They
// are the rule itself when it reads only the record and the request.
func realtimeDeletedRuleBounds(collection *core.Collection, auth *core.Record, rule string) (string, string) {
	if realtimeHasRuleComment(rule) {
		return realtimeRuleNever, realtimeRuleAlways
	}
	rule = strings.TrimSpace(rule)
	if !realtimeReadsRelated(collection, auth, rule) {
		return rule, rule
	}

	// "&&" binds tighter than "||", as in the built expression
	for _, operator := range []string{"||", "&&"} {
		parts := realtimeSplitRule(rule, operator)
		if len(parts) < 2 {
			continue
		}
		lower := make([]string, len(parts))
		upper := make([]string, len(parts))
		for i, part := range parts {
			lower[i], upper[i] = realtimeDeletedRuleBounds(collection, auth, part)
		}
		return strings.Join(lower, " "+operator+" "), strings.Join(upper, " "+operator+" ")
	}

	if strings.HasPrefix(rule, "(") && strings.HasSuffix(rule, ")") {
		lower, upper := realtimeDeletedRuleBounds(collection, auth, rule[1:len(rule)-1])
		return "(" + lower + ")", "(" + upper + ")"
	}

	return realtimeRuleNever, realtimeRuleAlways
}

// realtimeReadsRelated reports whether the expression reads anything besides
// the captured row and the request.
func realtimeReadsRelated(collection *core.Collection, auth *core.Record, expression string) bool {
	if realtimeHasRuleComment(expression) {
		return true
	}
	expression = realtimeRuleString.ReplaceAllString(expression, "''")

	for _, identifier := range realtimeRuleIdentifier.FindAllString(expression, -1) {
		if strings.Contains(identifier, "_via_") || strings.HasPrefix(identifier, "@collection.") {
			return true
		}

		if path, ok := strings.CutPrefix(identifier, "@request.auth."); ok {
			if auth != nil && realtimeAuthPathReadsRelated(auth, path) {
				return true
			}
			continue
		}
		if path, ok := strings.CutPrefix(identifier, "@request.body."); ok {
			if strings.Contains(path, ".") {
				return true
			}
			continue
		}
		if strings.HasPrefix(identifier, "@") {
			continue
		}

		name, _, traversed := strings.Cut(identifier, ".")
		name, _, _ = strings.Cut(name, ":")
		if traversed && realtimeRelationField(collection, name) != nil {
			return true
		}
	}

	return false
}

func realtimeAuthPathReadsRelated(auth *core.Record, path string) bool {
	name, _, traversed := strings.Cut(path, ".")
	name, _, _ = strings.Cut(name, ":")

	field := realtimeRelationField(auth.Collection(), name)
	if field == nil {
		return false
	}

	// a delete unsets the relations to the removed records, so only a single
	// relation that still has a value is known to be unchanged
	return traversed || field.IsMultiple() || auth.GetString(field.Name) == ""
}

func realtimeRelationField(collection *core.Collection, name string) *core.RelationField {
	for _, field := range collection.Fields {
		if relation, ok := field.(*core.RelationField); ok && strings.EqualFold(relation.Name, name) {
			return relation
		}
	}
	return nil
}

// realtimeHasRuleComment reports whether the expression has a "//" comment
// outside of the strings. The parser doesn't treat comments inside of groups
// alike, so such an expression is neither split nor classified.
func realtimeHasRuleComment(expression string) bool {
	return strings.Contains(realtimeRuleString.ReplaceAllString(expression, "''"), "//")
}

// realtimeSplitRule splits the rule on the operator outside of the strings and
// the parentheses.
func realtimeSplitRule(rule, operator string) []string {
	var quote byte
	depth, start := 0, 0
	parts := []string{}

	for i := 0; i < len(rule); i++ {
		c := rule[i]
		if quote != 0 {
			switch c {
			case '\\':
				i++
			case quote:
				quote = 0
			}
			continue
		}
		switch {
		case c == '\'' || c == '"':
			quote = c
		case c == '(':
			depth++
		case c == ')':
			depth--
		case depth == 0 && strings.HasPrefix(rule[i:], operator):
			parts = append(parts, strings.TrimSpace(rule[start:i]))
			start = i + len(operator)
			i = start - 1
		}
	}

	return append(parts, strings.TrimSpace(rule[start:]))
}

// realtimeCheckDeletedAccess checks the API rule and the client filter for the
// captured row of a deleted record. errRealtimeSnapshotIncomplete is returned
// when the access can't be established: the client has to resynchronize.
func realtimeCheckDeletedAccess(
	app core.App,
	record *core.Record,
	snapshot string,
	requestInfo *core.RequestInfo,
	accessRule *string,
) (bool, error) {
	modified, err := realtimeSnapshotModified(snapshot)
	if err != nil {
		return false, err
	}

	collection := record.Collection()

	if !requestInfo.HasSuperuserAuth() {
		// ruxbase: the same tenant boundary as for the live reads
		if collection.IsTenantScoped() {
			tenant, err := core.CheckRequestTenantId(app, requestInfo)
			if err != nil {
				return false, err
			}
			recordTenant := record.GetString(core.TenantIdField)
			// an emptied tenant may have been the one of the request
			emptied := modified && recordTenant == ""
			if tenant == "" || (recordTenant != tenant && !emptied) {
				return false, nil
			}
		}

		if accessRule == nil {
			return false, nil
		}

		// the changed columns of the captured row can't be trusted
		if modified && (*accessRule != "" || collection.Fields.GetByName(core.TenantIdField) != nil) {
			return false, errRealtimeSnapshotIncomplete
		}

		if *accessRule != "" {
			// a column missing from the snapshot would be judged as null
			if ok, err := realtimeSnapshotHasColumns(app, collection, snapshot, *accessRule); err != nil || !ok {
				return false, errors.Join(errRealtimeSnapshotIncomplete, err)
			}

			lower, upper := realtimeDeletedRuleBounds(collection, requestInfo.Auth, *accessRule)

			allowed, err := realtimeSnapshotMatches(app, record, snapshot, requestInfo, lower, true)
			if err == nil && !allowed && upper != lower {
				var possible bool
				possible, err = realtimeSnapshotMatches(app, record, snapshot, requestInfo, upper, true)
				if err == nil && possible {
					return false, errRealtimeSnapshotIncomplete
				}
			}
			if err != nil {
				if realtimeClientValueRuleError(app, accessRule, err) {
					return false, nil // ruxbase
				}
				return false, err
			}
			if !allowed {
				return false, nil
			}
		}
	}

	return realtimeDeletedMatchesFilter(app, record, snapshot, requestInfo, modified)
}

// realtimeDeletedMatchesFilter checks the client filter of an authorized delete.
// A mismatch that can't be relied on asks for a resynchronization, otherwise the
// client would keep the deleted record.
func realtimeDeletedMatchesFilter(app core.App, record *core.Record, snapshot string, requestInfo *core.RequestInfo, modified bool) (bool, error) {
	filter := requestInfo.Query[search.FilterQueryParam]
	if filter == "" {
		return true, nil
	}

	if ok, err := realtimeSnapshotHasColumns(app, record.Collection(), snapshot, filter); err != nil || !ok {
		return false, errors.Join(errRealtimeSnapshotIncomplete, err)
	}

	ok, err := realtimeSnapshotMatchesFilter(app, record, snapshot, requestInfo)
	if err == nil && !ok && (modified || realtimeReadsRelated(record.Collection(), requestInfo.Auth, filter)) {
		return false, errRealtimeSnapshotIncomplete
	}

	return ok, err
}

func realtimeSnapshotModified(snapshot string) (bool, error) {
	if !strings.Contains(snapshot, realtimeModifiedKey) {
		return false, nil
	}
	var columns map[string]any
	if err := json.Unmarshal([]byte(snapshot), &columns); err != nil {
		return false, errors.Join(errRealtimeSnapshotIncomplete, err)
	}
	_, ok := columns[realtimeModifiedKey]
	return ok, nil
}

// realtimeDeleteResync returns the message that asks the client to reload the
// collection.
func realtimeDeleteResync(collection *core.Collection, order *realtimeJournalKey) subscriptions.Message {
	payload, _ := json.Marshal(map[string]string{
		"code":       "delete_unverifiable",
		"message":    "Unable to verify authorization for a deleted event; full collection resync required.",
		"collection": collection.Name,
	})
	// no id: it must not move the resume position of the client
	msg := subscriptions.Message{Name: "PB_RESYNC_REQUIRED", Data: payload}
	if order != nil {
		msg.Order = order
	}
	return msg
}

// realtimeResyncSent reports whether the subscription was already asked to reload
// the collection for this deleting transaction, and remembers it otherwise. It is
// called when the message is queued, not when it is prepared. It is kept per
// subscription: a held message is dropped when its subscription is removed.
func realtimeResyncSent(client subscriptions.Client, collectionId, sub, transaction string) bool {
	if transaction == "" {
		return false
	}
	key := "pbDeleteResync:" + collectionId
	sent, _ := client.Get(key).(realtimeSentResyncs)
	if sent.transaction != transaction {
		sent = realtimeSentResyncs{transaction: transaction} // bounded: only the last one is kept
	}
	if slices.Contains(sent.subs, sub) {
		return true
	}
	sent.subs = append(slices.Clone(sent.subs), sub)
	client.Set(key, sent)
	return false
}

// realtimeSentResyncs are the subscriptions that were asked to reload a
// collection for its last deleting transaction.
type realtimeSentResyncs struct {
	transaction string
	subs        []string
}

// realtimeJournalTransaction identifies the transaction of a journal row.
func realtimeJournalTransaction(order *realtimeJournalKey) string {
	if order == nil {
		return ""
	}
	return fmt.Sprint(order.Xid)
}

// realtimeReplicationTransaction identifies the source transaction of a
// replication event, its id starts with the commit position.
func realtimeReplicationTransaction(eventId string) string {
	position, _, ok := strings.Cut(eventId, "_")
	if !ok {
		return ""
	}
	return "lsn:" + position
}

// realtimeChangedDeleteAccessCheck is the check of the origin instance for a row
// that the deleting transaction changed before removing it. current judges the
// committed row. The sent content is the changed one, so it has to pass too,
// which can be established only for rules over the record and the request.
func realtimeChangedDeleteAccessCheck(app core.App, snapshot string, current realtimeAccessCheck) realtimeAccessCheck {
	return func(record *core.Record, requestInfo *core.RequestInfo, rule *string) (bool, error) {
		allowed, err := current(record, requestInfo, rule)
		if err != nil || !allowed || realtimeAllowsAnyContent(record, requestInfo, rule) {
			return allowed, err
		}

		collection := record.Collection()
		if !requestInfo.HasSuperuserAuth() && rule != nil {
			if lower, upper := realtimeDeletedRuleBounds(collection, requestInfo.Auth, *rule); lower != upper {
				return false, errRealtimeSnapshotIncomplete
			}
		}
		if realtimeReadsRelated(collection, requestInfo.Auth, requestInfo.Query[search.FilterQueryParam]) {
			return false, errRealtimeSnapshotIncomplete
		}

		// the subscriber could read the record: an excluded change can't be sent,
		// but it has to be told that the record is gone
		allowed, err = realtimeCheckRecordSnapshotAccess(app, record, snapshot, requestInfo, rule)
		if err == nil && !allowed {
			return false, errRealtimeSnapshotIncomplete
		}
		return allowed, err
	}
}

// realtimeSnapshotTenant returns the tenant column of the captured row, if any.
func realtimeSnapshotTenant(snapshot string) string {
	var columns map[string]any
	if json.Unmarshal([]byte(snapshot), &columns) != nil {
		return ""
	}
	tenant, _ := columns[core.TenantIdField].(string)
	return tenant
}
