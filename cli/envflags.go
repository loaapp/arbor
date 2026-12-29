package cli

// envflags.go: the flags that may carry a credential and take it from the
// environment. Cobra prints a flag's default in --help, so a default read
// from the environment at registration would put a live token, secret or
// connection password in a terminal, a CI log or a coding agent's
// transcript. These flags keep their built-in default (never the
// environment's), name the variable in their usage, and read the variable
// when the command runs (applyCredentialEnv, the root's PersistentPreRunE).
// The precedence is unchanged: the flag when the command line set it, then
// the variable, then the built-in default.

import (
	"os"
	"strings"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

// credentialEnvAnnotation holds, on a flag, the variable it is read from at run time.
const credentialEnvAnnotation = "arbor.credential_env"

// credentialString registers a string flag whose value may be a credential
// (a token, a secret, a key, a URL that may carry userinfo) and may come from
// the variable env. def is the built-in default, never the environment's.
func credentialString(fs *pflag.FlagSet, p *string, name, env, def, usage string) {
	fs.StringVar(p, name, def, usage+envNote(usage, env))
	markCredentialEnv(fs, name, env)
}

// credentialList is credentialString for a repeatable flag; the variable is a
// comma-separated list.
func credentialList(fs *pflag.FlagSet, p *[]string, name, env, usage string) {
	fs.StringArrayVar(p, name, nil, usage+envNote(usage, env))
	markCredentialEnv(fs, name, env)
}

func envNote(usage, env string) string {
	if strings.Contains(usage, env) {
		return ""
	}
	return " (env " + env + ")"
}

func markCredentialEnv(fs *pflag.FlagSet, name, env string) {
	if err := fs.SetAnnotation(name, credentialEnvAnnotation, []string{env}); err != nil {
		panic("cli: " + err.Error())
	}
}

// applyCredentialEnv gives each credential flag the command line did not set
// the value of its variable, when the variable is set.
func applyCredentialEnv(cmd *cobra.Command, _ []string) error {
	var err error
	cmd.Flags().VisitAll(func(f *pflag.Flag) {
		ann := f.Annotations[credentialEnvAnnotation]
		if err != nil || len(ann) != 1 || f.Changed {
			return
		}
		var values []string
		switch f.Value.Type() {
		case "stringArray", "stringSlice":
			values = envList(ann[0])
		default:
			if v := os.Getenv(ann[0]); v != "" {
				values = []string{v}
			}
		}
		for _, v := range values {
			if e := f.Value.Set(v); e != nil {
				err = e
				return
			}
		}
	})
	return err
}
