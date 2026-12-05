// Package log implements `mw log`.
package log

import (
	"encoding/json"
	"fmt"
	"net/url"
	"strings"

	"github.com/MakeNowJust/heredoc"
	"github.com/mwcli/mwcli/api"
	"github.com/mwcli/mwcli/pkg/cmdutil"
	"github.com/spf13/cobra"
)

// NewCmdLog returns `mw log`.
func NewCmdLog(f *cmdutil.Factory) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "log <command>",
		Short: "Look at the logs of a wiki",
	}
	cmd.AddCommand(newCmdList(f))
	return cmd
}

// fields are the --json fields of `mw log list`, named as in the MediaWiki API.
var fields = []string{
	"logid", "type", "action", "title", "ns", "pageid", "logpage", "revid",
	"user", "timestamp", "comment", "params", "tags",
	"actionhidden", "userhidden", "commenthidden",
}

// maxComment is the most display cells of a comment shown on a terminal.
const maxComment = 50

// hidden stands for a value an administrator hid from the log.
const hidden = "(hidden)"

func newCmdList(f *cmdutil.Factory) *cobra.Command {
	var wiki, typ, user, title string
	var namespace, limit int
	var web bool
	var jsonFlags *cmdutil.JSONFlags
	cmd := &cobra.Command{
		Use:   "list",
		Short: "List log entries",
		Long: heredoc.Doc(`
			List the entries of the wiki's logs, newest first: time (UTC), type and
			action, who made the entry, the page it is about, details and comment.
			Details are shown for moves (the new title), blocks (the duration and
			flags) and protections carried over by a move (the old title); --json
			params gives the details of every entry as the wiki gives them. A value
			hidden on the wiki is shown as (hidden), and is true in the JSON fields
			actionhidden, userhidden and commenthidden. On a terminal the columns are
			aligned and long comments shortened; otherwise each line is the log ID,
			ISO 8601 time, type/action, user, page, details and comment, separated by
			tabs. Needs no login.

			--type takes a log type such as delete, block or move, or a type and
			action such as delete/restore. The type delete also has restorations;
			use delete/delete for deletions only. The wiki checks the types and
			actions it has.

			--user is who made the entries; --title is the page they are about. A
			user's blocks are entries about the user page: --type block --title
			User:Example.

			--web opens Special:Log with the same type, user and page. It takes no
			action, as Special:Log filters by groups of actions that the wiki sets up
			and that need not match one action, and no --namespace.
		`),
		Example: heredoc.Doc(`
			$ mw log list --type delete/delete --title 'Old page'
			$ mw log list --type block --title User:Example
			$ mw log list --user Example -L 100
			$ mw log list --type move --json title,params
			$ mw log list --type upload --web
		`),
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := jsonFlags.Validate(); err != nil {
				return err
			}
			if web && jsonFlags.Enabled() {
				return cmdutil.FlagErrorf("specify only one of --web and --json")
			}
			if limit < 1 {
				return cmdutil.FlagErrorf("invalid value for --limit: %d", limit)
			}
			opts := api.LogOptions{User: strings.TrimSpace(user), Title: strings.TrimSpace(title), Limit: limit}
			logType, action, err := parseType(typ)
			if err != nil {
				return err
			}
			if action != "" {
				if web {
					return cmdutil.FlagErrorf("--web takes --type TYPE without an action; Special:Log filters by groups of actions the wiki sets up, so list %s/%s without --web", logType, action)
				}
				opts.Action = logType + "/" + action
			} else {
				opts.Type = logType
			}
			if cmd.Flags().Changed("namespace") {
				if web {
					return cmdutil.FlagErrorf("--namespace is not supported with --web")
				}
				opts.Namespace = &namespace
			}
			ios := f.IOStreams
			cfg, err := f.Config()
			if err != nil {
				return err
			}
			t, err := f.Resolve(cmd.Context(), cfg, wiki)
			if err != nil {
				return err
			}
			if web {
				q := url.Values{"title": {"Special:Log"}}
				for k, v := range map[string]string{"type": logType, "user": opts.User, "page": opts.Title} {
					if v != "" {
						q.Set(k, v)
					}
				}
				u := t.IndexURL(q)
				if ios.IsStdoutTTY() {
					fmt.Fprintf(ios.ErrOut, "Opening %s in your browser.\n", u)
				}
				return f.Browse(u)
			}
			c, _, err := cmdutil.Client(cmd.Context(), cfg, t)
			if err != nil {
				return err
			}
			events, err := c.LogEvents(cmd.Context(), opts)
			if err != nil {
				return f.Hint(err)
			}
			if jsonFlags.Enabled() {
				return jsonFlags.Write(ios.Out, events, ios.IsStdoutTTY())
			}
			if len(events) == 0 {
				if ios.IsStdoutTTY() {
					fmt.Fprintln(ios.ErrOut, "No log entries found")
				}
				return nil
			}
			if !ios.IsStdoutTTY() {
				for _, e := range events {
					fmt.Fprintf(ios.Out, "%d\t%s\t%s/%s\t%s\t%s\t%s\t%s\n", e.LogID, e.Timestamp, e.Type, e.Action,
						cmdutil.TSVField(userOf(e)), cmdutil.TSVField(titleOf(e)), cmdutil.TSVField(details(e)), cmdutil.TSVField(commentOf(e)))
				}
				return nil
			}
			rows := make([][]string, 0, len(events))
			for _, e := range events {
				rows = append(rows, []string{cmdutil.ShortTime(e.Timestamp), e.Type + "/" + e.Action, userOf(e), titleOf(e), details(e),
					cmdutil.Truncate(cmdutil.OneLine(commentOf(e)), maxComment)})
			}
			return cmdutil.WriteTable(ios.Out, rows)
		},
	}
	cmdutil.AddTargetFlags(cmd, &wiki)
	cmd.Flags().StringVar(&typ, "type", "", "Log `type`, such as delete, or type/action, such as delete/restore")
	cmd.Flags().StringVar(&user, "user", "", "Entries made by `user`")
	cmd.Flags().StringVar(&title, "title", "", "Entries about the page `title`")
	cmd.Flags().IntVarP(&namespace, "namespace", "n", 0, "Limit the list to one namespace `ID`")
	cmd.Flags().IntVarP(&limit, "limit", "L", 30, "Maximum number of entries to list")
	cmd.Flags().BoolVarP(&web, "web", "w", false, "Open the log in the browser")
	jsonFlags = cmdutil.AddJSONFlags(cmd, fields)
	return cmd
}

