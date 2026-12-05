package api

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strings"
)

// User is an account of a wiki (list=users). JSON names follow the MediaWiki
// API. Registration is nil when the wiki does not know it, as for some old
// accounts. Block fields are set while the user is blocked; BlockExpiry is
// "infinite" for a block with no end.
type User struct {
	UserID           int      `json:"userid"`
	Name             string   `json:"name"`
	EditCount        int      `json:"editcount"`
	Registration     *string  `json:"registration"`
	Groups           []string `json:"groups"`
	BlockID          int      `json:"blockid,omitempty"`
	BlockedBy        string   `json:"blockedby,omitempty"`
	BlockedTimestamp string   `json:"blockedtimestamp,omitempty"`
	BlockExpiry      string   `json:"blockexpiry,omitempty"`
	BlockReason      string   `json:"blockreason,omitempty"`
	BlockPartial     bool     `json:"blockpartial,omitempty"`
	BlockNoCreate    bool     `json:"blocknocreate,omitempty"`
	// Missing is a valid name with no account; Invalid is a name that cannot
	// be a user name, which the API also says of an IP address.
	Missing bool `json:"missing,omitempty"`
	Invalid bool `json:"invalid,omitempty"`
}

// Users looks up accounts by name, at most 50 at a time, in the order the
// wiki gives them. Names are normalized by the wiki: Jane_Doe is Jane Doe.
func (c *Client) Users(ctx context.Context, names []string) ([]User, error) {
	if len(names) > 50 {
		return nil, fmt.Errorf("too many user names: %d, at most 50", len(names))
	}
	for _, n := range names {
		if strings.Contains(n, "|") {
			return nil, fmt.Errorf("invalid user name %q", n)
		}
	}
	params := url.Values{
		"action": {"query"}, "list": {"users"}, "ususers": {strings.Join(names, "|")},
		"usprop": {"registration|editcount|groups|blockinfo"},
	}
	var result struct {
		Query struct {
			Users []User `json:"users"`
		} `json:"query"`
	}
	if err := c.request(ctx, http.MethodGet, params, &result); err != nil {
		return nil, err
	}
	for i := range result.Query.Users {
		if result.Query.Users[i].Groups == nil {
			result.Query.Users[i].Groups = []string{}
		}
	}
	return result.Query.Users, nil
}
