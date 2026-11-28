package psql

import (
	"fmt"
	"strconv"

	"github.com/dosco/graphjin/core/v3/internal/dialect"
	"github.com/dosco/graphjin/core/v3/internal/qcode"
	"github.com/dosco/graphjin/core/v3/internal/sdata"
)

// Rows CTEs run parent-first, so a child can join only the keys on the
// selected parent page. Payload CTEs run child-first and reduce the rows
// to one JSON value per parent key before joining them back to their parent.
type warehouseRelationPlan struct {
	*compilerContext
	json  dialect.SetBasedJSONRelations
	nodes []*warehouseSelection
	byID  map[int32]*warehouseSelection
}

type warehouseSelection struct {
	*qcode.Select
	keys           []sdata.DBColumn // columns on the parent side of the relationship
	emptyAggregate bool
}

func (c *compilerContext) planWarehouseRelations(d dialect.SetBasedJSONRelations) *warehouseRelationPlan {
	p := &warehouseRelationPlan{compilerContext: c, json: d, byID: make(map[int32]*warehouseSelection)}
	for i := range c.qc.Selects {
		sel := &c.qc.Selects[i]
		if sel.SkipRender != qcode.SkipTypeNone || sel.ParentID >= 0 && p.byID[sel.ParentID] == nil {
			continue
		}
		n := &warehouseSelection{Select: sel}
		if sel.Rel.Type != sdata.RelNone {
			edge := sel.Rel
			if len(sel.Joins) != 0 {
				edge = sel.Joins[0].Rel
			}
			n.keys = append(n.keys, edge.Right.Col)
			for _, pair := range edge.ExtraPairs {
				n.keys = append(n.keys, pair.R)
			}
			n.emptyAggregate = sel.GroupCols && len(sel.BCols) == 0 && len(sel.DistinctOn) == 0
		}
		p.nodes = append(p.nodes, n)
		p.byID[sel.ID] = n
	}
	for _, n := range p.nodes {
		if n.ParentID >= 0 {
			return p
		}
	}
	return nil
}

func (p *warehouseRelationPlan) render() error {
	for i, n := range p.nodes {
		if err := p.validate(n); err != nil {
			return err
		}
		if i == 0 {
			p.w.WriteString("WITH ")
		} else {
			p.w.WriteString(", ")
		}
		p.cte(n, "rows")
		p.renderRows(n)
		p.w.WriteString(")")
	}
	for i := len(p.nodes) - 1; i >= 0; i-- {
		n := p.nodes[i]
		p.w.WriteString(", ")
		p.cte(n, "payload")
		p.renderPayload(n)
		p.w.WriteString(")")
		if n.emptyAggregate {
			p.w.WriteString(", ")
			p.cte(n, "empty")
			p.renderEmptyAggregate(n)
			p.w.WriteString(")")
		}
	}

	p.w.WriteByte(' ')
	p.dialect.RenderJSONRoot(p.compilerContext, nil)
	if p.qc.Typename {
		p.dialect.RenderJSONRootField(p.compilerContext, "__typename", func() { p.squoted(p.qc.Name) })
	}
	comma := p.qc.Typename
	for _, id := range p.qc.Roots {
		sel := &p.qc.Selects[id]
		if sel.SkipRender == qcode.SkipTypeDrop || sel.SkipRender == qcode.SkipTypeRemote || sel.SkipRender == qcode.SkipTypeDatabaseJoin {
			continue
		}
		if comma {
			p.w.WriteString(", ")
		}
		comma = true
		p.dialect.RenderJSONRootField(p.compilerContext, sel.FieldName, func() {
			if n := p.byID[id]; n != nil {
				p.renderValue(n)
			} else {
				p.w.WriteString("NULL")
			}
		})
	}
	p.dialect.RenderJSONRootSuffix(p.compilerContext)
	p.w.WriteByte(')')
	p.alias("__root")
	p.w.WriteString(" FROM (SELECT 1)")
	p.alias("__gj_anchor")
	for _, id := range p.qc.Roots {
		if n := p.byID[id]; n != nil {
			p.joinPayload(n, "")
		}
	}
	return p.err
}

