package apis_test

import (
	"testing"

	"github.com/AbdullahZaher/ruxbase/apis"
	"github.com/AbdullahZaher/ruxbase/core"
)

func TestRealtimeDeletedRuleBounds(t *testing.T) {
	collection := core.NewBaseCollection("bounds")
	collection.Fields.Add(
		&core.TextField{Name: "owner"},
		&core.JSONField{Name: "data"},
		&core.RelationField{Name: "project", CollectionId: "x", MaxSelect: 1},
	)
	auth := core.NewRecord(core.NewAuthCollection("bounds_users"))

	const never, always = "1 = 0", "1 = 1"
	for _, s := range []struct{ rule, lower, upper string }{
		{"owner = @request.auth.id", "owner = @request.auth.id", "owner = @request.auth.id"},
		{"data.a.b = 'project.x || @collection.y'", "data.a.b = 'project.x || @collection.y'", "data.a.b = 'project.x || @collection.y'"},
		{"project = '' && owner != ''", "project = '' && owner != ''", "project = '' && owner != ''"},
		{"project.open = true", never, always},
		{"Project.open = true", never, always},
		{"a_via_b.id = ''", never, always},
		{"@collection.x.id != ''", never, always},
		{"owner = 'a' || project.open = true", "owner = 'a' || " + never, "owner = 'a' || " + always},
		{"owner = 'a' && project.open = true", "owner = 'a' && " + never, "owner = 'a' && " + always},
		{
			"owner != '' && (project.open = true || owner = \"||)\")",
			"owner != '' && (" + never + " || owner = \"||)\")",
			"owner != '' && (" + always + " || owner = \"||)\")",
		},
		{"owner = 'x' // comment\n", never, always},
		{"owner = 'http://x'", "owner = 'http://x'", "owner = 'http://x'"},
		{
			"project.a = 1 && owner = 'x' || owner = 'y'",
			never + " && owner = 'x' || owner = 'y'",
			always + " && owner = 'x' || owner = 'y'",
		},
	} {
		lower, upper := apis.RealtimeDeletedRuleBounds(collection, auth, s.rule)
		if lower != s.lower || upper != s.upper {
			t.Errorf("%q:\n lower %q\n want  %q\n upper %q\n want  %q", s.rule, lower, s.lower, upper, s.upper)
		}
	}
}
