package page

import (
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"

	"github.com/MakeNowJust/heredoc"
	"github.com/aymanbagabas/go-udiff"
	"github.com/mwcli/mwcli/api"
	"github.com/mwcli/mwcli/pkg/cmdutil"
	"github.com/spf13/cobra"
)

func newCmdUndo(f *cmdutil.Factory) *cobra.Command {
	var wiki, summary string
	var minor, bot, dryRun bool
	cmd := &cobra.Command{
		Use:   "undo <revision>",
		Short: "Undo an edit",
		Long: heredoc.Doc(`
			Save a new revision that takes out the changes of one revision, keeping the
			edits made after it. When a later edit changed the same lines, the wiki
			refuses and nothing is saved. Without --summary the wiki writes its own
			summary, naming the revision and its author. Undoing needs the edit right,
			such as the editpage grant of a token.

			--dry-run prints the changes the undo takes out as a diff and saves nothing.
			When the revision is the latest of its page, that is exactly what saving
			would change. It needs the text of the revision, so it refuses one whose
			text is hidden, which can still be undone.

			To revert several edits in a row by one user, use mw page rollback.
		`),
		Example: heredoc.Doc(`
			$ mw page undo 1042
			$ mw page undo 1042 --dry-run
			$ mw page undo 1042 -s 'Revert test edit'
		`),
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			revid, err := strconv.Atoi(args[0])
			if err != nil || revid < 1 {
				return cmdutil.FlagErrorf("invalid revision ID %q", args[0])
			}
			ios := f.IOStreams
			cfg, err := f.Config()
			if err != nil {
				return err
			}
			ctx := cmd.Context()
			t, err := f.Resolve(ctx, cfg, wiki)
			if err != nil {
				return err
			}
			c, ok, err := cmdutil.Client(ctx, cfg, t)
			if err != nil {
				return err
			}
			if !ok && !dryRun {
				return cmdutil.NotLoggedIn(t.Name)
			}
			if dryRun {
				rev, err := c.RevisionByID(ctx, revid)
				if err != nil {
					return fmt.Errorf("%w on %s", err, t.Name)
				}
				var parent *api.RevisionText
				if rev.ParentID > 0 {
					if parent, err = c.RevisionByID(ctx, rev.ParentID); err != nil {
						return fmt.Errorf("%w on %s", err, t.Name)
					}
				}
				cur, err := c.LatestRevision(ctx, rev.Title, api.PageOptions{})
				if err != nil {
					return fmt.Errorf("%w on %s", err, t.Name)
				}
				if cur.RevID != rev.RevID {
					fmt.Fprintf(ios.ErrOut, "%s %s has later revisions (latest %d); the wiki keeps their changes or refuses the undo\n", ios.WarningIcon(), rev.Title, cur.RevID)
				}
				newLabel, newText := "/dev/null", ""
				if parent != nil {
					newLabel, newText = label(parent), parent.Content
				}
				out := udiff.Unified(label(rev), newLabel, rev.Content, newText)
				if ios.IsStdoutTTY() && os.Getenv("NO_COLOR") == "" {
					out = colorize(out)
				}
				fmt.Fprint(ios.Out, out)
				return nil
			}
			title, err := c.RevisionTitle(ctx, revid)
			if err != nil {
				return fmt.Errorf("%w on %s", err, t.Name)
			}
			res, err := c.Undo(ctx, title, revid, api.UndoOptions{Summary: summary, Minor: minor, Bot: bot})
			if err := cmdutil.LoginError(err, t); err != nil {
				return err
			}
			switch {
			case errors.Is(err, api.ErrUndoFailed):
				return fmt.Errorf("%w on %s; edit the page by hand, or use mw page rollback when the later edits are by the same user", err, t.Name)
			case err != nil:
				return fmt.Errorf("%w on %s", err, t.Name)
			case res.NoChange:
				fmt.Fprintf(ios.ErrOut, "%s Nothing to undo: the changes of revision %d are no longer in %s on %s\n", ios.WarningIcon(), revid, res.Title, t.Name)
			default:
				fmt.Fprintf(ios.ErrOut, "%s Undid revision %d of %s on %s\n", ios.SuccessIcon(), revid, res.Title, t.Name)
			}
			return nil
		},
	}
	cmdutil.AddTargetFlags(cmd, &wiki)
	cmd.Flags().StringVarP(&summary, "summary", "s", "", "Edit summary `text`, in place of the wiki's own")
	cmd.Flags().BoolVar(&minor, "minor", false, "Mark the edit as minor")
	cmd.Flags().BoolVar(&bot, "bot", false, "Mark the edit as a bot edit, when the account has the bot right")
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "Print the changes the undo takes out as a diff without saving")
	return cmd
}

func newCmdRollback(f *cmdutil.Factory) *cobra.Command {
	var wiki, summary string
	var bot bool
	cmd := &cobra.Command{
		Use:   "rollback <title> <user>",
		Short: "Revert the latest edits of a user",
		Long: heredoc.Doc(`
			Revert every edit a user made to a page since the last revision by someone
			else, in one new revision. The latest revision must be by that user; when
			every revision of the page is by them, nothing is reverted and deleting the
			page may be what you want. Without --summary the wiki writes its own
			summary. Rolling back needs the rollback right, which administrators and
			rollbackers have.

			--bot hides the rollback and the reverted edits from recent changes, which
			needs the right to mark bot edits.
		`),
		Example: heredoc.Doc(`
			$ mw page rollback 'Sandbox' 'Example'
			$ mw user contribs 'Example' --json title,top --jq '.[] | select(.top) | .title' |
			    while read -r t; do mw page rollback "$t" 'Example' -s 'Revert spam'; done
		`),
		Args: cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			title, user := args[0], strings.ReplaceAll(strings.TrimSpace(args[1]), "_", " ")
			if strings.TrimSpace(title) == "" {
				return cmdutil.FlagErrorf("empty title")
			}
			if user == "" || strings.Contains(user, "|") {
				return cmdutil.FlagErrorf("invalid user name %q", args[1])
			}
			ios := f.IOStreams
			cfg, err := f.Config()
			if err != nil {
				return err
			}
			ctx := cmd.Context()
			t, err := f.Resolve(ctx, cfg, wiki)
			if err != nil {
				return err
			}
			c, ok, err := cmdutil.Client(ctx, cfg, t)
			if err != nil {
				return err
			}
			if !ok {
				return cmdutil.NotLoggedIn(t.Name)
			}
			res, err := c.Rollback(ctx, title, user, api.RollbackOptions{Summary: summary, Bot: bot})
			if err := cmdutil.LoginError(err, t); err != nil {
				return err
			}
			switch {
			case errors.Is(err, api.ErrOnlyAuthor):
				return fmt.Errorf("%w on %s; to remove the page, use mw page delete", err, t.Name)
			case err != nil:
				return fmt.Errorf("%w on %s", err, t.Name)
			}
			fmt.Fprintf(ios.ErrOut, "%s Rolled back edits by %s on %s to revision %d on %s\n", ios.SuccessIcon(), user, res.Title, res.LastRevID, t.Name)
			return nil
		},
	}
	cmdutil.AddTargetFlags(cmd, &wiki)
	cmd.Flags().StringVarP(&summary, "summary", "s", "", "Edit summary `text`, in place of the wiki's own")
	cmd.Flags().BoolVar(&bot, "bot", false, "Mark the rollback and the reverted edits as bot edits")
	return cmd
}
