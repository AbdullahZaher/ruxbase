package apis

import (
	"testing"

	"github.com/AbdullahZaher/ruxbase/core"
)

func TestCanCheckAuthManageAccess(t *testing.T) {
	baseCol := core.NewBaseCollection("base_manage_test")
	authCol := core.NewAuthCollection("auth_manage_test")
	empty := ""
	rule := "id != ''"
	authRec := core.NewRecord(authCol)
	riAuth := &core.RequestInfo{Auth: authRec}
	riGuest := &core.RequestInfo{}

	if canCheckAuthManageAccess(riAuth, baseCol) {
		t.Fatal("base collection must not check auth ManageRule")
	}
	authCol.ManageRule = nil
	if canCheckAuthManageAccess(riAuth, authCol) {
		t.Fatal("nil ManageRule must not check auth ManageRule")
	}
	authCol.ManageRule = &empty
	if canCheckAuthManageAccess(riAuth, authCol) {
		t.Fatal("empty ManageRule must not check auth ManageRule")
	}
	authCol.ManageRule = &rule
	if canCheckAuthManageAccess(riGuest, authCol) {
		t.Fatal("guest request must not check auth ManageRule")
	}
	if !canCheckAuthManageAccess(riAuth, authCol) {
		t.Fatal("authenticated request to auth collection with non-empty ManageRule must check ManageRule")
	}
}
