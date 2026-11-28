package redshift

import (
	"fmt"
	"regexp"
	"strings"
)

var nativeOrderedList = regexp.MustCompile(
	`(?i)LISTAGG\(JSON_SERIALIZE\(("[^"]+"\."json")\), ','\) WITHIN GROUP \(ORDER BY ("[^"]+"\."__gj_row_order")\)`)
var nativeInList = regexp.MustCompile(
	`(?i)\(SELECT CAST\(item AS ([A-Z0-9(), ]+)\) FROM \(SELECT JSON_PARSE\((\$[1-9][0-9]*)\) AS items\) AS input, UNNEST\(input.items\) AS values_\(item\)\)`)
var nativeDateAdd = regexp.MustCompile(`(?i)DATEADD\(day, -([0-9]+), GETDATE\(\)\)`)
var leaderTime = regexp.MustCompile(`(?i)'(?:[^']|'')*'|"(?:[^"]|"")*"|\bCURRENT_TIMESTAMP\b`)
var nativeFunctions = regexp.MustCompile(`(?i)'(?:[^']|'')*'|"(?:[^"]|"")*"|\b(?:OBJECT|JSON_PARSE|JSON_SERIALIZE|LISTAGG)\(`)

// The old inline renderer projected a parent alias from outside a child's
// derived tables. Match that emitted FROM/WHERE shape before DuckDB can
// decorrelate it. This is a guard for the compiler's SQL, not a SQL parser.
var inlineParentReference = regexp.MustCompile(`(?i)FROM "[^"]+"\."[^"]+" AS "([^"]+)" WHERE \(+(?:"[^"]+"\."[^"]+"\)+\s*=\s*\(+)?"([^".]+_[0-9]+)"\."[^"]+"`)

func rejectInlineParentReference(sql string) error {
	for _, match := range inlineParentReference.FindAllStringSubmatch(sql, -1) {
		if !strings.EqualFold(match[1], match[2]) {
			return fmt.Errorf("redshift simulator: unsupported outer reference in a nested query block")
		}
	}
	return nil
}

func rejectLeaderOnlyTime(sql string) error {
	for _, match := range leaderTime.FindAllString(sql, -1) {
		if strings.EqualFold(match, "CURRENT_TIMESTAMP") {
			return fmt.Errorf("redshift simulator: CURRENT_TIMESTAMP requires the leader node")
		}
	}
	return nil
}

// lowerNativeRead translates the Redshift functions DuckDB spells differently.
// Filters, joins, limits, and aggregation still execute in DuckDB over the seed.
func lowerNativeRead(sql string) string {
	sql = nativeDateAdd.ReplaceAllString(sql, "(CURRENT_TIMESTAMP - INTERVAL '$1' DAY)")
	sql = nativeOrderedList.ReplaceAllString(sql, "STRING_AGG(JSON_SERIALIZE($1), ',' ORDER BY $2)")
	sql = nativeInList.ReplaceAllStringFunc(sql, func(expr string) string {
		parts := nativeInList.FindStringSubmatch(expr)
		typ, bind := parts[1], parts[2]
		if strings.HasPrefix(strings.ToLower(typ), "decimal(") {
			// Casting JSON fractional tokens directly in DuckDB goes through
			// DOUBLE. Parsing decimal list text preserves the original scale.
			return "(SELECT item FROM UNNEST(CAST(" + bind + " AS " + typ + "[])) AS values_(item))"
		}
		return "(SELECT CAST(item AS " + typ + ") FROM UNNEST(CAST(" + bind + " AS JSON[])) AS values_(item))"
	})
	sql = nativeFunctions.ReplaceAllStringFunc(sql, func(token string) string {
		switch strings.ToUpper(token) {
		case "OBJECT(":
			return "json_object("
		case "JSON_PARSE(":
			return "json("
		case "JSON_SERIALIZE(":
			return "_gj_rs_serialize("
		case "LISTAGG(":
			return "string_agg("
		default:
			return token
		}
	})
	sql = replaceFoldAll(sql, `"public".`, "")
	return replaceFoldAll(sql, `"json"FROM`, `"json" FROM`)
}
