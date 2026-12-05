package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestListPagesExternalLink(t *testing.T) {
	var seen []url.Values
	paraminfo := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		w.Header().Set("Content-Type", "application/json")
		if r.Form.Get("action") == "paraminfo" {
			paraminfo++
			_ = json.NewEncoder(w).Encode(map[string]any{"paraminfo": map[string]any{"modules": []any{map[string]any{"parameters": []any{
				map[string]any{"name": "query", "type": "string"},
				map[string]any{"name": "protocol", "type": []string{"", "http", "https", "mailto", "tel"}},
			}}}}})
			return
		}
		seen = append(seen, r.Form)
		// Each page has two matching links, given in separate rows.
		all := []any{
			map[string]any{"pageid": 1, "ns": 0, "title": "A"},
			map[string]any{"pageid": 1, "ns": 0, "title": "A"},
			map[string]any{"pageid": 2, "ns": 0, "title": "B"},
			map[string]any{"pageid": 2, "ns": 0, "title": "B"},
			map[string]any{"pageid": 3, "ns": 4, "title": "Project:C"},
		}
		start, n := 0, 2
		fmt.Sscan(r.Form.Get("euoffset"), &start)
		fmt.Sscan(r.Form.Get("eulimit"), &n)
		end := min(start+min(n, 2), len(all))
		resp := map[string]any{"query": map[string]any{"exturlusage": all[start:end]}}
		if end < len(all) {
			resp["continue"] = map[string]any{"euoffset": fmt.Sprint(end), "continue": "-||"}
		}
		_ = json.NewEncoder(w).Encode(resp)
	}))
	defer srv.Close()
	c, err := New(srv.URL + "/w/api.php")
	require.NoError(t, err)
	ctx := context.Background()

	pages, err := c.ListPages(ctx, ListOptions{Source: ExternalLink, Value: "*.example.org/docs", Limit: 30})
	require.NoError(t, err)
	assert.Equal(t, []PageRef{{Title: "A", PageID: 1}, {Title: "B", PageID: 2}, {Title: "Project:C", PageID: 3, NS: 4}}, pages, "each page once")
	first := seen[0]
	assert.Equal(t, "*.example.org/docs", first.Get("euquery"))
	assert.False(t, first.Has("euprotocol"), "without a scheme the wiki searches http and https")
	assert.Equal(t, "ids|title", first.Get("euprop"))
	assert.Zero(t, paraminfo, "a query with no colon needs no protocols")

	seen = nil
	pages, err = c.ListPages(ctx, ListOptions{Source: ExternalLink, Value: "HTTPS://example.org/a b", Limit: 2})
	require.NoError(t, err)
	assert.Equal(t, []string{"A", "B"}, []string{pages[0].Title, pages[1].Title}, "the limit counts pages, not links")
	assert.Len(t, pages, 2)
	assert.Equal(t, "https", seen[0].Get("euprotocol"))
	assert.Equal(t, "example.org/a b", seen[0].Get("euquery"))

	ns := 4
	for _, c2 := range []struct{ value, protocol, query string }{
		{"mailto:a@example.org", "mailto", "a@example.org"},
		{"Tel:+1-555-0100", "tel", "+1-555-0100"},
		{"example.org:8080/wiki", "", "example.org:8080/wiki"},
		{"*.example.org:8080", "", "*.example.org:8080"},
		{"localhost:8080?a=b", "", "localhost:8080?a=b"},
		{"example.org/wiki/Help:Edit", "", "example.org/wiki/Help:Edit"},
		{"[2001:db8::1]:8080/a", "", "[2001:db8::1]:8080/a"},
	} {
		seen = nil
		_, err = c.ListPages(ctx, ListOptions{Source: ExternalLink, Value: c2.value, Namespace: &ns, Limit: 1})
		require.NoError(t, err, c2.value)
		assert.Equal(t, c2.protocol, seen[0].Get("euprotocol"), c2.value)
		assert.Equal(t, c2.query, seen[0].Get("euquery"), c2.value)
		assert.Equal(t, "4", seen[0].Get("eunamespace"))
	}

	for _, v := range []string{"foo://example.org", "foo:example@example.org", "foo:8080x", "foo:"} {
		seen = nil
		_, err = c.ListPages(ctx, ListOptions{Source: ExternalLink, Value: v, Limit: 1})
		assert.ErrorContains(t, err, `the wiki has no external links with protocol "foo"; it has http, https, mailto, tel`, v)
		assert.Empty(t, seen, "an unknown protocol is not searched as http and https: %s", v)
	}
	for _, v := range []string{"", " ", "https://", "mailto:"} {
		_, err = c.ListPages(ctx, ListOptions{Source: ExternalLink, Value: v, Limit: 1})
		assert.Error(t, err, v)
	}
	_, err = c.ListPages(ctx, ListOptions{Source: ExternalLink, Value: "example.org", Limit: 1, FilterRedirects: "redirects"})
	assert.Error(t, err)
}
