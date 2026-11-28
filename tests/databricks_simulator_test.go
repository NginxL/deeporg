package tests_test

import (
	"context"
	_ "embed"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/dosco/graphjin/core/v3"
	"github.com/dosco/graphjin/serv/v3"
	"github.com/dosco/graphjin/tests/v3/hostedemu/databricks"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
)

//go:embed databricks.sql
var databricksSeed string

func TestDatabricksSimulator(t *testing.T) {
	if dbParam != "none" {
		t.Skip("run this standalone warehouse simulator with -db=none")
	}
	simulator, err := databricks.Open(databricksSeed)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, simulator.Close()) })
	previous := http.DefaultTransport
	http.DefaultTransport = simulator
	t.Cleanup(func() { http.DefaultTransport = previous })

	conf := &serv.Config{Serv: serv.Serv{DB: serv.Database{
		Type: "databricks", ConnString: "databricks://simulator.example/simulator?catalog=memory&schema=main",
		Password: "simulator-token",
	}}}
	warehouse, err := serv.NewDB(conf, false, zap.NewNop().Sugar(), nil)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, warehouse.Close()) })

	engine, err := core.NewGraphJin(newConfig(&core.Config{
		DBType: "databricks", DisableAllowList: true,
	}), warehouse)
	require.NoError(t, err)
	defer engine.Close()

	res, err := engine.GraphQL(context.Background(), `query ($floor: Float!, $ids: [Int!]!) {
		accounts(where: {id: {in: $ids}}, order_by: {id: desc}) {
			id name
			orders(where: {amount: {gt: $floor}}, order_by: {amount: desc}, limit: 2) {
				id amount note
			}
		}
	}`, json.RawMessage(`{"floor":10,"ids":[1,2,3]}`), nil)
	require.NoError(t, err)
	require.Empty(t, res.Errors)
	require.Contains(t, res.SQL(), "TO_JSON(NAMED_STRUCT(")
	require.Contains(t, res.SQL(), "WITH `__gj_rows_0` AS")
	require.JSONEq(t, `{"accounts":[
		{"id":3,"name":"No Orders","orders":[]},
		{"id":2,"name":"Grace Corp","orders":[{"id":3,"amount":20,"note":"priority"}]},
		{"id":1,"name":"Ada Labs","orders":[{"id":2,"amount":30,"note":"priority"},{"id":1,"amount":12.50,"note":null}]}
	]}`, string(res.Data))

	res, err = engine.GraphQL(context.Background(), `{
		accounts(order_by: {id: asc}) {
			id orders { sum_amount count_amount }
		}
	}`, nil, nil)
	require.NoError(t, err)
	require.Empty(t, res.Errors)
	require.JSONEq(t, `{"accounts":[
		{"id":1,"orders":[{"sum_amount":42.50,"count_amount":2}]},
		{"id":2,"orders":[{"sum_amount":25,"count_amount":2}]},
		{"id":3,"orders":[{"sum_amount":null,"count_amount":0}]}
	]}`, string(res.Data))

	res, err = engine.GraphQL(context.Background(), `{
		orders(distinct: [account_id], order_by: {revenue: desc}, limit: 2) {
			account_id revenue: sum(expr: {cast: {expr: {col: amount}, as: "double precision"}})
			rounded: sum(expr: {cast: {expr: {col: amount}, as: "numeric"}})
		}
	}`, nil, nil)
	require.NoError(t, err)
	require.Empty(t, res.Errors)
	require.JSONEq(t, `{"orders":[{"account_id":1,"revenue":42.5,"rounded":43},{"account_id":2,"revenue":25,"rounded":25}]}`, string(res.Data))

	res, err = engine.GraphQL(context.Background(), `query ($amounts: [Float!]!, $take: Int!, $skip: Int!) {
		ledger_entries(where: {amount: {in: $amounts}}, order_by: {id: asc}, limit: $take, offset: $skip) { id }
	}`, json.RawMessage(`{"amounts":[9007199254740992.01],"take":2,"skip":0}`), nil)
	require.NoError(t, err)
	require.Empty(t, res.Errors)
	require.JSONEq(t, `{"ledger_entries":[{"id":2}]}`, string(res.Data))
	require.Contains(t, res.SQL(), "'ARRAY<DECIMAL(18,2)>'")
	require.Contains(t, res.SQL(), "LIMIT CAST(:p2 AS INT) OFFSET CAST(:p3 AS INT)")

	res, err = engine.GraphQL(context.Background(), `{
		orders(where: {id: {eq: {col: "accounts.id"}}}) { id }
	}`, nil, nil)
	require.NoError(t, err)
	require.Empty(t, res.Errors)
	require.Contains(t, res.SQL(), "SELECT ANY_VALUE(")
	require.JSONEq(t, `{"orders":[{"id":1}]}`, string(res.Data))
}
