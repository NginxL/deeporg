package qcode_test

import (
	"strings"
	"testing"

	"github.com/dosco/graphjin/core/v3/internal/qcode"
)

// A null literal under eq/neq, or as a bare column value, is a null check.
// It compiles to the same expression is_null writes.
func TestWhereNullLiteralIsANullCheck(t *testing.T) {
	compiler, err := qcode.NewCompiler(dbs, qcode.Config{})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		where string
		val   string
	}{
		{`{ email: { neq: null } }`, "false"},
		{`{ email: { not_equals: null } }`, "false"},
		{`{ email: { eq: null } }`, "true"},
		{`{ email: { _eq: null } }`, "true"},
		{`{ email: null }`, "true"},
		{`{ email: { is_null: false } }`, "false"},
	} {
		qc, err := compiler.Compile([]byte(`query { users(where: `+tc.where+`) { id } }`), nil, "user", "")
		if err != nil {
			t.Fatalf("%s: %v", tc.where, err)
		}
		ex := qc.Selects[0].Where.Exp
		if ex == nil || ex.Op != qcode.OpIsNull || ex.Right.Val != tc.val || ex.Right.ValType != qcode.ValBool {
			t.Fatalf("%s: want is_null %s, got %+v", tc.where, tc.val, ex)
		}
	}
}

func TestWhereAggregateOperandNamesTwoStepRepair(t *testing.T) {
	compiler, err := qcode.NewCompiler(dbs, qcode.Config{})
	if err != nil {
		t.Fatal(err)
	}
	_, err = compiler.Compile([]byte(`query { users(where: { id: { gte: { max: id } } }) { id } }`), nil, "user", "")
	if err == nil {
		t.Fatal("expected embedded aggregate operand to fail")
	}
	for _, want := range []string{"first query `max_id`", "returned literal"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("missing %q in repair: %v", want, err)
		}
	}
}

func TestWhereLiteralComparisonStillCompiles(t *testing.T) {
	compiler, err := qcode.NewCompiler(dbs, qcode.Config{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := compiler.Compile([]byte(`query { users(where: { id: { gte: 10 } }) { id } }`), nil, "user", ""); err != nil {
		t.Fatalf("literal comparison regressed: %v", err)
	}
}
