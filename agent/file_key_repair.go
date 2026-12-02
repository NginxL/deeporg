package agent

import (
	"context"
	"fmt"
	"strings"
)

// maxListedFileKeys bounds the key list a miss reports. A file source can hold
// far more objects than a model can read, and the point of the list is to name
// the vocabulary, not to enumerate the bucket.
const maxListedFileKeys = 24

// fileRootKeyRead is one root selection reading a file source by key, and the
// literal key it asked for.
type fileRootKeyRead struct {
	root string
	key  string
}

// fileRootKeyReads finds the root fields of a read that fetch one object by
// key. Only depth-1 roots with a literal key argument qualify; a key supplied
// through a variable is left alone.
func fileRootKeyReads(query string, args map[string]any) []fileRootKeyRead {
	clean := graphQLStructure(query)
	lower := strings.ToLower(clean)
	var out []fileRootKeyRead
	for _, root := range QueryRootFields(query) {
		target := strings.ToLower(strings.TrimSpace(root))
		if target == "" {
			continue
		}
		for offset := 0; offset < len(lower); {
			relative := strings.Index(lower[offset:], target)
			if relative < 0 {
				break
			}
			start := offset + relative
			end := start + len(target)
			offset = end
			if (start > 0 && isGraphQLNameContinue(lower[start-1])) || (end < len(lower) && isGraphQLNameContinue(lower[end])) {
				continue
			}
			open := skipGraphQLSpace(clean, end)
			if open >= len(clean) || clean[open] != '(' {
				continue
			}
			close := matchingGraphQLDelimiter(clean, open, '(', ')')
			if close < 0 {
				continue
			}
			read := fileRootKeyRead{root: root}
			if span, ok := graphQLStringFieldSpans(query[open+1 : close])["key"]; ok {
				read.key = span.value
			} else if span, ok := whereKeyEqualitySpan(query, clean, open+1, close); ok {
				// The same miss arrives as a where filter — half the recorded
				// SLA queries wrote where: { key: { eq: ... } } — and the
				// bridge answers both forms with the same silent empty list.
				read.key = span.value
			}
			if strings.TrimSpace(read.key) == "" {
				continue
			}
			out = append(out, read)
			break
		}
	}
	return out
}

// whereKeyEqualitySpan finds the literal of a where: { key: { eq: "..." } }
// filter directly under a root's arguments, returning its span in the original
// query. Only the direct form
// is recognized; a key buried under and/or composition stays untouched.
func whereKeyEqualitySpan(query, clean string, start, end int) (stringLiteralSpan, bool) {
	whereOpen, whereClose, ok := namedObjectSpan(clean, start, end, "where")
	if !ok {
		return stringLiteralSpan{}, false
	}
	keyOpen, keyClose, ok := namedObjectSpan(clean, whereOpen+1, whereClose, "key")
	if !ok {
		return stringLiteralSpan{}, false
	}
	span, ok := graphQLStringFieldSpans(query[keyOpen+1 : keyClose])["eq"]
	if !ok {
		return stringLiteralSpan{}, false
	}
	return stringLiteralSpan{value: span.value, start: keyOpen + 1 + span.start, end: keyOpen + 1 + span.end}, true
}

// namedObjectSpan locates `name: { ... }` inside [start,end) of the blanked
// query, returning the braces' offsets.
func namedObjectSpan(clean string, start, end int, name string) (int, int, bool) {
	lower := strings.ToLower(clean[start:end])
	for offset := 0; offset < len(lower); {
		relative := strings.Index(lower[offset:], name)
		if relative < 0 {
			return 0, 0, false
		}
		fieldStart := start + offset + relative
		fieldEnd := fieldStart + len(name)
		offset += relative + len(name)
		if (fieldStart > start && isGraphQLNameContinue(clean[fieldStart-1])) || (fieldEnd < end && isGraphQLNameContinue(clean[fieldEnd])) {
			continue
		}
		colon := skipGraphQLSpace(clean, fieldEnd)
		if colon >= end || clean[colon] != ':' {
			continue
		}
		open := skipGraphQLSpace(clean, colon+1)
		if open >= end || clean[open] != '{' {
			continue
		}
		close := matchingGraphQLDelimiter(clean, open, '{', '}')
		if close <= open || close > end {
			continue
		}
		return open, close, true
	}
	return 0, 0, false
}

