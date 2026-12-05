package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
)

// LogEvent is one entry of a wiki's logs (list=logevents). JSON names follow
// the MediaWiki API. Params keeps the type-specific details as the API gave
// them; it is null when the API gave none, such as for a hidden action.
type LogEvent struct {
	LogID         int             `json:"logid"`
	Type          string          `json:"type"`
	Action        string          `json:"action"`
	Title         string          `json:"title"`
	NS            int             `json:"ns"`
	PageID        int             `json:"pageid"`
	LogPage       int             `json:"logpage"`
	RevID         int             `json:"revid"`
	User          string          `json:"user"`
	Timestamp     string          `json:"timestamp"`
	Comment       string          `json:"comment"`
	Params        json.RawMessage `json:"params"`
	Tags          []string        `json:"tags"`
	ActionHidden  bool            `json:"actionhidden"`
	UserHidden    bool            `json:"userhidden"`
	CommentHidden bool            `json:"commenthidden"`
}

// LogOptions picks the entries LogEvents lists. Type is a log type such as
// delete; Action is a type and action such as delete/restore, and is used
// instead of Type when set. The wiki checks both.
type LogOptions struct {
	Type   string
	Action string
	// User is who made the entries.
	User string
	// Title is the page the entries are about.
	Title string
	// Namespace limits the entries to one namespace when not nil.
	Namespace *int
	Limit     int
}

// LogEvents lists log entries, newest first.
func (c *Client) LogEvents(ctx context.Context, opts LogOptions) ([]LogEvent, error) {
	events := []LogEvent{}
	if opts.Limit <= 0 {
		return events, nil
	}
	params := url.Values{
		"action": {"query"}, "list": {"logevents"},
		"leprop":  {"ids|title|type|user|timestamp|comment|details|tags"},
		"lelimit": {fmt.Sprint(min(opts.Limit, 500))},
	}
	if opts.Action != "" {
		params.Set("leaction", opts.Action)
	} else if opts.Type != "" {
		params.Set("letype", opts.Type)
	}
	if opts.User != "" {
		params.Set("leuser", opts.User)
	}
	if opts.Title != "" {
		params.Set("letitle", opts.Title)
	}
	if opts.Namespace != nil {
		params.Set("lenamespace", fmt.Sprint(*opts.Namespace))
	}
	for body, err := range c.Paginate(ctx, http.MethodGet, params) {
		if err != nil {
			return nil, err
		}
		var result struct {
			Query struct {
				LogEvents []LogEvent `json:"logevents"`
			} `json:"query"`
		}
		if err := json.Unmarshal(body, &result); err != nil {
			return nil, fmt.Errorf("decode API response: %w", err)
		}
		events = append(events, result.Query.LogEvents...)
		if len(events) >= opts.Limit {
			break
		}
		params.Set("lelimit", fmt.Sprint(min(opts.Limit-len(events), 500)))
	}
	if len(events) > opts.Limit {
		events = events[:opts.Limit]
	}
	for i := range events {
		if events[i].Tags == nil {
			events[i].Tags = []string{}
		}
	}
	return events, nil
}
