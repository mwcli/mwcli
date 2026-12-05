package user

import (
	"errors"
	"fmt"
	"strings"

	"github.com/MakeNowJust/heredoc"
	"github.com/mwcli/mwcli/api"
	"github.com/mwcli/mwcli/pkg/cmdutil"
	"github.com/spf13/cobra"
)

func newCmdBlock(f *cmdutil.Factory) *cobra.Command {
	var wiki string
	var yes bool
	var opts api.BlockOptions
	cmd := &cobra.Command{
		Use:   "block <user>",
		Short: "Block a user from editing",
		Long: heredoc.Doc(`
			Block a user or an IP address from editing the wiki, for --expiry (default
			infinite): a duration such as "1 week" or "3 months", or a time such as
			2026-12-31. The blocked user cannot edit their own talk page unless
			--allow-talk is given. --no-create also stops account creation,
			--autoblock blocks the IP addresses the user edits from and --no-email
			stops them from emailing other users. A user who is blocked already is an
			error unless --reblock, which replaces the block. Blocking needs the block
			right, such as the blockusers grant of a token.

			On a terminal mw asks to type the user name to confirm; otherwise --yes is
			needed.
		`),
		Example: heredoc.Doc(`
			$ mw user block Example --reason 'Spam' --no-create --autoblock
			$ mw user block 192.0.2.7 --expiry '31 hours' --reason 'Vandalism' --yes
		`),
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			name := strings.ReplaceAll(strings.TrimSpace(args[0]), "_", " ")
			if name == "" || strings.Contains(name, "|") {
				return cmdutil.FlagErrorf("invalid user name %q", args[0])
			}
			ios := f.IOStreams
			if !yes && !ios.CanPrompt() {
				return cmdutil.FlagErrorf("--yes required when not running interactively")
			}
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
			if !yes {
				answer, err := ios.PromptContext(ctx, fmt.Sprintf("Type %s to block them on %s: ", name, t.Name))
				if err != nil {
					return err
				}
				if strings.ReplaceAll(strings.TrimSpace(answer), "_", " ") != name {
					return &cmdutil.ExitError{Code: 1, Err: errors.New("the name did not match; nobody was blocked")}
				}
			}
			res, err := c.Block(ctx, name, opts)
			if err := cmdutil.LoginError(err, t); err != nil {
				return err
			}
			switch {
			case errors.Is(err, api.ErrAlreadyBlocked):
				return fmt.Errorf("%w on %s; to replace the block, add --reblock", err, t.Name)
			case err != nil:
				return fmt.Errorf("%w on %s", err, t.Name)
			}
			expiry := res.Expiry
			if expiry == "" || expiry == "infinite" || expiry == "infinity" {
				expiry = "never"
			}
			fmt.Fprintf(ios.ErrOut, "%s Blocked %s on %s (expires %s)\n", ios.SuccessIcon(), res.User, t.Name, expiry)
			return nil
		},
	}
	cmdutil.AddTargetFlags(cmd, &wiki)
	cmd.Flags().StringVar(&opts.Expiry, "expiry", "infinite", "How long the block lasts: a `duration` or time")
	cmd.Flags().StringVar(&opts.Reason, "reason", "", "The reason for the block, shown in the log and to the user")
	cmd.Flags().BoolVar(&opts.NoCreate, "no-create", false, "Also stop account creation")
	cmd.Flags().BoolVar(&opts.AutoBlock, "autoblock", false, "Also block the IP addresses the user edits from")
	cmd.Flags().BoolVar(&opts.NoEmail, "no-email", false, "Also stop the user from emailing other users")
	cmd.Flags().BoolVar(&opts.AllowUserTalk, "allow-talk", false, "Let the user still edit their own talk page")
	cmd.Flags().BoolVar(&opts.Reblock, "reblock", false, "Replace the block of a user who is blocked already")
	cmd.Flags().BoolVar(&yes, "yes", false, "Block without asking for confirmation")
	return cmd
}

func newCmdUnblock(f *cmdutil.Factory) *cobra.Command {
	var wiki, reason string
	cmd := &cobra.Command{
		Use:   "unblock <user>",
		Short: "Lift the block of a user",
		Long: heredoc.Doc(`
			Lift the block of a user or an IP address. A user who is not blocked is an
			error. Unblocking needs the block right, such as the blockusers grant of a
			token.
		`),
		Example: heredoc.Doc(`
			$ mw user unblock Example --reason 'Appeal accepted'
		`),
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			name := strings.ReplaceAll(strings.TrimSpace(args[0]), "_", " ")
			if name == "" || strings.Contains(name, "|") {
				return cmdutil.FlagErrorf("invalid user name %q", args[0])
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
			unblocked, err := c.Unblock(ctx, name, reason)
			if err := cmdutil.LoginError(err, t); err != nil {
				return err
			}
			if err != nil {
				return fmt.Errorf("%w on %s", err, t.Name)
			}
			fmt.Fprintf(ios.ErrOut, "%s Unblocked %s on %s\n", ios.SuccessIcon(), unblocked, t.Name)
			return nil
		},
	}
	cmdutil.AddTargetFlags(cmd, &wiki)
	cmd.Flags().StringVar(&reason, "reason", "", "The reason for lifting the block, shown in the log")
	return cmd
}
