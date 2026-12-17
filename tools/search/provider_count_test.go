package search

import (
	"strings"
	"testing"

	"ganigeorgiev.com/pocketbase/dbx"
)

// the total count expression must be COUNT(*) only when the caller declares the
// count column unique AND the built query is join-free (each base row counted once);
// otherwise it must stay COUNT(DISTINCT ...) so joined rows are never over-counted
func TestProviderCountExpression(t *testing.T) {
	scenarios := []struct {
		name        string
		unique      bool
		joinOn      string
		filter      []FilterData
		expectExpr  string
		expectTotal int
	}{
		{"undeclared keeps DISTINCT", false, "", nil, "COUNT(DISTINCT [[test.id]])", 2},
		{"declared unique join-free uses COUNT(*)", true, "", nil, "COUNT(*)", 2},
		{"declared unique join-free with filter uses COUNT(*)", true, "", []FilterData{"test1 >= 2"}, "COUNT(*)", 1},
		{"declared unique with a join keeps DISTINCT", true, "t2.id = test.id", nil, "COUNT(DISTINCT [[test.id]])", 2},
		// the join matches two rows for the first record, so COUNT(*) would report 3
		{"declared unique with a duplicating join keeps DISTINCT", true, "t2.test1 >= test.test1", nil, "COUNT(DISTINCT [[test.id]])", 2},
	}

	for _, s := range scenarios {
		t.Run(s.name, func(t *testing.T) {
			testDB, err := createTestDB()
			if err != nil {
				t.Fatal(err)
			}
			defer testDB.Close()

			query := testDB.Select("test.*").From("test")
			if s.joinOn != "" {
				query.LeftJoin("test t2", dbx.NewExp(s.joinOn))
			}

			result, err := NewProvider(&testFieldResolver{}).
				Query(query).
				Filter(s.filter).
				CountUnique(s.unique).
				Exec(&[]testTableStruct{})
			if err != nil {
				t.Fatal(err)
			}

			if result.TotalItems != s.expectTotal {
				t.Fatalf("expected totalItems %d, got %d", s.expectTotal, result.TotalItems)
			}

			if !hasCountQuery(testDB.CalledQueries, s.expectExpr) {
				t.Fatalf("expected a count query with %q, got %v", s.expectExpr, testDB.CalledQueries)
			}
		})
	}
}

// hasCountQuery reports whether one of the executed SQL statements is a
// count statement that contains the expected counting expression.
func hasCountQuery(queries []string, expr string) bool {
	for _, q := range queries {
		if strings.HasPrefix(q, "SELECT "+expr) {
			return true
		}
	}
	return false
}