// rootReturnedNothing reports whether a root came back with no rows. A file
// key miss is not an engine error — the bridge returns an empty list, exactly
// as a row-level filter that matched nothing would.
func rootReturnedNothing(out any, root string) bool {
	data, ok := normalizeValue(mapValue(normalizeValue(out))["data"]).(map[string]any)
	if !ok {
		return false
	}
	value, present := data[root]
	if !present {
		return false
	}
	switch typed := normalizeValue(value).(type) {
	case nil:
		return true
	case []any:
		return len(typed) == 0
	case map[string]any:
		return len(typed) == 0
	default:
		return false
	}
}

// fileSourceKeys lists the keys a file source actually holds, by running the
// listing read the source's own catalog card documents. The call is local — a
// filesystem walk behind the same engine — so it costs no provider traffic.
func (r *protocolRuntime) fileSourceKeys(ctx context.Context, root string) []string {
	if r == nil || r.base == nil {
		return nil
	}
	if cached, ok := r.state.fileSourceKeys[root]; ok {
		return cached
	}
	var keys []string
	out, err := r.base.ExecuteGraphQL(ctx, map[string]any{
		"query": fmt.Sprintf("query { %s(prefix: \"\", limit: %d) { key } }", root, maxListedFileKeys+1),
	})
	if err == nil && !executionFailed(out) {
		if data, ok := normalizeValue(mapValue(normalizeValue(out))["data"]).(map[string]any); ok {
			rows, _ := normalizeValue(data[root]).([]any)
			for _, row := range rows {
				if key := strings.TrimSpace(stringFromMap(mapValue(normalizeValue(row)), "key")); key != "" {
					keys = append(keys, key)
				}
			}
		}
	}
	if r.state.fileSourceKeys == nil {
		r.state.fileSourceKeys = map[string][]string{}
	}
	r.state.fileSourceKeys[root] = keys
	return keys
}

// fileKeyMiss reports a read that asked a file source for a key it does not
// have, naming the keys the source holds.
//
// The bridge answers a missing key with an empty list and no error, which is
// right for a row filter and wrong for an identity lookup: the caller cannot
// tell "no such object" from "the object is empty". Every SLA episode in run r4
// guessed docs/support-sla.md — a path that exists nowhere in this repo — got
// silence, and answered from the model's own knowledge instead. One of them
// scored a full pass with a fabricated figure.
//
// The caller throws it: executor code is straight-line JavaScript, so an
// exception is the one thing guaranteed to be read. It names the keys that
// exist and stops there. A rewritten read with the nearest key spliced in, to
// "execute exactly as given", used to ride along; across 3,729 benchmark
// episodes (2026-12-02) it never fired.
func (r *protocolRuntime) fileKeyMiss(ctx context.Context, query string, args map[string]any, out any) (string, bool) {
	for _, read := range fileRootKeyReads(query, args) {
		if !rootReturnedNothing(out, read.root) {
			continue
		}
		keys := r.fileSourceKeys(ctx, read.root)
		if len(keys) == 0 {
			continue
		}
		known := map[string]bool{}
		for _, key := range keys {
			known[key] = true
		}
		if known[read.key] {
			// The key exists and the read still came back empty — a where
			// clause or a paging offset excluded it. Not a vocabulary problem.
			continue
		}
		return fmt.Sprintf("%s has no object with key %q; the keys it holds are: %s",
			read.root, read.key, strings.Join(boundedKeyList(keys), ", ")), true
	}
	return "", false
}

func boundedKeyList(keys []string) []string {
	if len(keys) <= maxListedFileKeys {
		return keys
	}
	out := append([]string(nil), keys[:maxListedFileKeys]...)
	return append(out, fmt.Sprintf("(%d more)", len(keys)-maxListedFileKeys))
}
