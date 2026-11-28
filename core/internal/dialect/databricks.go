package dialect

import (
	"encoding/hex"
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"github.com/dosco/graphjin/core/v3/internal/qcode"
	"github.com/dosco/graphjin/core/v3/internal/sdata"
)

type DatabricksDialect struct {
	SnowflakeDialect
}

var _ Dialect = (*DatabricksDialect)(nil)

func (d *DatabricksDialect) Name() string { return "databricks" }

func (d *DatabricksDialect) BindVar(i int) string { return ":p" + strconv.Itoa(i) }

func (d *DatabricksDialect) QuoteIdentifier(s string) string {
	return "`" + strings.ReplaceAll(s, "`", "``") + "`"
}

func (d *DatabricksDialect) QuoteColumn(schema, table, column string) (string, error) {
	name, err := d.columnName(schema, table, column)
	return d.QuoteIdentifier(name), err
}

func (d *DatabricksDialect) RenderTableName(ctx Context, sel *qcode.Select, schema, table string) {
	if sel != nil {
		schema, table = sel.Ti.SQLSchema(), sel.Ti.SQLName()
	}
	if schema != "" {
		ctx.Quote(schema)
		ctx.WriteString(".")
	}
	ctx.Quote(table)
}

func (d *DatabricksDialect) ValidateQuery(qc *qcode.QCode) error {
	return validateWarehouseRead(d.Name(), qc)
}

func (d *DatabricksDialect) SupportsLinearExecution() bool { return false }

func (d *DatabricksDialect) UseSetBasedJSONRelations() bool { return true }

func (d *DatabricksDialect) RenderJSONRoot(ctx Context, _ *qcode.Select) {
	ctx.WriteString("SELECT TO_JSON(NAMED_STRUCT(")
}

func (d *DatabricksDialect) RenderJSONRootSuffix(ctx Context) {
	ctx.WriteString("), MAP('ignoreNullFields', 'false')")
}

func (d *DatabricksDialect) RenderJSONSelect(ctx Context, sel *qcode.Select) {
	ctx.WriteString("SELECT ")
	if sel.Singular && sel.Rel.Type != sdata.RelNone {
		ctx.WriteString("ANY_VALUE(")
	}
	d.RenderJSONObject(ctx, sel)
	if sel.Singular && sel.Rel.Type != sdata.RelNone {
		ctx.WriteString(")")
	}
}

func (d *DatabricksDialect) RenderJSONObject(ctx Context, sel *qcode.Select) {
	ctx.WriteString("NAMED_STRUCT(")
	ctx.RenderJSONFields(sel)
	ctx.WriteString(")")
}

func (d *DatabricksDialect) RenderJSONSingularGroup(ctx Context, alias string) {
	ctx.WriteString("ANY_VALUE(")
	warehouseJSONRowRef(ctx, alias, "json")
	ctx.WriteString(")")
}

func (d *DatabricksDialect) RenderEmptyJSONArray(ctx Context) {
	ctx.WriteString("ARRAY()")
}

func (d *DatabricksDialect) RenderJSONSingletonArray(ctx Context, value func()) {
	ctx.WriteString("ARRAY(")
	value()
	ctx.WriteString(")")
}

func (d *DatabricksDialect) NeedsJSONRowOrder(sel *qcode.Select) bool {
	return warehouseRowOrder(sel)
}

func (d *DatabricksDialect) RenderJSONPlural(ctx Context, sel *qcode.Select) {
	alias := "__sj_" + strconv.Itoa(int(sel.ID))
	if d.NeedsJSONRowOrder(sel) {
		ctx.WriteString("TRANSFORM(ARRAY_SORT(COLLECT_LIST(NAMED_STRUCT('idx', ")
		warehouseJSONRowRef(ctx, alias, WarehouseRowOrder)
		ctx.WriteString(", 'value', ")
		warehouseJSONRowRef(ctx, alias, "json")
		ctx.WriteString(")), (l, r) -> CASE WHEN l.idx < r.idx THEN -1 WHEN l.idx > r.idx THEN 1 ELSE 0 END), x -> x.value)")
		return
	}
	ctx.WriteString("COLLECT_LIST(")
	warehouseJSONRowRef(ctx, alias, "json")
	ctx.WriteString(")")
}

func (d *DatabricksDialect) RenderLimit(ctx Context, sel *qcode.Select) {
	if sel.Singular && sel.Rel.Type != sdata.RelNone {
		return
	}
	switch {
	case sel.Paging.NoLimit:
	case sel.Singular:
		ctx.WriteString(" LIMIT 1")
	case sel.Paging.LimitVar != "":
		ctx.WriteString(" LIMIT CAST(")
		ctx.AddParam(Param{Name: sel.Paging.LimitVar, Type: "integer", Max: sel.Paging.Limit})
		ctx.WriteString(" AS INT)")
	default:
		ctx.WriteString(fmt.Sprintf(" LIMIT %d", sel.Paging.Limit))
	}
	switch {
	case sel.Paging.OffsetVar != "":
		ctx.WriteString(" OFFSET CAST(")
		ctx.AddParam(Param{Name: sel.Paging.OffsetVar, Type: "integer"})
		ctx.WriteString(" AS INT)")
	case sel.Paging.Offset != 0:
		ctx.WriteString(fmt.Sprintf(" OFFSET %d", sel.Paging.Offset))
	}
}

