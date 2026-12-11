package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"text/tabwriter"

	"github.com/Zhengmingming1/tidebot/internal/i18n"
)

// caller is the part of *ipc.Client the backup commands use (faked in tests).
type caller interface {
	Call(method string, params any, out any) error
}

const backupUsage = "agentctl backup ls|create|delete"

// backupCmd: agentctl backup [ls] | create [--out FILE] [--include-artifacts]
// [--with-secrets [--passphrase-env VAR]] | delete <id>.
// It reuses the daemon's backup.create / backups.list / backups.delete, so the
// rules (which files get deleted, what a backup holds) match Settings › Data & backup.
// The passphrase is read from an env var, never argv (same as agentd restore).
func backupCmd(cli caller, args []string, w io.Writer, getenv func(string) string) error {
	sub, args := splitSub("backup", args)
	switch sub {
	case "ls", "list":
		var out []map[string]any
		if err := cli.Call("backups.list", nil, &out); err != nil {
			return err
		}
		if hasFlag(args, "--json") {
			if out == nil {
				out = []map[string]any{}
			}
			printJSONTo(w, out)
			return nil
		}
		if len(out) == 0 {
			fmt.Fprintln(w, i18n.T("cli.backup_none"))
			return nil
		}
		// WHERE goes last: tabwriter counts runes, so a CJK cell would push
		// every column after it out of line.
		tw := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
		fmt.Fprintln(tw, "ID\tKIND\tCREATED\tSIZE\tPATH\tWHERE")
		for _, b := range out {
			fmt.Fprintf(tw, "%v\t%v\t%v\t%s\t%v\t%s\n", b["id"], b["kind"], b["created_at"],
				humanBytes(b["size_bytes"]), b["path"], backupWhere(b))
		}
		return tw.Flush()

	case "create":
		if err := checkBackupCreateFlags(args); err != nil {
			return err
		}
		p := map[string]any{"include_artifacts": hasFlag(args, "--include-artifacts")}
		if o := flagOpt(args, "--out", ""); o != "" {
			// The daemon resolves paths against its own working directory;
			// make --out mean "relative to where I typed it".
			abs, err := filepath.Abs(o)
			if err != nil {
				return err
			}
			if _, err := os.Lstat(abs); err == nil {
				return errors.New(i18n.T("cli.backup_out_exists", abs))
			}
			p["out"] = abs
		}
		if hasFlag(args, "--with-secrets") {
			env := flagOpt(args, "--passphrase-env", "TIDEBOT_BACKUP_PASSPHRASE")
			pw := getenv(env)
			if pw == "" {
				return errors.New(i18n.T("cli.backup_need_passphrase", env))
			}
			p["passphrase"] = pw
		}
		var out struct {
			Path string `json:"path"`
		}
		if err := cli.Call("backup.create", p, &out); err != nil {
			return err
		}
		fmt.Fprintln(w, i18n.T("cli.backup_created", out.Path))
		return nil

	case "restore":
		return restoreOfflineErr(args)

	case "delete", "rm":
		id := flagOpt(args, "--id", "")
		if id == "" && len(args) > 0 && args[0] != "" && args[0][0] != '-' {
			id = args[0]
		}
		if id == "" {
			return errors.New(i18n.T("cli.required", "<id>"))
		}
		var out struct {
			FileRemoved bool `json:"file_removed"`
			FileKept    bool `json:"file_kept"`
		}
		if err := cli.Call("backups.delete", map[string]string{"id": id}, &out); err != nil {
			return err
		}
		switch {
		case out.FileRemoved:
			fmt.Fprintln(w, i18n.T("cli.backup_deleted", id))
		case out.FileKept:
			fmt.Fprintln(w, i18n.T("cli.backup_forgot_kept", id))
		default:
			fmt.Fprintln(w, i18n.T("cli.backup_forgot_missing", id))
		}
		return nil
	}
	return errors.New(i18n.T("cli.usage_line", backupUsage))
}

// restoreOfflineErr answers "agentctl backup restore": restoring replaces the
// database the daemon has open, so it runs with agentd stopped (agentd restore)
// and cannot go over IPC. Checked before dialing, so it works while agentd is down.
func restoreOfflineErr(args []string) error {
	file := "<file.agentbak>"
	for _, a := range args {
		if a != "" && a[0] != '-' {
			file = a
			break
		}
	}
	return errors.New(i18n.T("cli.backup_restore_offline", file))
}

func backupWhere(b map[string]any) string {
	switch {
	case b["missing"] == true:
		return i18n.T("cli.backup_where_missing")
	case b["in_folder"] == true:
		return i18n.T("cli.backup_where_folder")
	}
	return i18n.T("cli.backup_where_elsewhere")
}

// humanBytes formats a JSON number of bytes as B / KB / MB / GB (1024-based).
func humanBytes(v any) string {
	f, ok := v.(float64)
	if !ok {
		return fmt.Sprint(v)
	}
	units := []string{"B", "KB", "MB", "GB"}
	i := 0
	for f >= 1024 && i < len(units)-1 {
		f /= 1024
		i++
	}
	if i == 0 {
		return fmt.Sprintf("%.0f B", f)
	}
	return fmt.Sprintf("%.1f %s", f, units[i])
}

// checkBackupCreateFlags rejects flags create does not know. Before, a
// mistyped or guessed flag was ignored: "--passphrase" (which Settings once
// suggested) made a backup without secrets and said nothing.
func checkBackupCreateFlags(args []string) error {
	for i := 0; i < len(args); i++ {
		a := args[i]
		name := a
		if j := strings.IndexByte(a, '='); j > 0 {
			name = a[:j]
		}
		switch name {
		case "--include-artifacts", "--with-secrets":
			if name != a {
				return errors.New(i18n.T("cli.unknown_flag", a, "backup create"))
			}
		case "--out", "--passphrase-env":
			if name == a {
				i++ // value follows
			}
		case "--passphrase", "--password":
			return errors.New(i18n.T("cli.backup_no_passphrase_flag"))
		default:
			return errors.New(i18n.T("cli.unknown_flag", a, "backup create"))
		}
	}
	return nil
}

func hasFlag(args []string, name string) bool {
	for _, a := range args {
		if a == name {
			return true
		}
	}
	return false
}
