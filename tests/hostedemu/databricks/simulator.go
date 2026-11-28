// Package databricks provides a local Statement Execution API backed by DuckDB.
package databricks

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"strings"

	_ "github.com/duckdb/duckdb-go/v2"
)

type Simulator struct {
	db *sql.DB
}

func Open(seed string) (*Simulator, error) {
	db, err := sql.Open("duckdb", "")
	if err != nil {
		return nil, err
	}
	if _, err := db.Exec("CREATE MACRO _gj_db_json(value) AS CAST(to_json(value) AS VARCHAR);\n" + seed); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("seed Databricks simulator: %w", err)
	}
	return &Simulator{db: db}, nil
}

func (s *Simulator) Close() error { return s.db.Close() }

type statementRequest struct {
	Statement string `json:"statement"`
	Warehouse string `json:"warehouse_id"`
	Catalog   string `json:"catalog"`
	Schema    string `json:"schema"`
	Format    string `json:"format"`
	Mode      string `json:"disposition"`
	Params    []struct {
		Name  string  `json:"name"`
		Type  string  `json:"type"`
		Value *string `json:"value"`
	} `json:"parameters"`
}

// RoundTrip speaks the synchronous inline JSON result contract. A DuckDB error
// fails the request, so an unsupported statement cannot return a fixture result.
func (s *Simulator) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.Method != http.MethodPost || req.URL.Path != "/api/2.0/sql/statements" || req.Header.Get("Authorization") != "Bearer simulator-token" {
		return nil, fmt.Errorf("unexpected Databricks simulator request: %s %s", req.Method, req.URL.Path)
	}
	var stmt statementRequest
	if err := json.NewDecoder(req.Body).Decode(&stmt); err != nil {
		return nil, err
	}
	if stmt.Warehouse != "simulator" || stmt.Catalog != "memory" || stmt.Schema != "main" ||
		stmt.Format != "JSON_ARRAY" || stmt.Mode != "INLINE" {
		return nil, fmt.Errorf("unsupported Databricks simulator statement settings")
	}
	columns, data, err := s.run(req.Context(), stmt)
	if err != nil {
		return nil, err
	}
	manifestColumns := make([]map[string]string, len(columns))
	for i, name := range columns {
		manifestColumns[i] = map[string]string{"name": name}
	}
	raw, err := json.Marshal(map[string]any{
		"statement_id": "simulator-result",
		"status":       map[string]string{"state": "SUCCEEDED"},
		"manifest":     map[string]any{"schema": map[string]any{"columns": manifestColumns}},
		"result":       map[string]any{"data_array": data},
	})
	if err != nil {
		return nil, err
	}
	return &http.Response{
		StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"application/json"}},
		Body: io.NopCloser(bytes.NewReader(raw)),
	}, nil
}

func (s *Simulator) run(ctx context.Context, stmt statementRequest) ([]string, [][]*string, error) {
	args := make([]any, 0, len(stmt.Params))
	for _, p := range stmt.Params {
		var value any
		var err error
		if p.Value != nil {
			switch p.Type {
			case "BIGINT":
				value, err = strconv.ParseInt(*p.Value, 10, 64)
			case "DOUBLE":
				value, err = strconv.ParseFloat(*p.Value, 64)
			case "BOOLEAN":
				value, err = strconv.ParseBool(*p.Value)
			case "STRING", "TIMESTAMP":
				value = *p.Value
			default:
				return nil, nil, fmt.Errorf("unsupported simulator parameter type %q", p.Type)
			}
		}
		if err != nil {
			return nil, nil, err
		}
		args = append(args, sql.Named(p.Name, value))
	}
	statement := lower(stmt.Statement)
	if unorderedRank.MatchString(statement) {
		return nil, nil, fmt.Errorf("Databricks simulator: ROW_NUMBER requires ORDER BY")
	}
	rows, err := s.db.QueryContext(ctx, statement, args...)
	if err != nil {
		return nil, nil, fmt.Errorf("Databricks simulator executing %s: %w", statement, err)
	}
	defer rows.Close()
	columns, err := rows.Columns()
	if err != nil {
		return nil, nil, err
	}
	data := make([][]*string, 0)
	for rows.Next() {
		values := make([]any, len(columns))
		dest := make([]any, len(columns))
		for i := range values {
			dest[i] = &values[i]
		}
		if err := rows.Scan(dest...); err != nil {
			return nil, nil, err
		}
		row := make([]*string, len(columns))
		for i, value := range values {
			switch v := value.(type) {
			case nil:
			case []byte:
				text := string(v)
				row[i] = &text
			default:
				text := fmt.Sprint(v)
				row[i] = &text
			}
		}
		data = append(data, row)
	}
	return columns, data, rows.Err()
}

