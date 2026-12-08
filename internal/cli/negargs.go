package cli

import (
	"regexp"
	"strings"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

// negativeNumber is an argument such as "-12.50" or "-3,99".
var negativeNumber = regexp.MustCompile(`^-[0-9]+([.,][0-9]*)?$`)

// passNegativeNumbers lets a negative amount stand as an argument, as in
// "categories assign Lily -1259.57": pflag would take it for a flag. Where
// such an argument is given and no "--", it moves the arguments after the
// command names behind a "--", in their order; the flags stay in front.
func passNegativeNumbers(root *cobra.Command, args []string) []string {
	if len(args) > 0 && (args[0] == cobra.ShellCompRequestCmd || args[0] == cobra.ShellCompNoDescRequestCmd) {
		return args
	}
	cmd, _, err := root.Find(args)
	if err != nil || cmd == nil {
		return args
	}
	names := len(strings.Fields(cmd.CommandPath())) - 1
	flags := pflag.NewFlagSet(cmd.Name(), pflag.ContinueOnError)
	flags.AddFlagSet(cmd.LocalFlags())
	flags.AddFlagSet(cmd.InheritedFlags())
	var front, positional []string
	negative := false
	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch {
		case arg == "--":
			return args
		case negativeNumber.MatchString(arg):
			positional = append(positional, arg)
			negative = true
		case strings.HasPrefix(arg, "--"):
			front = append(front, arg)
			if !strings.Contains(arg, "=") && needsValue(flags.Lookup(arg[2:])) && i+1 < len(args) {
				i++
				front = append(front, args[i])
			}
		case len(arg) == 2 && arg[0] == '-':
			front = append(front, arg)
			if needsValue(flags.ShorthandLookup(arg[1:])) && i+1 < len(args) {
				i++
				front = append(front, args[i])
			}
		case strings.HasPrefix(arg, "-") && arg != "-":
			front = append(front, arg) // joined short flags, or -p=value
		case names > 0:
			names--
			front = append(front, arg)
		default:
			positional = append(positional, arg)
		}
	}
	if !negative {
		return args
	}
	return append(append(front, "--"), positional...)
}

// needsValue tells whether flag takes the next argument as its value: an
// unknown flag does, as cobra reads it.
func needsValue(flag *pflag.Flag) bool {
	return flag == nil || flag.NoOptDefVal == ""
}
