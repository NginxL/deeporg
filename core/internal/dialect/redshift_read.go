package dialect

import (
	"fmt"
	"strconv"

	"github.com/dosco/graphjin/core/v3/internal/qcode"
	"github.com/dosco/graphjin/core/v3/internal/sdata"
)

func (d *RedshiftDialect) nativeRead() bool {
	// Native discovery reports capability version 1. The hosted simulator
	// reports 0 and retains the legacy experimental mutation/subscription SQL.
	return d.DBVersion == 1
}

func (d *RedshiftDialect) ValidateQuery(qc *qcode.QCode) error {
	if !d.nativeRead() {
		return nil
	}
	return validateWarehouseRead(d.Name(), qc)
}

func (d *RedshiftDialect) UseSetBasedJSONRelations() bool { return d.nativeRead() }

func (d *RedshiftDialect) RenderJSONObject(ctx Context, sel *qcode.Select) {
	ctx.WriteString("OBJECT(")
	ctx.RenderJSONFields(sel)
	ctx.WriteString(")")
}

func (d *RedshiftDialect) RenderJSONSingularGroup(ctx Context, alias string) {
	ctx.WriteString("JSON_PARSE(MIN(JSON_SERIALIZE(")
	warehouseJSONRowRef(ctx, alias, "json")
	ctx.WriteString(")))")
}

func (d *RedshiftDialect) RenderEmptyJSONArray(ctx Context) {
	ctx.WriteString("JSON_PARSE('[]')")
}

func (d *RedshiftDialect) RenderJSONSingletonArray(ctx Context, value func()) {
	ctx.WriteString("JSON_PARSE('[' || JSON_SERIALIZE(")
	value()
	ctx.WriteString(") || ']')")
}

func (d *RedshiftDialect) BindVar(i int) string {
	if !d.nativeRead() {
		return d.SnowflakeDialect.BindVar(i)
	}
	return "$" + strconv.Itoa(i)
}

func (d *RedshiftDialect) RenderJSONRoot(ctx Context, sel *qcode.Select) {
	if !d.nativeRead() {
		d.SnowflakeDialect.RenderJSONRoot(ctx, sel)
		return
	}
	ctx.WriteString("SELECT JSON_SERIALIZE(OBJECT(")
}

func (d *RedshiftDialect) RenderJSONRootSuffix(ctx Context) {
	if !d.nativeRead() {
		d.SnowflakeDialect.RenderJSONRootSuffix(ctx)
		return
	}
	ctx.WriteString(")")
}

func (d *RedshiftDialect) RenderJSONSelect(ctx Context, sel *qcode.Select) {
	if !d.nativeRead() {
		d.SnowflakeDialect.RenderJSONSelect(ctx, sel)
		return
	}
	ctx.WriteString("SELECT ")
	if sel.Singular && sel.Rel.Type != sdata.RelNone {
		ctx.WriteString("JSON_PARSE(MIN(JSON_SERIALIZE(")
	}
	d.RenderJSONObject(ctx, sel)
	if sel.Singular && sel.Rel.Type != sdata.RelNone {
		ctx.WriteString(")))")
	}
}

func (d *RedshiftDialect) NeedsJSONRowOrder(sel *qcode.Select) bool {
	return d.nativeRead() && warehouseRowOrder(sel)
}

func (d *RedshiftDialect) RenderJSONPlural(ctx Context, sel *qcode.Select) {
	if !d.nativeRead() {
		d.SnowflakeDialect.RenderJSONPlural(ctx, sel)
		return
	}
	alias := "__sj_" + strconv.Itoa(int(sel.ID))
	ctx.WriteString("JSON_PARSE('[' || COALESCE(LISTAGG(JSON_SERIALIZE(")
	warehouseJSONRowRef(ctx, alias, "json")
	ctx.WriteString("), ',')")
	if d.NeedsJSONRowOrder(sel) {
		ctx.WriteString(" WITHIN GROUP (ORDER BY ")
		warehouseJSONRowRef(ctx, alias, WarehouseRowOrder)
		ctx.WriteString(")")
	}
	ctx.WriteString(", '') || ']')")
}

func (d *RedshiftDialect) RenderTypedJSONField(ctx Context, alias, field string, f qcode.Field) {
	if !d.nativeRead() || !warehouseDateType(f.Col.Type) && !warehouseDateType(f.Func.Type) {
		d.RenderJSONField(ctx, field, alias, field, false, false)
		return
	}
	d.RenderJSONRootField(ctx, field, func() {
		ctx.WriteString("CAST(")
		warehouseJSONRowRef(ctx, alias, field)
		ctx.WriteString(" AS VARCHAR)")
	})
}

func (d *RedshiftDialect) RenderLimit(ctx Context, sel *qcode.Select) {
	if !d.nativeRead() {
		d.SnowflakeDialect.RenderLimit(ctx, sel)
		return
	}
	if sel.Singular && sel.Rel.Type != sdata.RelNone {
		return
	}
	d.PostgresDialect.RenderLimit(ctx, sel)
}

func (d *RedshiftDialect) RenderOp(op qcode.ExpOp) (string, error) {
	if !d.nativeRead() {
		return d.SnowflakeDialect.RenderOp(op)
	}
	return warehouseWhereOp(d.Name(), op)
}

func (d *RedshiftDialect) RenderValPrefix(ctx Context, ex *qcode.Exp) bool {
	return !d.nativeRead() && d.SnowflakeDialect.RenderValPrefix(ctx, ex)
}

func (d *RedshiftDialect) RenderValVar(ctx Context, ex *qcode.Exp, val string) bool {
	if !d.nativeRead() {
		return d.SnowflakeDialect.RenderValVar(ctx, ex, val)
	}
	if ex.Op != qcode.OpIn && ex.Op != qcode.OpNotIn {
		return false
	}
	ctx.WriteString("(SELECT CAST(item AS ")
	ctx.WriteString(redshiftSubscriptionParamType(ex.Left.Col.Type))
	ctx.WriteString(") FROM (SELECT JSON_PARSE(")
	ctx.AddParam(Param{Name: ex.Right.Val, Type: "json", IsArray: true})
	ctx.WriteString(") AS items) AS input, UNNEST(input.items) AS values_(item))")
	return true
}

func (d *RedshiftDialect) RenderJSONPath(ctx Context, table, col string, path []string) {
	if !d.nativeRead() {
		d.SnowflakeDialect.RenderJSONPath(ctx, table, col, path)
		return
	}
	ctx.SetError(fmt.Errorf("redshift does not support JSON-path filters"))
}

func (d *RedshiftDialect) RenderCast(ctx Context, value func(), typ string) {
	if !d.nativeRead() {
		d.SnowflakeDialect.RenderCast(ctx, value, typ)
		return
	}
	renderRedshiftCast(ctx, "CAST", value, typ)
}

func (d *RedshiftDialect) RenderTryCast(ctx Context, value func(), typ string) {
	if !d.nativeRead() {
		d.SnowflakeDialect.RenderTryCast(ctx, value, typ)
		return
	}
	renderRedshiftCast(ctx, "TRY_CAST", value, typ)
}

func renderRedshiftCast(ctx Context, function string, value func(), typ string) {
	target := redshiftSubscriptionParamType(typ)
	if target == "DECIMAL" {
		// Redshift's unqualified DECIMAL is fixed-point with scale zero.
		target = "DECIMAL(18,0)"
	}
	ctx.WriteString(function + "(")
	value()
	ctx.WriteString(" AS " + target + ")")
}