// parseType splits --type into a log type and an optional action.
func parseType(s string) (string, string, error) {
	s = strings.TrimSpace(s)
	typ, action, ok := strings.Cut(s, "/")
	if ok && (typ == "" || action == "" || strings.Contains(action, "/")) {
		return "", "", cmdutil.FlagErrorf("invalid value for --type: %q: use TYPE or TYPE/ACTION", s)
	}
	return typ, action, nil
}

func userOf(e api.LogEvent) string {
	if e.UserHidden {
		return hidden
	}
	return e.User
}

func titleOf(e api.LogEvent) string {
	if e.ActionHidden {
		return hidden
	}
	return e.Title
}

func commentOf(e api.LogEvent) string {
	if e.CommentHidden {
		return hidden
	}
	return e.Comment
}

// details shows the params of the entries it can explain, else "".
func details(e api.LogEvent) string {
	if e.ActionHidden || len(e.Params) == 0 {
		return ""
	}
	var p struct {
		TargetTitle   string   `json:"target_title"`
		Duration      string   `json:"duration"`
		Flags         []string `json:"flags"`
		OldTitleTitle string   `json:"oldtitle_title"`
	}
	if json.Unmarshal(e.Params, &p) != nil {
		return ""
	}
	switch {
	case e.Type == "move" && p.TargetTitle != "":
		return "→ " + p.TargetTitle
	case e.Type == "block" && (e.Action == "block" || e.Action == "reblock") && p.Duration != "":
		if len(p.Flags) > 0 {
			return p.Duration + " (" + strings.Join(p.Flags, ", ") + ")"
		}
		return p.Duration
	case e.Type == "protect" && e.Action == "move_prot" && p.OldTitleTitle != "":
		return "← " + p.OldTitleTitle
	}
	return ""
}
