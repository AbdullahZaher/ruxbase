package apis

import (
	"strconv"
	"strings"

	"ganigeorgiev.com/pocketbase/dbx"
	"github.com/AbdullahZaher/ruxbase/core"
	"github.com/AbdullahZaher/ruxbase/tools/subscriptions"
)

// realtimeReplayTenantScope restricts a replay to the journal rows that live
// delivery could send to the client: rows without a tenant, and rows of the
// tenants the client can receive. Without it, another tenant's deleted records
// or write volume would force this client to resynchronize.
//
// Rows without a snapshot cannot be attributed to a tenant and are kept. A
// record moved to another tenant is not announced to the old one, as in live
// delivery, but its earlier rows of the old tenant are still considered.
func realtimeReplayTenantScope(app core.App, client subscriptions.Client) (dbx.Expression, error) {
	auth, _ := client.Get(RealtimeClientAuthKey).(*core.Record)
	if auth != nil && auth.IsSuperuser() {
		return dbx.NewExp("TRUE"), nil
	}

	var tenants []string
	if auth != nil {
		if bound, _ := client.Get(RealtimeClientTenantKey).(string); bound != "" {
			tenants = []string{bound}
		} else if err := app.ConcurrentDB().NewQuery(`
			SELECT m.tenant_id FROM public._tenant_memberships m
			JOIN public._tenants t ON t.id = m.tenant_id
			WHERE m.user_id = {:user} AND m.status = 'active' AND t.status = 'active'
		`).Bind(dbx.Params{"user": auth.Id}).Column(&tenants); err != nil && !realtimeMissingRelation(err) {
			// without the tenant tables nobody has a membership, as in live delivery
			return nil, err
		}
	}

	params := dbx.Params{}
	allowed := []string{"''"}
	for i, tenant := range tenants {
		name := "replayTenant" + strconv.Itoa(i)
		params[name] = tenant
		allowed = append(allowed, "{:"+name+"}")
	}

	// only rows with a single string value are filtered; rows with other value
	// types (such as a multi valued field) are kept and authorized one by one
	value := "[[snapshot]]->'" + core.TenantIdField + "'"
	return dbx.NewExp(
		"(jsonb_typeof("+value+") IS DISTINCT FROM 'string' OR [[snapshot]]->>'"+core.TenantIdField+"' IN ("+strings.Join(allowed, ", ")+"))",
		params,
	), nil
}
