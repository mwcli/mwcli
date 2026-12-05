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
// "infinite" for a block with no end. When several blocks apply, the wiki may
// give no BlockID and list each block in BlockComponents; use Blocked.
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
	BlockComponents  []Block  `json:"blockcomponents,omitempty"`
	// Missing is a valid name with no account; Invalid is a name that cannot
	// be a user name, which the API also says of an IP address.
	Missing bool `json:"missing,omitempty"`
	Invalid bool `json:"invalid,omitempty"`
}

// Block is one of several blocks that apply to a user.
type Block struct {
	BlockID          int    `json:"blockid"`
	BlockedBy        string `json:"blockedby"`
	BlockedTimestamp string `json:"blockedtimestamp"`
	BlockExpiry      string `json:"blockexpiry"`
	BlockReason      string `json:"blockreason"`
	BlockPartial     bool   `json:"blockpartial"`
	BlockNoCreate    bool   `json:"blocknocreate"`
}

// Blocked reports whether a block applies to u: one block with its ID, or
// several in BlockComponents.
func (u User) Blocked() bool {
	return u.BlockID != 0 || len(u.BlockComponents) > 0 || u.BlockExpiry != ""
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