var sqlTokens = regexp.MustCompile(`\x60(?:[^\x60]|\x60\x60)*\x60|'(?:[^']|'')*'|:p[1-9][0-9]*`)

// The ordered expression is specific to the compiler's struct and comparator.
// Lower it to DuckDB's ordered list aggregate.
var orderedList = regexp.MustCompile(
	`TRANSFORM\(ARRAY_SORT\(COLLECT_LIST\(NAMED_STRUCT\('idx', ("[^"]+"\."__gj_row_order"), 'value', ("[^"]+"\."json")\)\), \(l, r\) -> CASE WHEN l\.idx < r\.idx THEN -1 WHEN l\.idx > r\.idx THEN 1 ELSE 0 END\), x -> x\.value\)`)
var plainList = regexp.MustCompile(`COLLECT_LIST\(("[^"]+"\."json")\)`)
var arrayParam = regexp.MustCompile(`EXPLODE\(FROM_JSON\((\$p[1-9][0-9]*), 'ARRAY<([A-Z_]+(?:\([0-9]+,[0-9]+\))?)>'\)\)`)
var hexString = regexp.MustCompile(`DECODE\(UNHEX\('[0-9a-f]*'\), 'UTF-8'\)`)
var unorderedRank = regexp.MustCompile(`(?i)\bROW_NUMBER\(\)\s+OVER\s*\(\s*(?:PARTITION BY\s+(?:"[^"]+"\."[^"]+"(?:,\s*)?)+)?\s*\)`)

func lower(stmt string) string {
	stmt = sqlTokens.ReplaceAllStringFunc(stmt, func(token string) string {
		switch token[0] {
		case ':':
			return "$" + token[1:]
		case 0x60:
			name := strings.ReplaceAll(token[1:len(token)-1], "\x60\x60", "\x60")
			return `"` + strings.ReplaceAll(name, `"`, `""`) + `"`
		default:
			return token
		}
	})
	stmt = orderedList.ReplaceAllString(stmt, "COALESCE(LIST($2 ORDER BY $1), [])")
	stmt = plainList.ReplaceAllString(stmt, "COALESCE(LIST($1), [])")
	stmt = arrayParam.ReplaceAllStringFunc(stmt, func(expr string) string {
		parts := arrayParam.FindStringSubmatch(expr)
		param, typ := parts[1], parts[2]
		if typ == "TIMESTAMP_NTZ" {
			typ = "TIMESTAMP"
		}
		if !strings.HasPrefix(typ, "DECIMAL(") {
			param = "CAST(" + param + " AS JSON)"
		}
		// DuckDB's JSON conversion rounds fractional numbers through DOUBLE.
		// Casting the array text directly preserves the decimal digits.
		return "UNNEST(CAST(" + param + " AS " + typ + "[]))"
	})
	stmt = hexString.ReplaceAllStringFunc(stmt, func(expr string) string {
		return strings.TrimSuffix(expr, ", 'UTF-8')") + ")"
	})
	return strings.NewReplacer(
		"NAMED_STRUCT(", "JSON_OBJECT(",
		"TO_JSON(", "_gj_db_json(",
		"ARRAY()", "[]",
		"ARRAY(", "LIST_VALUE(",
		", MAP('ignoreNullFields', 'false')", "",
		"c.full_data_type", "c.data_type",
	).Replace(stmt)
}