func (p *warehouseRelationPlan) validate(n *warehouseSelection) error {
	if n.Rel.Type != sdata.RelNone && n.Rel.Type != sdata.RelOneToOne && n.Rel.Type != sdata.RelOneToMany {
		return fmt.Errorf("%s: unsupported relationship for %q", p.dialect.Name(), n.FieldName)
	}
	if len(n.keys) > 0 && len(n.DistinctOn) > 0 && !n.GroupCols {
		return fmt.Errorf("%s: distinct without an aggregate is unsupported on nested field %q", p.dialect.Name(), n.FieldName)
	}
	if warehouseArrayRelationship(n.Rel) {
		return fmt.Errorf("%s: nested field %q requires scalar relationship keys", p.dialect.Name(), n.FieldName)
	}
	for _, join := range n.Joins {
		if warehouseArrayRelationship(join.Rel) {
			return fmt.Errorf("%s: nested field %q requires scalar relationship keys", p.dialect.Name(), n.FieldName)
		}
	}
	parent := p.byID[n.ParentID]
	for _, col := range n.keys {
		if col.Name == "" {
			return fmt.Errorf("%s: relationship key is missing for nested field %q", p.dialect.Name(), n.FieldName)
		}
		if parent == nil {
			return fmt.Errorf("%s: parent selection is missing for nested field %q", p.dialect.Name(), n.FieldName)
		}
		if parent.GlobalAgg || parent.GroupCols && len(parent.DistinctOn) > 0 && !warehouseDistinctKey(parent, col) {
			return fmt.Errorf("%s: parent grouping must include relationship key %q for nested field %q", p.dialect.Name(), col.Name, n.FieldName)
		}
	}
	return nil
}

func warehouseDistinctKey(n *warehouseSelection, key sdata.DBColumn) bool {
	for _, col := range n.DistinctOn {
		if col.Name == key.Name {
			return true
		}
	}
	return false
}

func warehouseArrayRelationship(rel sdata.DBRel) bool {
	if rel.Left.Col.Array || rel.Right.Col.Array {
		return true
	}
	for _, pair := range rel.ExtraPairs {
		if pair.L.Array || pair.R.Array {
			return true
		}
	}
	return false
}

func (p *warehouseRelationPlan) renderRows(n *warehouseSelection) {
	if len(n.keys) == 0 {
		p.renderBaseSelect(n.Select)
		return
	}

	parent := p.byID[n.ParentID]
	parentAlias := warehouseAlias(parent.Table, parent.ID)
	rank := n.Singular || !n.Paging.NoLimit || n.Paging.Offset != 0 || n.Paging.OffsetVar != "" || len(n.OrderBy) != 0
	p.columnScope = n.Ti
	if rank {
		p.w.WriteString("SELECT * FROM (")
	}
	p.w.WriteString("SELECT ")
	p.eachKey(n, func(i int, col sdata.DBColumn) {
		p.ref(parentAlias, col.SQLName())
		p.alias(warehouseParentKey(i))
	})
	p.w.WriteString(", ")
	p.renderBaseColumns(n.Select)
	if rank {
		p.w.WriteString(", ROW_NUMBER() OVER (PARTITION BY ")
		p.eachKey(n, func(_ int, col sdata.DBColumn) { p.ref(parentAlias, col.SQLName()) })
		if len(n.OrderBy) == 0 {
			// Databricks requires ORDER BY even for an unordered page.
			p.w.WriteString(" ORDER BY ")
			p.ref(parentAlias, n.keys[0].SQLName())
		} else {
			p.json.RenderJSONRowOrder(warehouseOrderContext{compilerContext: p.compilerContext, sel: n.Select}, n.Select)
		}
		p.w.WriteByte(')')
		p.alias(dialect.WarehouseRowOrder)
	}
	p.renderFrom(n.Select)
	p.w.WriteString(" CROSS JOIN (SELECT DISTINCT ")
	p.eachKey(n, func(_ int, col sdata.DBColumn) { p.quoted(col.SQLName()) })
	p.w.WriteString(" FROM ")
	p.quoted(p.name(parent, "rows"))
	p.w.WriteByte(')')
	p.alias(parentAlias)
	p.renderJoinTables(n.Select)
	p.renderWhere(n.Select)
	if n.GroupCols {
		p.renderGroupBy(n.Select)
		if len(n.BCols) == 0 {
			p.w.WriteString(" GROUP BY ")
		} else {
			p.w.WriteString(", ")
		}
		p.eachKey(n, func(_ int, col sdata.DBColumn) { p.ref(parentAlias, col.SQLName()) })
	}
	if rank {
		p.w.WriteByte(')')
		p.alias("__gj_ranked")
		p.renderPage(n)
	}
}

