package serv

import (
	"bytes"
	"context"
	"database/sql/driver"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
)

const databricksStatements = "/api/2.0/sql/statements"

type databricksConnector struct {
	host, warehouse, catalog, schema, token string
	client                                  *http.Client
}

func initDatabricks(conf *Config) (*dbConf, error) {
	u, err := url.Parse(strings.TrimSpace(conf.DB.ConnString))
	if err != nil || u.Scheme != "databricks" || u.Hostname() == "" || u.User != nil || u.Fragment != "" {
		return nil, fmt.Errorf("databricks requires connection_string: databricks://workspace/warehouse-id?catalog=main&schema=default")
	}
	warehouse := strings.Trim(u.Path, "/")
	q := u.Query()
	if warehouse == "" || strings.Contains(warehouse, "/") || q.Get("catalog") == "" || q.Get("schema") == "" {
		return nil, fmt.Errorf("databricks connection_string requires a warehouse ID, catalog and schema")
	}
	token := conf.DB.Password
	if token == "" {
		token = os.Getenv("DATABRICKS_TOKEN")
	}
	if strings.TrimSpace(token) == "" {
		return nil, fmt.Errorf("databricks access token is required in database password or DATABRICKS_TOKEN")
	}
	for key := range q {
		switch key {
		case "catalog", "schema":
		default:
			return nil, fmt.Errorf("databricks connection_string accepts only catalog and schema parameters")
		}
	}
	return &dbConf{
		driverName: "databricks",
		connector: &databricksConnector{
			host: "https://" + u.Host, warehouse: warehouse, catalog: q.Get("catalog"), schema: q.Get("schema"), token: token,
			client: &http.Client{Timeout: 35 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			}},
		},
	}, nil
}

func (c *databricksConnector) Connect(context.Context) (driver.Conn, error) {
	return &databricksConn{c}, nil
}

func (c *databricksConnector) Driver() driver.Driver { return c }

func (c *databricksConnector) Open(string) (driver.Conn, error) {
	return c.Connect(context.Background())
}

type databricksConn struct{ *databricksConnector }

func (c *databricksConn) Close() error { return nil }

func (c *databricksConn) Prepare(string) (driver.Stmt, error) {
	return nil, errors.New("databricks: prepared statements are unsupported")
}

func (c *databricksConn) Begin() (driver.Tx, error) {
	return nil, errors.New("databricks: transactions are unsupported")
}

func (c *databricksConn) Ping(ctx context.Context) error {
	rows, err := c.QueryContext(ctx, "SELECT 1", nil)
	if err != nil {
		return err
	}
	return rows.Close()
}

type databricksParameter struct {
	Name  string  `json:"name"`
	Value *string `json:"value"`
	Type  string  `json:"type"`
}

func databricksParameters(args []driver.NamedValue) ([]databricksParameter, error) {
	params := make([]databricksParameter, 0, len(args))
	for i, arg := range args {
		p := databricksParameter{Name: "p" + strconv.Itoa(i+1), Type: "STRING"}
		value := fmt.Sprint(arg.Value)
		switch v := arg.Value.(type) {
		case nil:
			params = append(params, p)
			continue
		case bool:
			p.Type = "BOOLEAN"
		case int64:
			p.Type = "BIGINT"
		case float64:
			p.Type = "DOUBLE"
		case time.Time:
			p.Type = "TIMESTAMP"
			value = v.Format(time.RFC3339Nano)
		case []byte:
			value = string(v)
		case string:
		default:
			return nil, fmt.Errorf("databricks: unsupported parameter type %T", v)
		}
		p.Value = &value
		params = append(params, p)
	}
	return params, nil
}

type databricksChunk struct {
	Data [][]*string `json:"data_array"`
	Next *int        `json:"next_chunk_index"`
}

type databricksStatement struct {
	ID     string `json:"statement_id"`
	Status struct {
		State string `json:"state"`
		Error struct {
			Code string `json:"error_code"`
		} `json:"error"`
	} `json:"status"`
	Manifest struct {
		Truncated bool `json:"truncated"`
		Schema    struct {
			Columns []struct {
				Name string `json:"name"`
			} `json:"columns"`
		} `json:"schema"`
	} `json:"manifest"`
	Result databricksChunk `json:"result"`
}

