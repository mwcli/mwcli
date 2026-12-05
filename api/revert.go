package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
)

// ErrUndoFailed means later edits changed the same lines, so the wiki could
// not undo the revision on its own.
var ErrUndoFailed = errors.New("the revision cannot be undone because later edits conflict with it")

// UndoOptions are the options of Undo besides the page and revision.
type UndoOptions struct {
	// Summary replaces the wiki's own summary, which names the revision and
	// its author.
	Summary string
	// Minor marks the edit minor; Bot marks it a bot edit.
	Minor, Bot bool
}

// RevisionTitle returns the title of the page a revision belongs to. Unlike
// RevisionByID it reads no text, so it works for a revision whose text is
// hidden.
func (c *Client) RevisionTitle(ctx context.Context, revid int) (string, error) {
	var result struct {
		Query struct {
			BadRevIDs map[string]json.RawMessage `json:"badrevids"`
			Pages     []struct {
				Title string `json:"title"`
			} `json:"pages"`
		} `json:"query"`
	}
	if err := c.request(ctx, http.MethodGet, url.Values{"action": {"query"}, "revids": {strconv.Itoa(revid)}}, &result); err != nil {
		return "", err
	}
	if len(result.Query.BadRevIDs) > 0 || len(result.Query.Pages) != 1 || result.Query.Pages[0].Title == "" {
		return "", fmt.Errorf("%w: revision %d", ErrMissingRevision, revid)
	}
	return result.Query.Pages[0].Title, nil
}

// Undo saves a new revision of title that takes out the changes of revision
// revid, keeping later edits. The result's NoChange is true when there was
// nothing left to undo.
func (c *Client) Undo(ctx context.Context, title string, revid int, opts UndoOptions) (*EditResult, error) {
	token, err := c.TokenOf(ctx, "csrf")
	if err != nil {
		return nil, err
	}
	form := url.Values{"action": {"edit"}, "assert": {"user"}, "nocreate": {"1"}, "title": {title}, "undo": {strconv.Itoa(revid)}, "summary": {opts.Summary}, "token": {token}}
	if opts.Minor {
		form.Set("minor", "1")
	}
	if opts.Bot {
		form.Set("bot", "1")
	}
	var result struct {
		Edit struct {
			Result   string `json:"result"`
			Title    string `json:"title"`
			NoChange bool   `json:"nochange"`
		} `json:"edit"`
	}
	err = c.request(ctx, http.MethodPost, form, &result)
	var ae *APIError
	if errors.As(err, &ae) {
		switch ae.Code {
		case "missingtitle":
			return nil, fmt.Errorf("%w: %s", ErrMissingPage, title)
		case "nosuchrevid":
			return nil, fmt.Errorf("%w: revision %d", ErrMissingRevision, revid)
		case "undofailure":
			return nil, fmt.Errorf("%w: revision %d of %s", ErrUndoFailed, revid, title)
		}
	}
	if err != nil {
		return nil, err
	}
	if result.Edit.Result != "Success" {
		return nil, fmt.Errorf("undo did not succeed (result: %q)", result.Edit.Result)
	}
	return &EditResult{Title: result.Edit.Title, NoChange: result.Edit.NoChange}, nil
}

// ErrNotLatestAuthor means the latest revision of the page is not by the
// user whose edits were to be rolled back.
var ErrNotLatestAuthor = errors.New("the latest revision is not by that user")

// ErrOnlyAuthor means every revision of the page is by the user, so there is
// no earlier revision to go back to.
var ErrOnlyAuthor = errors.New("every revision of the page is by that user")

// RollbackOptions are the options of Rollback besides the page and user.
type RollbackOptions struct {
	// Summary replaces the wiki's own summary.
	Summary string
	// Bot marks the rollback and the edits it reverts as bot edits, which
	// needs the markbotedits right.
	Bot bool
}

// RollbackResult is the outcome of a rollback.
type RollbackResult struct {
	Title string
	// RevID is the new revision, OldRevID the latest revision by the user
	// and LastRevID the revision the page went back to.
	RevID, OldRevID, LastRevID int
}

// Rollback reverts the latest edits of title by user, back to the last
// revision by someone else. It fails with ErrNotLatestAuthor when the latest
// revision is by someone else and with ErrOnlyAuthor when there is no one
// else's revision.
func (c *Client) Rollback(ctx context.Context, title, user string, opts RollbackOptions) (*RollbackResult, error) {
	token, err := c.TokenOf(ctx, "rollback")
	if err != nil {
		return nil, err
	}
	form := url.Values{"action": {"rollback"}, "assert": {"user"}, "title": {title}, "user": {user}, "token": {token}}
	if opts.Summary != "" {
		form.Set("summary", opts.Summary)
	}
	if opts.Bot {
		form.Set("markbot", "1")
	}
	var result struct {
		Rollback struct {
			Title     string `json:"title"`
			RevID     int    `json:"revid"`
			OldRevID  int    `json:"old_revid"`
			LastRevID int    `json:"last_revid"`
		} `json:"rollback"`
	}
	err = c.request(ctx, http.MethodPost, form, &result)
	var ae *APIError
	if errors.As(err, &ae) {
		switch ae.Code {
		case "missingtitle":
			return nil, fmt.Errorf("%w: %s", ErrMissingPage, title)
		case "alreadyrolled":
			return nil, fmt.Errorf("%w: %s", ErrNotLatestAuthor, title)
		case "onlyauthor":
			return nil, fmt.Errorf("%w: %s", ErrOnlyAuthor, title)
		}
	}
	if err != nil {
		return nil, err
	}
	r := result.Rollback
	return &RollbackResult{Title: r.Title, RevID: r.RevID, OldRevID: r.OldRevID, LastRevID: r.LastRevID}, nil
}