func (p *warehouseRelationPlan) renderPage(n *warehouseSelection) {
	offset := n.Paging.Offset > 0 || n.Paging.OffsetVar != ""
	if !offset && n.Paging.NoLimit && !n.Singular {
		return
	}
	p.w.WriteString(" WHERE ")
	if offset {
		p.quoted(dialect.WarehouseRowOrder)
		p.w.WriteString(" > ")
		p.renderOffset(n)
		if n.Paging.NoLimit && !n.Singular {
			return
		}
		p.w.WriteString(" AND ")
	}
	p.quoted(dialect.WarehouseRowOrder)
	if offset {
		p.w.WriteString(" - ")
		p.renderOffset(n)
	}
	p.w.WriteString(" <= ")
	switch {
	case n.Singular:
		p.w.WriteByte('1')
	case n.Paging.LimitVar != "":
		p.AddParam(dialect.Param{Name: n.Paging.LimitVar, Type: "integer", Max: n.Paging.Limit})
	default:
		p.w.WriteString(strconv.Itoa(int(n.Paging.Limit)))
	}
}

func (p *warehouseRelationPlan) renderOffset(n *warehouseSelection) {
	if n.Paging.OffsetVar != "" {
		p.AddParam(dialect.Param{Name: n.Paging.OffsetVar, Type: "integer"})
	} else {
		p.w.WriteString(strconv.Itoa(int(n.Paging.Offset)))
	}
}

func (p *warehouseRelationPlan) renderPayload(n *warehouseSelection) {
	p.columnScope = n.Ti
	rowAlias := warehouseAlias(n.Table, n.ID)
	scalarAlias := warehouseAlias("__sr", n.ID)
	jsonAlias := warehouseAlias("__sj", n.ID)
	ordered := p.needsJSONRowOrder(n.Select)
	groupPayload := !n.Singular || len(n.keys) > 0
	if groupPayload {
		p.w.WriteString("SELECT ")
		if n.Singular {
			p.json.RenderJSONSingularGroup(p.compilerContext, jsonAlias)
		} else {
			p.dialect.RenderJSONPlural(p.compilerContext, n.Select)
		}
		p.alias("json")
		p.projectKeys(n, jsonAlias)
		p.w.WriteString(" FROM (")
	}
	p.w.WriteString("SELECT ")
	p.json.RenderJSONObject(p.compilerContext, n.Select)
	p.alias("json")
	p.projectKeys(n, scalarAlias)
	if ordered {
		p.w.WriteString(", ")
		p.ref(scalarAlias, dialect.WarehouseRowOrder)
	}
	p.w.WriteString(" FROM (SELECT ")
	count := p.renderSelectedColumns(n.Select)
	for _, id := range n.Children {
		if child := p.byID[id]; child != nil {
			if count != 0 {
				p.w.WriteString(", ")
			}
			p.renderValue(child)
			p.alias(child.FieldName)
			count++
		}
	}
	if count == 0 {
		p.w.WriteString("NULL")
	}
	p.projectKeys(n, rowAlias)
	if ordered {
		p.w.WriteString(", ")
		p.ref(rowAlias, dialect.WarehouseRowOrder)
	}
	p.w.WriteString(" FROM ")
	p.quoted(p.name(n, "rows"))
	p.alias(rowAlias)
	for _, id := range n.Children {
		if child := p.byID[id]; child != nil {
			p.joinPayload(child, rowAlias)
		}
	}
	p.w.WriteByte(')')
	p.alias(scalarAlias)
	if groupPayload {
		p.w.WriteByte(')')
		p.alias(jsonAlias)
		if len(n.keys) > 0 {
			p.w.WriteString(" GROUP BY ")
			p.eachKey(n, func(i int, _ sdata.DBColumn) { p.ref(jsonAlias, warehouseParentKey(i)) })
		}
	}
}

