package tests_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"testing"

	"github.com/dosco/graphjin/core/v3"
	"github.com/dosco/graphjin/tests/v3/redshiftemu"
	"github.com/stretchr/testify/require"
)

func TestRedshiftNativeSimulator(t *testing.T) {
	if dbParam != "none" && dbType != "redshift" {
		t.Skip("redshift-only simulator")
	}
	warehouse := sql.OpenDB(redshiftemu.NewConnector(redshiftemu.Config{
		Backend: redshiftemu.BackendDuckDB, Fallback: redshiftemu.FallbackStrict,
	}))
	t.Cleanup(func() { require.NoError(t, warehouse.Close()) })
	engine, err := core.NewGraphJin(newConfig(&core.Config{
		DBType: "redshift", DisableAllowList: true,
		Tables: []core.Table{
			{Name: "organizations", Schema: "public", Columns: []core.Column{{Name: "id", Primary: true}}},
			{Name: "users", Schema: "public", Columns: []core.Column{{Name: "id", Primary: true}, {Name: "org_id", ForeignKey: "organizations.id"}}},
			{Name: "events", Schema: "public", Columns: []core.Column{{Name: "user_id", ForeignKey: "users.id"}}},
		},
	}), warehouse)
	require.NoError(t, err)
	defer engine.Close()

	res, err := engine.GraphQL(context.Background(), `query ($ids: [Int!]!) {
		users(where: {id: {in: $ids}}, order_by: {id: desc}, limit: 2) {
			id email phone
			events @object { sum_amount count_amount }
		}
	}`, json.RawMessage(`{"ids":[1,2]}`), nil)
	require.NoError(t, err)
	require.Empty(t, res.Errors)
	require.Contains(t, res.SQL(), "JSON_SERIALIZE(OBJECT(")
	require.Contains(t, res.SQL(), `WITH "__gj_rows_0" AS`)
	require.Contains(t, res.SQL(), `CROSS JOIN (SELECT DISTINCT "id" FROM "__gj_rows_0") AS "users_0"`)
	require.Contains(t, res.SQL(), "WITHIN GROUP")
	require.JSONEq(t, `{"users":[
		{"id":2,"email":"grace@example.com","phone":null,"events":{"sum_amount":null,"count_amount":0}},
		{"id":1,"email":"ada@example.com","phone":null,"events":{"sum_amount":12.5,"count_amount":1}}
	]}`, string(res.Data))

	_, err = warehouse.Exec(`INSERT INTO events (id, user_id, amount) VALUES (2, 1, 50), (3, 1, 35), (4, 2, 40), (5, 2, 20)`)
	require.NoError(t, err)
	_, err = warehouse.Exec(`INSERT INTO organizations (id, name) VALUES (2, 'Other Lab'), (3, 'Empty Lab')`)
	require.NoError(t, err)
	_, err = warehouse.Exec(`UPDATE users SET org_id = 2 WHERE id = 2`)
	require.NoError(t, err)
	res, err = engine.GraphQL(context.Background(), `query ($take: Int!, $skip: Int!) {
		organizations(order_by: {id: asc}) {
			id
			page: events(order_by: {amount: desc}, limit: $take, offset: $skip) @through(table: "users") { id amount }
		}
	}`, json.RawMessage(`{"take":1,"skip":1}`), nil)
	require.NoError(t, err)
	require.Empty(t, res.Errors)
	require.JSONEq(t, `{"organizations":[{"id":1,"page":[{"id":3,"amount":35}]},{"id":2,"page":[{"id":5,"amount":20}]},{"id":3,"page":[]}]}`, string(res.Data))

	res, err = engine.GraphQL(context.Background(), `{
		organizations(order_by: {id: asc}) {
			id
			users @object {
				id
				events(where: {amount: {lt: 40}}, order_by: {amount: desc}) @object { id amount }
			}
		}
		events { rounded: sum(expr: {cast: {expr: {col: amount}, as: "numeric"}}) }
	}`, nil, nil)
	require.NoError(t, err)
	require.Empty(t, res.Errors)
	require.Contains(t, res.SQL(), `AS DECIMAL(18,0))`)
	require.JSONEq(t, `{"organizations":[
		{"id":1,"users":{"id":1,"events":{"id":3,"amount":35}}},
		{"id":2,"users":{"id":2,"events":{"id":5,"amount":20}}},
		{"id":3,"users":null}
	],"events":[{"rounded":158}]}`, string(res.Data))

	res, err = engine.GraphQL(context.Background(), `query ($amounts: [Float!]!) {
		events(where: {amount: {in: $amounts}}, order_by: {id: asc}) { id amount }
	}`, json.RawMessage(`{"amounts":[12.50]}`), nil)
	require.NoError(t, err)
	require.Empty(t, res.Errors)
	require.Contains(t, res.SQL(), `CAST(item AS decimal(10,2))`)
	require.JSONEq(t, `{"events":[{"id":1,"amount":12.50}]}`, string(res.Data))

	res, err = engine.GraphQL(context.Background(), `{
		events(where: {id: {eq: {col: "organizations.id"}}}) { id }
		total: events { sum(expr: {col: "organizations.id"}) }
	}`, nil, nil)
	require.NoError(t, err)
	require.Empty(t, res.Errors)
	require.Contains(t, res.SQL(), `JOIN "public"."organizations" AS "__gj_lookup_1"`)
	require.JSONEq(t, `{"events":[{"id":1}],"total":[{"sum":7}]}`, string(res.Data))

	_, err = warehouse.Exec(`UPDATE events SET occurred_at = CURRENT_TIMESTAMP WHERE id = 1`)
	require.NoError(t, err)
	partitioned, err := core.NewGraphJin(newConfig(&core.Config{
		DBType: "redshift", DisableAllowList: true,
		Tables: []core.Table{{Name: "events", Schema: "public", Partition: &core.PartitionConfig{
			Column: "occurred_at", DefaultRangeDays: 30,
		}}},
	}), warehouse)
	require.NoError(t, err)
	defer partitioned.Close()

	res, err = partitioned.GraphQL(context.Background(), `{ events { id } }`, nil, nil)
	require.NoError(t, err)
	require.Empty(t, res.Errors)
	require.Contains(t, res.SQL(), "DATEADD(day, -30, GETDATE())")
	require.JSONEq(t, `{"events":[{"id":1}]}`, string(res.Data))
}
