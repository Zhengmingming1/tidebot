package main

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"golang.org/x/term"

	"github.com/Zhengmingming1/tidebot/internal/i18n"
)

// minPasswordLen matches auth.HashPassword, so the CLI can say so before
// anything is sent.
const minPasswordLen = 8

// pwInput is where "auth set-password" may read the new password from
// (faked in tests).
type pwInput struct {
	stdin      io.Reader
	isTerminal bool
	readSecret func() (string, error) // no-echo terminal read
	getenv     func(string) string
	prompt     io.Writer // prompts and warnings (stderr)
}

func stdPwInput() pwInput {
	fd := int(os.Stdin.Fd())
	return pwInput{
		stdin:      os.Stdin,
		isTerminal: term.IsTerminal(fd),
		readSecret: func() (string, error) {
			b, err := term.ReadPassword(fd)
			fmt.Fprintln(os.Stderr)
			return string(b), err
		},
		getenv: os.Getenv,
		prompt: os.Stderr,
	}
}

// newPassword picks the password for "auth set-password", in order:
// --password-env VAR; --password VALUE (still accepted for old scripts, with a
// warning: argv lands in shell history and other local users see it in ps);
// a no-echo prompt asked twice when stdin is a terminal; else one line from
// stdin (echo pw | agentctl auth set-password). Before, --password was the
// only way, and README / the login page pointed users at it.
func newPassword(args []string, in pwInput) (string, error) {
	var pw string
	switch {
	case flagOpt(args, "--password-env", "") != "":
		env := flagOpt(args, "--password-env", "")
		if pw = in.getenv(env); pw == "" {
			return "", errors.New(i18n.T("cli.password_env_empty", env))
		}
	case hasValueFlag(args, "--password"):
		pw = flagOpt(args, "--password", "")
		fmt.Fprintln(in.prompt, i18n.T("cli.password_argv_warn"))
	case in.isTerminal:
		fmt.Fprint(in.prompt, i18n.T("cli.password_prompt", minPasswordLen))
		a, err := in.readSecret()
		if err != nil {
			return "", err
		}
		if len(a) >= minPasswordLen {
			fmt.Fprint(in.prompt, i18n.T("cli.password_prompt_again"))
			b, err := in.readSecret()
			if err != nil {
				return "", err
			}
			if a != b {
				return "", errors.New(i18n.T("cli.password_mismatch"))
			}
		}
		pw = a
	default:
		line, err := bufio.NewReader(in.stdin).ReadString('\n')
		if err != nil && err != io.EOF {
			return "", err
		}
		pw = strings.TrimRight(line, "\r\n")
	}
	if pw == "" {
		return "", errors.New(i18n.T("cli.password_empty"))
	}
	if len(pw) < minPasswordLen {
		return "", errors.New(i18n.T("cli.password_short", minPasswordLen))
	}
	return pw, nil
}

// hasValueFlag reports whether --name appears (as "--name v" or "--name=v").
func hasValueFlag(args []string, name string) bool {
	for _, a := range args {
		if a == name || strings.HasPrefix(a, name+"=") {
			return true
		}
	}
	return false
}
