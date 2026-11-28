package openapi

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"strings"
)

func (c *Caller) callPages(ctx context.Context, p CallParams) ([]byte, error) {
	first, err := c.buildURL(p)
	if err != nil {
		return nil, err
	}
	origin, err := url.Parse(first)
	if err != nil || origin.Host == "" || origin.User != nil || (origin.Scheme != "https" && origin.Scheme != "http") {
		return nil, fmt.Errorf("openapi: invalid pagination URL for %s", c.op.OperationID)
	}
	if p.RequestID == "" {
		p.RequestID = NewRequestID()
	}
	remaining := c.op.MaxResponseBytes
	if remaining <= 0 {
		remaining = DefaultMaxResponseBytes
	}
	visited := make(map[string]bool)
	rows := make([]json.RawMessage, 0)
	target := origin
	for range c.op.MaxPages {
		address := target.String()
		if visited[address] {
			return nil, fmt.Errorf("openapi: %s repeated a pagination URL", c.op.OperationID)
		}
		visited[address] = true
		result, err := c.callURL(ctx, p, address, false)
		if err != nil {
			return nil, err
		}
		remaining -= result.ResponseBytes
		if remaining < 0 {
			return nil, fmt.Errorf("openapi: %s paginated response exceeds max_response_bytes", c.op.OperationID)
		}
		list, err := stripResultPath(result.Body, c.op.ResultPath)
		if err != nil {
			return nil, fmt.Errorf("openapi: %s read paginated result_path: %w", c.op.OperationID, err)
		}
		var page []json.RawMessage
		if err := json.Unmarshal(list, &page); err != nil || page == nil {
			return nil, fmt.Errorf("openapi: %s expected a JSON array at result_path", c.op.OperationID)
		}
		rows = append(rows, page...)

		next, err := lookupResultPath(result.Body, c.op.NextPagePath, true)
		if err != nil {
			return nil, fmt.Errorf("openapi: %s read next_page_path: %w", c.op.OperationID, err)
		}
		var link string
		if len(next) != 0 && json.Unmarshal(next, &link) != nil {
			return nil, fmt.Errorf("openapi: %s expected a URL at next_page_path", c.op.OperationID)
		}
		if link == "" {
			return json.Marshal(rows)
		}
		target, err = target.Parse(link)
		if err != nil || target.Opaque != "" || target.User != nil || target.Fragment != "" ||
			target.Scheme != origin.Scheme || !strings.EqualFold(target.Host, origin.Host) {
			return nil, fmt.Errorf("openapi: %s next_page_path must stay on the configured HTTP origin", c.op.OperationID)
		}
	}
	return nil, fmt.Errorf("openapi: %s pagination exceeded max_pages (%d)", c.op.OperationID, c.op.MaxPages)
}
