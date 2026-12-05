package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
)

// ErrAlreadyBlocked means the user is blocked already and the block was not
// replaced.
var ErrAlreadyBlocked = errors.New("user is already blocked")

// ErrNotBlocked means the user to unblock is not blocked.
var ErrNotBlocked = errors.New("user is not blocked")

// ErrMissingUser means no account has the name.
var ErrMissingUser = errors.New("user does not exist")

// BlockOptions are the choices of Block, named as in the API.
type BlockOptions struct {
	// Expiry is a time or duration such as 1 week, 2026-12-31 or infinite;
	// empty means infinite.
	Expiry string
	Reason string
	// NoCreate also stops account creation from the user's IP addresses,
	// AutoBlock blocks the last IP address the user used and any they try to
	// edit from, and NoEmail stops them from emailing other users.
	NoCreate, AutoBlock, NoEmail bool
	// AllowUserTalk lets the user still edit their own talk page.
	AllowUserTalk bool
	// Reblock replaces an existing block.
	Reblock bool
}

// BlockResult is the block the wiki made.
type BlockResult struct {
	User   string
	ID     int
	Expiry string
}

// Block blocks a user or an IP address from editing. It fails with
// ErrAlreadyBlocked when they are blocked already, unless opts.Reblock.
func (c *Client) Block(ctx context.Context, user string, opts BlockOptions) (*BlockResult, error) {
	token, err := c.TokenOf(ctx, "csrf")
	if err != nil {
		return nil, err
	}
	expiry := opts.Expiry
	if expiry == "" {
		expiry = "infinite"
	}
	form := url.Values{"action": {"block"}, "assert": {"user"}, "user": {user}, "expiry": {expiry}, "reason": {opts.Reason}, "token": {token}}
	for k, on := range map[string]bool{"nocreate": opts.NoCreate, "autoblock": opts.AutoBlock, "noemail": opts.NoEmail, "allowusertalk": opts.AllowUserTalk, "reblock": opts.Reblock} {
		if on {
			form.Set(k, "1")
		}
	}
	var result struct {
		Block struct {
			User   string `json:"user"`
			ID     int    `json:"id"`
			Expiry string `json:"expiry"`
		} `json:"block"`
	}
	err = c.request(ctx, http.MethodPost, form, &result)
	var ae *APIError
	if errors.As(err, &ae) {
		switch ae.Code {
		case "alreadyblocked":
			return nil, fmt.Errorf("%w: %s", ErrAlreadyBlocked, user)
		case "nosuchuser":
			return nil, fmt.Errorf("%w: %s", ErrMissingUser, user)
		}
	}
	if err != nil {
		return nil, err
	}
	b := result.Block
	return &BlockResult{User: b.User, ID: b.ID, Expiry: b.Expiry}, nil
}

// Unblock lifts the block of a user or an IP address. It fails with
// ErrNotBlocked when they are not blocked. It returns the name the wiki
// unblocked.
func (c *Client) Unblock(ctx context.Context, user, reason string) (string, error) {
	token, err := c.TokenOf(ctx, "csrf")
	if err != nil {
		return "", err
	}
	form := url.Values{"action": {"unblock"}, "assert": {"user"}, "user": {user}, "reason": {reason}, "token": {token}}
	var result struct {
		Unblock struct {
			User string `json:"user"`
		} `json:"unblock"`
	}
	err = c.request(ctx, http.MethodPost, form, &result)
	var ae *APIError
	if errors.As(err, &ae) {
		switch ae.Code {
		case "cantunblock":
			return "", fmt.Errorf("%w: %s", ErrNotBlocked, user)
		case "nosuchuser":
			return "", fmt.Errorf("%w: %s", ErrMissingUser, user)
		}
	}
	if err != nil {
		return "", err
	}
	return result.Unblock.User, nil
}
