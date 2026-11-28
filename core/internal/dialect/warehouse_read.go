package dialect

import (
	"fmt"
	"strings"

	"github.com/dosco/graphjin/core/v3/internal/qcode"
	"github.com/dosco/graphjin/core/v3/internal/sdata"
)

// QueryValidator lets a dialect reject requests outside its supported SQL surface
// before rendering any part of a query.
type QueryValidator interface {
	ValidateQuery(*qcode.QCode) error
}

const WarehouseRowOrder = "__gj_row_order"

type JSONRowOrder interface {
	NeedsJSONRowOrder(*qcode.Select) bool
	RenderJSONRowOrder(Context, *qcode.Select)
}

type TypedJSONField interface {
	RenderTypedJSONField(Context, string, string, qcode.Field)
}

// SetBasedJSONRelations builds nested JSON from joined CTEs on warehouses that
// cannot evaluate the compiler's ordinary correlated subqueries.
type SetBasedJSONRelations interface {
	JSONRowOrder
	UseSetBasedJSONRelations() bool
	RenderJSONObject(Context, *qcode.Select)
	RenderJSONSingularGroup(Context, string)
	RenderEmptyJSONArray(Context)
	RenderJSONSingletonArray(Context, func())
}

func validateWarehouseRead(name string, qc *qcode.QCode) error {
	if qc.Type != qcode.QTQuery {
		return fmt.Errorf("%s supports read-only queries", name)
	}
	for _, sel := range qc.Selects {
		if sel.Paging.Cursor {
			return fmt.Errorf("%s does not support cursor pagination; use limit and offset", name)
		}
		if sel.Rel.Type == sdata.RelEmbedded || sel.Rel.Type == sdata.RelRecursive || sel.Ti.Type == "function" {
			return fmt.Errorf("%s does not support embedded, recursive, or function selections", name)
		}
		for _, order := range sel.OrderBy {
			if order.Var != "" || order.KeyVar != "" || len(order.Path) != 0 {
				return fmt.Errorf("%s does not support dynamic or JSON path ordering", name)
			}
		}
	}
	return nil
}

func warehouseWhereOp(name string, op qcode.ExpOp) (string, error) {
	switch op {
	case qcode.OpEquals, qcode.OpNotEquals, qcode.OpGreaterThan, qcode.OpLesserThan,
		qcode.OpGreaterOrEquals, qcode.OpLesserOrEquals, qcode.OpIn, qcode.OpNotIn,
		qcode.OpLike, qcode.OpNotLike, qcode.OpILike, qcode.OpNotILike:
		return (&SnowflakeDialect{}).RenderOp(op)
	default:
		return "", fmt.Errorf("%s does not support filter operator %v", name, op)
	}
}

func warehouseJSONRowRef(ctx Context, alias, field string) {
	ctx.Quote(alias)
	ctx.WriteString(".")
	ctx.Quote(field)
}

func warehouseRowOrder(sel *qcode.Select) bool {
	return !sel.Singular && len(sel.OrderBy) != 0
}

func warehouseDateType(typ string) bool {
	return typ == "date" || strings.HasPrefix(typ, "timestamp") || strings.HasPrefix(typ, "time")
}
