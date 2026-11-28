package psql_test

import (
	"strings"
	"testing"

	"github.com/dosco/graphjin/core/v3/internal/psql"
	"github.com/dosco/graphjin/core/v3/internal/qcode"
	"github.com/dosco/graphjin/core/v3/internal/sdata"
)

func TestNativeWarehouseReads(t *testing.T) {
	for _, tc := range []struct {
		server    string
		version   int
		fragments []string
	}{
		{"redshift", 1, []string{`JSON_SERIALIZE(OBJECT(`, `LISTAGG(`, `WITHIN GROUP (ORDER BY`, `"orders"."amount"`, `$1`}},
		{"databricks", 0, []string{"TO_JSON(NAMED_STRUCT(", "COLLECT_LIST(", "TRANSFORM(ARRAY_SORT(", "`orders`.`amount`", ":p1"}},
	} {
		t.Run(tc.server, func(t *testing.T) {
			cols := []sdata.DBColumn{
				{Schema: "analytics", Table: "accounts", Name: "id", Type: "bigint", PrimaryKey: true},
				{Schema: "analytics", Table: "orders", Name: "id", Type: "bigint", PrimaryKey: true},
				{Schema: "analytics", Table: "orders", Name: "amount", Type: "decimal(12,2)"},
				{Schema: "analytics", Table: "orders", Name: "account_id", Type: "bigint", FKeySchema: "analytics", FKeyTable: "accounts", FKeyCol: "id"},
			}
			di := sdata.NewDBInfo(tc.server, tc.version, "analytics", "warehouse", cols, nil, nil)
			schema, err := sdata.NewDBSchema(di, nil)
			if err != nil {
				t.Fatal(err)
			}
			front, err := qcode.NewCompiler(schema, qcode.Config{DBSchema: schema.DBSchema()})
			if err != nil {
				t.Fatal(err)
			}
			pc := psql.NewCompiler(psql.Config{DBType: tc.server, DBVersion: tc.version})
			req, err := front.Compile([]byte(`query ($floor: Float!) {
				accounts(order_by: {id: asc}, limit: 2) {
					id
					orders(where: {amount: {gt: $floor}}) { sum_amount }
				}
			}`), nil, "user", "")
			if err != nil {
				t.Fatal(err)
			}
			md, raw, err := pc.CompileEx(req)
			if err != nil {
				t.Fatal(err)
			}
			sql := string(raw)
			t.Log(sql)
			for _, want := range append(tc.fragments, "ROW_NUMBER() OVER ( ORDER BY", "sum_amount", "account_id", "LIMIT 2") {
				if !strings.Contains(sql, want) {
					t.Fatalf("missing %q in %s", want, sql)
				}
			}
			if params := md.Params(); len(params) != 1 || params[0].Name != "floor" {
				t.Fatalf("params = %+v", params)
			}
			if strings.Contains(sql, "OBJECT_CONSTRUCT") {
				t.Fatalf("Snowflake-only SQL leaked: %s", sql)
			}
			ranking, err := front.Compile([]byte(`{
				orders(distinct: [account_id], order_by: {revenue: desc}, limit: 3) {
					account_id revenue: sum_amount
				}
			}`), nil, "user", "")
			if err != nil {
				t.Fatal(err)
			}
			_, raw, err = pc.CompileEx(ranking)
			if err != nil || !strings.Contains(strings.ToLower(string(raw)), "row_number() over ( order by sum(") {
				t.Fatalf("ordered aggregate SQL = %s, error = %v", raw, err)
			}
			req.Type = qcode.QTMutation
			if _, _, err := pc.CompileEx(req); err == nil || !strings.Contains(err.Error(), "read-only queries") {
				t.Fatalf("mutation error = %v", err)
			}
		})
	}
}
