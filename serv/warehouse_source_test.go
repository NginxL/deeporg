package serv

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/dosco/graphjin/core/v3"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type warehouseHTTPTransport func(*http.Request) (*http.Response, error)

func (f warehouseHTTPTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func TestDatabricksSourceExecutesCompiledQueries(t *testing.T) {
	servConf := &Config{Serv: Serv{DB: Database{
		ConnString: "databricks://warehouse.example/abc123?catalog=main&schema=analytics",
		Password:   "test-token",
	}}}
	dbConfig, err := initDBDriver(servConf, false, false, nil)
	require.NoError(t, err)
	require.Equal(t, "databricks", servConf.DBType)
	connector := dbConfig.connector.(*databricksConnector)
	connector.client.Transport = warehouseHTTPTransport(func(req *http.Request) (*http.Response, error) {
		assert.Equal(t, "Bearer test-token", req.Header.Get("Authorization"))
		if req.Method == http.MethodGet {
			switch req.URL.Path {
			case databricksStatements + "/discover/result/chunks/1":
				return warehouseResponse(`{"data_array":[["analytics","orders","amount","decimal(12,2)","false","false","false","false","false","","",""]]}`)
			case databricksStatements + "/graphql":
				return warehouseResponse(databricksTestResult("graphql", 1, `[["{\"orders\":[{\"sum_amount\":42.5}]}"]]`, ""))
			default:
				return nil, fmt.Errorf("unexpected statement path: %s", req.URL.Path)
			}
		}

		var q struct {
			Statement string                `json:"statement"`
			Warehouse string                `json:"warehouse_id"`
			Schema    string                `json:"schema"`
			Catalog   string                `json:"catalog"`
			Params    []databricksParameter `json:"parameters"`
		}
		if err := json.NewDecoder(req.Body).Decode(&q); err != nil {
			return nil, err
		}
		assert.Equal(t, "abc123", q.Warehouse)
		assert.Equal(t, "main", q.Catalog)
		assert.Equal(t, "analytics", q.Schema)

		switch {
		case q.Statement == "SELECT 1":
			return warehouseResponse(databricksTestResult("ping", 1, `[["1"]]`, ""))
		case strings.Contains(q.Statement, "current_schema()"):
			return warehouseResponse(databricksTestResult("info", 3, `[["0","analytics","main"]]`, ""))
		case strings.Contains(q.Statement, "information_schema.columns"):
			return warehouseResponse(databricksTestResult("discover", 12,
				`[["analytics","orders","id","bigint","true","true","true","false","false","","",""]]`, `,"next_chunk_index":1`))
		case strings.Contains(q.Statement, "TO_JSON(NAMED_STRUCT("):
			assert.Contains(t, q.Statement, "sum(")
			assert.Contains(t, q.Statement, ":p1")
			if assert.Len(t, q.Params, 1) {
				assert.Equal(t, "p1", q.Params[0].Name)
				if assert.NotNil(t, q.Params[0].Value) {
					assert.Equal(t, "10", *q.Params[0].Value)
				}
			}
			return warehouseResponse(`{"statement_id":"graphql","status":{"state":"RUNNING"}}`)
		default:
			return nil, fmt.Errorf("unexpected SQL: %s", q.Statement)
		}
	})
	db := sql.OpenDB(connector)
	t.Cleanup(func() { require.NoError(t, db.Close()) })
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	require.NoError(t, db.PingContext(ctx))

	gj, err := core.NewGraphJin(&core.Config{DBType: "databricks", DisableAllowList: true}, db)
	require.NoError(t, err)

	res, err := gj.GraphQL(ctx, `query totals($floor: Float!) {
		orders(where: {amount: {gt: $floor}}) { sum_amount }
	}`, json.RawMessage(`{"floor":10}`), nil)
	require.NoError(t, err)
	require.JSONEq(t, `{"orders":[{"sum_amount":42.5}]}`, string(res.Data))
}

func warehouseResponse(body string) (*http.Response, error) {
	return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body)), Header: make(http.Header)}, nil
}

func databricksTestResult(id string, columns int, rows, extension string) string {
	names := make([]string, columns)
	for i := range names {
		names[i] = fmt.Sprintf(`{"name":"col_%d"}`, i)
	}
	return fmt.Sprintf(`{"statement_id":%q,"status":{"state":"SUCCEEDED"},
		"manifest":{"schema":{"columns":[%s]}},"result":{"data_array":%s%s}}`,
		id, strings.Join(names, ","), rows, extension)
}

func TestRedshiftDriverSelection(t *testing.T) {
	for _, tc := range []struct{ typ, dsn string }{
		{"redshift", "postgres://user:example@redshift.example/database"},
		{"", "redshift://user:example@redshift.example/database"},
	} {
		conf := &Config{Serv: Serv{DB: Database{Type: tc.typ, ConnString: tc.dsn}}}
		driver, err := initDBDriver(conf, false, false, nil)
		require.NoError(t, err)
		require.Equal(t, "redshift", conf.DBType)
		require.Equal(t, "redshift", driver.driverName)
		require.NotNil(t, driver.connector)
	}
}

func TestLiveWarehouseRead(t *testing.T) {
	for _, dbType := range []string{"redshift", "databricks"} {
		t.Run(dbType, func(t *testing.T) {
			prefix := "GJ_LIVE_" + strings.ToUpper(dbType)
			dsn, query := os.Getenv(prefix+"_DSN"), os.Getenv(prefix+"_GRAPHQL")
			if dsn == "" || query == "" {
				t.Skipf("set %s_DSN and %s_GRAPHQL to run read-only discovery and a query", prefix, prefix)
			}
			conf := &Config{Serv: Serv{DB: Database{Type: dbType, ConnString: dsn}}}
			driver, err := initDBDriver(conf, false, false, nil)
			require.NoError(t, err)
			db, err := connectConfiguredDatabase(driver, conf.DB, 30*time.Second)
			require.NoError(t, err)
			t.Cleanup(func() { require.NoError(t, db.Close()) })
			gj, err := core.NewGraphJin(&core.Config{DBType: dbType, DisableAllowList: true}, db)
			require.NoError(t, err)
			ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
			defer cancel()
			res, err := gj.GraphQL(ctx, query, nil, nil)
			require.NoError(t, err)
			require.NotEmpty(t, res.Data)
			require.Empty(t, res.Errors)
			if want := os.Getenv(prefix + "_EXPECTED"); want != "" {
				require.JSONEq(t, want, string(res.Data))
			}
		})
	}
}
