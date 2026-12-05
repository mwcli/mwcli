package user

import (
	"errors"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"

	"github.com/MakeNowJust/heredoc"
	"github.com/mwcli/mwcli/api"
	"github.com/mwcli/mwcli/pkg/cmdutil"
	"github.com/mwcli/mwcli/pkg/iostreams"
	"github.com/spf13/cobra"
)

// viewFields are the --json fields of `mw user view`, named as in the
// MediaWiki API, and blocked, which tells whether the user is blocked now.
// missing and invalid are errors of the command instead.
var viewFields = []string{
	"userid", "name", "editcount", "registration", "groups", "blocked",
	"blockid", "blockedby", "blockedtimestamp", "blockexpiry", "blockreason",
	"blockpartial", "blocknocreate", "blockcomponents",
}

// userView is a user as `mw user view --json` prints it. The block fields are
// null when the user is not blocked; blockid is also null when several blocks
// apply, which blockcomponents lists.
type userView struct {
	UserID           int         `json:"userid"`
	Name             string      `json:"name"`
	EditCount        int         `json:"editcount"`
	Registration     *string     `json:"registration"`
	Groups           []string    `json:"groups"`
	Blocked          bool        `json:"blocked"`
	BlockID          *int        `json:"blockid"`
	BlockedBy        *string     `json:"blockedby"`
	BlockedTimestamp *string     `json:"blockedtimestamp"`
	BlockExpiry      *string     `json:"blockexpiry"`
	BlockReason      *string     `json:"blockreason"`
	BlockPartial     *bool       `json:"blockpartial"`
	BlockNoCreate    *bool       `json:"blocknocreate"`
	BlockComponents  []api.Block `json:"blockcomponents"`
}

func newUserView(u api.User) userView {
	v := userView{UserID: u.UserID, Name: u.Name, EditCount: u.EditCount, Registration: u.Registration, Groups: u.Groups}
	if u.Blocked() {
		v.Blocked = true
		if u.BlockID != 0 {
			v.BlockID = &u.BlockID
		}
		v.BlockedBy, v.BlockedTimestamp = &u.BlockedBy, &u.BlockedTimestamp
		v.BlockExpiry, v.BlockReason = &u.BlockExpiry, &u.BlockReason
		v.BlockPartial, v.BlockNoCreate = &u.BlockPartial, &u.BlockNoCreate
		v.BlockComponents = u.BlockComponents
	}
	return v
}

func newCmdView(f *cmdutil.Factory) *cobra.Command {
	var wiki string
	var web bool
	var jsonFlags *cmdutil.JSONFlags
	cmd := &cobra.Command{
		Use:   "view <user>",
		Short: "Show information about a user",
		Long: heredoc.Doc(`
			Show the name of a user as the wiki has it, the user ID, when the account
			was registered, how many edits it has, its groups and whether it is
			blocked now, with the expiry and reason of the block. Jane_Doe is the user
			Jane Doe. Needs no login.

			On a terminal the fields are aligned; otherwise each line is a field name
			and its value, separated by a tab. --json prints the named fields;
			registration is null when the wiki does not know it.

			An IP address has no account; list its edits with mw user contribs. A
			name with no account, or that cannot be a user name, is an error.

			--web opens the user's contributions page in the browser.
		`),
		Example: heredoc.Doc(`
			$ mw user view Example
			$ mw user view Example --json editcount,groups
			$ mw user view Example --json blocked,blockexpiry --jq .blockexpiry
			$ mw user view Example --web
		`),
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := jsonFlags.Validate(); err != nil {
				return err
			}
			if web && jsonFlags.Enabled() {
				return cmdutil.FlagErrorf("specify only one of --web and --json")
			}
			name := strings.TrimSpace(args[0])
			if name == "" || strings.Contains(name, "|") {
				return cmdutil.FlagErrorf("invalid user name %q", args[0])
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
				u := t.PageURL("Special:Contributions/" + name)
				if ios.IsStdoutTTY() {
					fmt.Fprintf(ios.ErrOut, "Opening %s in your browser.\n", u)
				}
				return f.Browse(u)
			}
			if isIP(name) {
				return fmt.Errorf("%s is an IP address, which has no account; list its edits with: mw user contribs %s", name, name)
			}
			c, _, err := cmdutil.Client(cmd.Context(), cfg, t)
			if err != nil {
				return err
			}
			users, err := c.Users(cmd.Context(), []string{name})
			if err != nil {
				return f.Hint(err)
			}
			if len(users) != 1 {
				return errors.New("unexpected API response: no user")
			}
			u := users[0]
			switch {
			case u.Invalid:
				return fmt.Errorf("invalid user name: %s", name)
			case u.Missing:
				return fmt.Errorf("user does not exist: %s", u.Name)
			}
			if jsonFlags.Enabled() {
				return jsonFlags.Write(ios.Out, newUserView(u), ios.IsStdoutTTY())
			}
			if ios.IsStdoutTTY() {
				return printUser(ios, u)
			}
			return printUserRaw(ios.Out, u)
		},
	}
	cmdutil.AddTargetFlags(cmd, &wiki)
	cmd.Flags().BoolVarP(&web, "web", "w", false, "Open the contributions page in the browser")
	jsonFlags = cmdutil.AddJSONFlags(cmd, viewFields)
	return cmd
}