func (d *DatabricksDialect) RenderOp(op qcode.ExpOp) (string, error) {
	return warehouseWhereOp(d.Name(), op)
}

func (d *DatabricksDialect) RenderValPrefix(ctx Context, ex *qcode.Exp) bool {
	return false
}

func (d *DatabricksDialect) RenderLiteral(ctx Context, value string, typ qcode.ValType) {
	if typ != qcode.ValStr {
		d.PostgresDialect.RenderLiteral(ctx, value, typ)
		return
	}
	// Databricks string literals interpret backslash escapes. Hex encoding keeps
	// arbitrary user data out of SQL string syntax entirely.
	ctx.WriteString("DECODE(UNHEX('" + hex.EncodeToString([]byte(value)) + "'), 'UTF-8')")
}

func (d *DatabricksDialect) RenderList(ctx Context, ex *qcode.Exp) {
	if len(ex.Right.ListVal) == 0 {
		ctx.WriteString("(NULL)")
		return
	}
	ctx.WriteString("(")
	for i, value := range ex.Right.ListVal {
		if i > 0 {
			ctx.WriteString(", ")
		}
		d.RenderLiteral(ctx, value, ex.Right.ListType)
	}
	ctx.WriteString(")")
}

func (d *DatabricksDialect) RenderValVar(ctx Context, ex *qcode.Exp, val string) bool {
	if ex.Op != qcode.OpIn && ex.Op != qcode.OpNotIn {
		return false
	}
	ctx.WriteString("(SELECT EXPLODE(FROM_JSON(")
	ctx.AddParam(Param{Name: ex.Right.Val, Type: "json", IsArray: true})
	ctx.WriteString(", 'ARRAY<")
	ctx.WriteString(databricksScalarType(ex.Left.Col.Type))
	ctx.WriteString(">')))")
	return true
}

var databricksDecimalType = regexp.MustCompile(`^(?:decimal|dec|numeric)(?:\(\s*([0-9]{1,2})\s*(?:,\s*([0-9]{1,2})\s*)?\))?$`)

func databricksScalarType(typ string) string {
	typ = strings.ToLower(strings.TrimSpace(typ))
	if decimal := databricksDecimalType.FindStringSubmatch(typ); decimal != nil {
		if decimal[1] == "" {
			return "DECIMAL(10,0)"
		}
		precision, _ := strconv.Atoi(decimal[1])
		scale, _ := strconv.Atoi(decimal[2])
		if precision >= 1 && precision <= 38 && scale <= precision {
			return fmt.Sprintf("DECIMAL(%d,%d)", precision, scale)
		}
	}
	switch {
	case typ == "tinyint", typ == "smallint":
		return strings.ToUpper(typ)
	case typ == "int", typ == "integer":
		return "INT"
	case typ == "bigint":
		return "BIGINT"
	case typ == "double", typ == "double precision":
		return "DOUBLE"
	case typ == "float", typ == "real":
		return "FLOAT"
	case typ == "boolean", typ == "bool":
		return "BOOLEAN"
	case typ == "date":
		return "DATE"
	case typ == "timestamp_ntz":
		return "TIMESTAMP_NTZ"
	case strings.HasPrefix(typ, "timestamp"), typ == "timestamptz":
		return "TIMESTAMP"
	default:
		return "STRING"
	}
}

func (d *DatabricksDialect) RenderTsQuery(ctx Context, _ sdata.DBTable, _ *qcode.Exp) {
	ctx.SetError(fmt.Errorf("databricks does not support the search argument"))
}

func (d *DatabricksDialect) RenderGeoOp(Context, string, string, *qcode.Exp) error {
	return fmt.Errorf("databricks does not support spatial filters")
}

func (d *DatabricksDialect) RenderJSONPath(ctx Context, _, _ string, _ []string) {
	ctx.SetError(fmt.Errorf("databricks does not support JSON-path operators"))
}

func (d *DatabricksDialect) RenderCast(ctx Context, val func(), typ string) {
	ctx.WriteString("CAST(")
	val()
	ctx.WriteString(" AS " + databricksScalarType(typ) + ")")
}

func (d *DatabricksDialect) RenderTryCast(ctx Context, val func(), typ string) {
	ctx.WriteString("TRY_CAST(")
	val()
	ctx.WriteString(" AS " + databricksScalarType(typ) + ")")
}