func (p *warehouseRelationPlan) renderEmptyAggregate(n *warehouseSelection) {
	p.columnScope = n.Ti
	p.w.WriteString("SELECT ")
	object := func() { p.json.RenderJSONObject(p.compilerContext, n.Select) }
	if n.Singular {
		object()
	} else {
		p.json.RenderJSONSingletonArray(p.compilerContext, object)
	}
	p.alias("json")
	p.w.WriteString(" FROM (SELECT ")
	p.renderBaseColumns(n.Select)
	p.w.WriteString(", 1 AS ")
	p.quoted(dialect.WarehouseRowOrder)
	p.renderFrom(n.Select)
	p.w.WriteString(" WHERE 1 = 0)")
	p.alias(warehouseAlias("__sr", n.ID))
	p.renderPage(n)
}

func (p *warehouseRelationPlan) renderValue(n *warehouseSelection) {
	if n.FieldFilter.Exp != nil && !n.Singular {
		p.w.WriteString("CASE WHEN ")
		p.renderExpForSel(n.Select, n.FieldFilter.Exp, false)
		p.w.WriteString(" THEN ")
	}
	if n.emptyAggregate || !n.Singular {
		p.w.WriteString("COALESCE(")
	}
	p.ref(p.name(n, "payload"), "json")
	if n.emptyAggregate {
		p.w.WriteString(", ")
		p.ref(p.name(n, "empty"), "json")
	}
	if !n.Singular {
		p.w.WriteString(", ")
		p.json.RenderEmptyJSONArray(p.compilerContext)
	}
	if n.emptyAggregate || !n.Singular {
		p.w.WriteByte(')')
	}
	if n.FieldFilter.Exp != nil && !n.Singular {
		p.w.WriteString(" ELSE NULL END")
	}
}

func (p *warehouseRelationPlan) joinPayload(n *warehouseSelection, parentAlias string) {
	name := p.name(n, "payload")
	p.w.WriteString(" LEFT JOIN ")
	p.quoted(name)
	p.w.WriteString(" ON ")
	for i, col := range n.keys {
		if i != 0 {
			p.w.WriteString(" AND ")
		}
		p.ref(parentAlias, col.SQLName())
		p.w.WriteString(" = ")
		p.ref(name, warehouseParentKey(i))
	}
	if len(n.keys) == 0 {
		p.w.WriteString("1 = 1")
	}
	if n.emptyAggregate {
		p.w.WriteString(" LEFT JOIN ")
		p.quoted(p.name(n, "empty"))
		p.w.WriteString(" ON 1 = 1")
	}
}

func (p *warehouseRelationPlan) eachKey(n *warehouseSelection, write func(int, sdata.DBColumn)) {
	for i, col := range n.keys {
		if i != 0 {
			p.w.WriteString(", ")
		}
		write(i, col)
	}
}

func (p *warehouseRelationPlan) projectKeys(n *warehouseSelection, alias string) {
	for i := range n.keys {
		p.w.WriteString(", ")
		p.ref(alias, warehouseParentKey(i))
	}
}

func (p *warehouseRelationPlan) cte(n *warehouseSelection, kind string) {
	p.quoted(p.name(n, kind))
	p.w.WriteString(" AS (")
}

func (p *warehouseRelationPlan) name(n *warehouseSelection, kind string) string {
	return warehouseAlias("__gj_"+kind, n.ID)
}

func (p *warehouseRelationPlan) ref(alias, col string) {
	p.quoted(alias)
	p.w.WriteByte('.')
	p.quoted(col)
}

func warehouseAlias(prefix string, id int32) string { return prefix + "_" + strconv.Itoa(int(id)) }
func warehouseParentKey(i int) string               { return "__gj_parent_" + strconv.Itoa(i) }