// isIP reports whether name is an IP address or range, which has no account.
func isIP(name string) bool {
	if net.ParseIP(name) != nil {
		return true
	}
	_, _, err := net.ParseCIDR(name)
	return err == nil
}

// shownGroups are the groups of u without * and user, which every account has.
func shownGroups(u api.User) []string {
	var groups []string
	for _, g := range u.Groups {
		if g != "*" && g != "user" {
			groups = append(groups, g)
		}
	}
	return groups
}

// expiry shows when a block ends.
func expiry(e string) string {
	if e == "infinite" || e == "infinity" || e == "indefinite" {
		return "never"
	}
	return cmdutil.ShortTime(e)
}

func printUser(ios *iostreams.IOStreams, u api.User) error {
	fmt.Fprintln(ios.Out, ios.Bold(u.Name))
	fmt.Fprintln(ios.Out)
	registered := "unknown"
	if u.Registration != nil && *u.Registration != "" {
		registered = cmdutil.ShortTime(*u.Registration) + " UTC"
	}
	groups := strings.Join(shownGroups(u), ", ")
	if groups == "" {
		groups = "none"
	}
	rows := [][]string{
		{"User ID", strconv.Itoa(u.UserID)},
		{"Registered", registered},
		{"Edits", cmdutil.Thousands(int64(u.EditCount))},
		{"Groups", groups},
	}
	if !u.Blocked() {
		rows = append(rows, []string{"Blocked", "no"})
		return cmdutil.WriteTable(ios.Out, rows)
	}
	if len(u.BlockComponents) > 0 {
		rows = append(rows, []string{"Blocked", fmt.Sprintf("yes, %d blocks", len(u.BlockComponents))})
		for i, b := range u.BlockComponents {
			line := blockLine(b) + ", expires " + expiry(b.BlockExpiry)
			if b.BlockReason != "" {
				line += ": " + cmdutil.OneLine(b.BlockReason)
			}
			rows = append(rows, []string{fmt.Sprintf("Block %d", i+1), line})
		}
		return cmdutil.WriteTable(ios.Out, rows)
	}
	top := api.Block{BlockedBy: u.BlockedBy, BlockedTimestamp: u.BlockedTimestamp, BlockPartial: u.BlockPartial, BlockNoCreate: u.BlockNoCreate}
	rows = append(rows, []string{"Blocked", "yes, " + blockLine(top)}, []string{"Block expires", expiry(u.BlockExpiry)})
	if u.BlockReason != "" {
		rows = append(rows, []string{"Block reason", cmdutil.OneLine(u.BlockReason)})
	}
	return cmdutil.WriteTable(ios.Out, rows)
}

// blockLine shows who made a block, when and what kind it is.
func blockLine(b api.Block) string {
	line := "by " + b.BlockedBy
	if b.BlockedTimestamp != "" {
		line += " on " + cmdutil.ShortTime(b.BlockedTimestamp)
	}
	var kinds []string
	if b.BlockPartial {
		kinds = append(kinds, "partial")
	}
	if b.BlockNoCreate {
		kinds = append(kinds, "no account creation")
	}
	if len(kinds) > 0 {
		line += " (" + strings.Join(kinds, ", ") + ")"
	}
	return line
}

// printUserRaw prints one field a line, name and value separated by a tab.
func printUserRaw(w io.Writer, u api.User) error {
	registration := ""
	if u.Registration != nil {
		registration = *u.Registration
	}
	for _, kv := range [][2]string{
		{"name", u.Name},
		{"userid", strconv.Itoa(u.UserID)},
		{"registration", registration},
		{"editcount", strconv.Itoa(u.EditCount)},
		{"groups", strings.Join(u.Groups, ",")},
		{"blocked", strconv.FormatBool(u.Blocked())},
		{"blockedby", u.BlockedBy},
		{"blockedtimestamp", u.BlockedTimestamp},
		{"blockexpiry", u.BlockExpiry},
		{"blockreason", u.BlockReason},
		{"blockpartial", strconv.FormatBool(u.BlockPartial)},
		{"blocknocreate", strconv.FormatBool(u.BlockNoCreate)},
		{"blockcomponents", strconv.Itoa(len(u.BlockComponents))},
	} {
		if _, err := fmt.Fprintf(w, "%s\t%s\n", kv[0], cmdutil.TSVField(kv[1])); err != nil {
			return err
		}
	}
	return nil
}