func (c *databricksConn) QueryContext(ctx context.Context, statement string, args []driver.NamedValue) (driver.Rows, error) {
	params, err := databricksParameters(args)
	if err != nil {
		return nil, err
	}
	callCtx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	var result databricksStatement
	request := map[string]any{
		"warehouse_id": c.warehouse, "catalog": c.catalog, "schema": c.schema,
		"statement": statement, "parameters": params, "format": "JSON_ARRAY", "disposition": "INLINE",
		"wait_timeout": "10s", "on_wait_timeout": "CONTINUE",
	}
	if err := c.request(callCtx, http.MethodPost, databricksStatements, request, &result); err != nil {
		cancel()
		return nil, err
	}

	if !validDatabricksStatementID(result.ID) {
		cancel()
		return nil, errors.New("databricks: invalid statement ID")
	}
	path := databricksStatements + "/" + result.ID
	for result.Status.State == "PENDING" || result.Status.State == "RUNNING" {
		select {
		case <-callCtx.Done():
			err = callCtx.Err()
		case <-time.After(250 * time.Millisecond):
			result = databricksStatement{}
			err = c.request(callCtx, http.MethodGet, path, nil, &result)
		}
		if err != nil {
			c.cancelStatement(path)
			cancel()
			return nil, err
		}
	}
	if result.Status.State != "SUCCEEDED" {
		cancel()
		return nil, fmt.Errorf("databricks: statement %s (%s)", result.Status.State, result.Status.Error.Code)
	}
	if result.Manifest.Truncated || len(result.Manifest.Schema.Columns) == 0 {
		cancel()
		return nil, errors.New("databricks: truncated or missing result manifest")
	}
	columns := make([]string, len(result.Manifest.Schema.Columns))
	for i, col := range result.Manifest.Schema.Columns {
		columns[i] = col.Name
	}
	return &databricksRows{ctx: callCtx, cancel: cancel, client: c.databricksConnector,
		path: path, columns: columns, page: result.Result}, nil
}

func validDatabricksStatementID(id string) bool {
	if id == "" {
		return false
	}
	for _, c := range id {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_') {
			return false
		}
	}
	return true
}

func (c *databricksConn) cancelStatement(path string) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	_ = c.request(ctx, http.MethodPost, path+"/cancel", nil, nil)
}

func (c *databricksConnector) request(ctx context.Context, method, path string, input, output any) error {
	var body io.Reader
	if input != nil {
		raw, err := json.Marshal(input)
		if err != nil {
			return err
		}
		body = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.host+path, body)
	if err != nil {
		return errors.New("databricks: invalid statement URL")
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	if input != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	res, err := c.client.Do(req)
	if err != nil {
		return fmt.Errorf("databricks: statement request: %w", err)
	}
	defer res.Body.Close()
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		return fmt.Errorf("databricks: statement API returned HTTP %d", res.StatusCode)
	}
	if output == nil {
		return nil
	}
	return json.NewDecoder(io.LimitReader(res.Body, 26<<20)).Decode(output)
}

type databricksRows struct {
	ctx          context.Context
	cancel       context.CancelFunc
	client       *databricksConnector
	path         string
	columns      []string
	page         databricksChunk
	index, chunk int
}

func (r *databricksRows) Columns() []string { return r.columns }

func (r *databricksRows) Close() error {
	r.cancel()
	return nil
}

func (r *databricksRows) Next(dest []driver.Value) error {
	for r.index >= len(r.page.Data) {
		if r.page.Next == nil {
			return io.EOF
		}
		next := *r.page.Next
		if next <= r.chunk {
			return errors.New("databricks: result chunks did not advance")
		}
		r.page = databricksChunk{}
		path := r.path + "/result/chunks/" + strconv.Itoa(next)
		if err := r.client.request(r.ctx, http.MethodGet, path, nil, &r.page); err != nil {
			return err
		}
		r.index, r.chunk = 0, next
	}
	row := r.page.Data[r.index]
	r.index++
	if len(row) != len(dest) {
		return errors.New("databricks: result row does not match the manifest")
	}
	for i, value := range row {
		dest[i] = nil
		if value != nil {
			dest[i] = *value
		}
	}
	return nil
}
