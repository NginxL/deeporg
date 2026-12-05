package qcode_test

import (
	"testing"

	"github.com/dosco/graphjin/core/v3/internal/qcode"
)

// LimitSet separates a limit the query asked for from the default page size,
// so a deliberate top-N is not reported as a truncated page.
func TestPagingLimitSetOnlyForQueryLimits(t *testing.T) {
	qc, _ := qcode.NewCompiler(dbs, qcode.Config{DefaultLimit: 20})
	if err := qc.AddRole("user", "public", "products", qcode.TRConfig{
		Query: qcode.QueryConfig{Columns: []string{"id", "price"}},
	}); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		query string
		limit int32
		set   bool
	}{
		{`query { products { id } }`, 20, false},
		{`query { products(limit: 1, order_by: { price: desc }) { id } }`, 1, true},
		{`query { products(first: 3, order_by: { price: asc }) { id } }`, 3, true},
	} {
		q, err := qc.Compile([]byte(tc.query), nil, "user", "")
		if err != nil {
			t.Fatalf("compile %q: %v", tc.query, err)
		}
		p := q.Selects[0].Paging
		if p.Limit != tc.limit || p.LimitSet != tc.set {
			t.Fatalf("%s: limit=%d set=%v, want %d %v", tc.query, p.Limit, p.LimitSet, tc.limit, tc.set)
		}
	}
}
