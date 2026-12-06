package cmdutil

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"github.com/mwcli/mwcli/api"
	"github.com/mwcli/mwcli/pkg/iostreams"
)

// LoginAnswer asks at prompts for the fields a wiki needs after the password,
// such as a two-factor code. Without a terminal they cannot be answered.
func LoginAnswer(ctx context.Context, ios *iostreams.IOStreams) func(string, []api.LoginField) (map[string]string, error) {
	return func(message string, fields []api.LoginField) (map[string]string, error) {
		if !ios.CanPrompt() {
			labels := make([]string, len(fields))
			for i, fl := range fields {
				labels[i] = fieldLabel(fl)
			}
			return nil, FlagErrorf("the wiki asks for %s: %s\nlog in on a terminal; for scripts, use a bot password from Special:BotPasswords, which needs no second step", strings.Join(labels, ", "), message)
		}
		if message != "" {
			fmt.Fprintln(ios.ErrOut, message)
		}
		answers := map[string]string{}
		for _, fl := range fields {
			label := "? " + fieldLabel(fl)
			if len(fl.Options) > 0 {
				label += " (" + strings.Join(optionKeys(fl.Options), ", ") + ")"
			}
			prompt := ios.PromptContext
			if fl.Sensitive {
				prompt = ios.PromptSecretContext
			}
			v, err := prompt(ctx, label+": ")
			if err != nil {
				return nil, err
			}
			answers[fl.Name] = v
		}
		return answers, nil
	}
}

func fieldLabel(f api.LoginField) string {
	if f.Label != "" {
		return f.Label
	}
	return f.Name
}

func optionKeys(m map[string]string) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
